package mdd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

type Context struct {
	context.Context

	// Request is the HTTP request associated with the context, if any.
	Request *http.Request

	writer            io.Writer
	httpHeader        http.Header
	parsedFormRequest *http.Request
	responseStarted   bool

	self            any
	app             *application
	schema          *schema
	logger          *slog.Logger
	inheritedLogger *slog.Logger
	prefixedLogger  *slog.Logger
	logPrefix       string
	values          map[any]any
	timeoutParent   context.Context
	timeoutCancel   context.CancelFunc
	txStarted       bool
	readOnly        bool

	objects map[objectKey]*object
	txs     map[*driver.Database]driver.Transaction

	transientObjects []*object
	pending          *object
	commitQueue      []*object
	commitWritten    map[*object]bool // Also records which objects are queued.
	committing       bool
	afterCommit      bool
}

type webContext interface {
	HandleHTTP()
}

type selectedSource struct {
	tab     *metaTable
	idIndex int
	columns []int
}

// MDDApp returns the application that owns the context.
func (ctx *Context) MDDApp() any {
	if ctx == nil || ctx.app == nil {
		return nil
	}
	return ctx.app.owner
}

func (ctx *Context) Meta() meta.Config {
	return ctx.schema.config
}

// Value looks up key in this execution, then in its parent context.
func (ctx *Context) Value(key any) any {
	if value, ok := ctx.values[key]; ok {
		return value
	}
	return ctx.Context.Value(key)
}

// SetValue stores a value for this execution without changing the parent.
// The key must be comparable. A nil value shadows the parent.
func (ctx *Context) SetValue(key, value any) {
	if ctx.values == nil {
		ctx.values = make(map[any]any)
	}
	ctx.values[key] = value
}

// SetTimeout sets a timeout for this execution. It must be called before any
// driver transaction is opened. A later call replaces the previous timeout.
func (ctx *Context) SetTimeout(timeout time.Duration) {
	if ctx.txStarted {
		panic("mdd: cannot set timeout after opening a transaction")
	}
	if ctx.timeoutParent == nil {
		ctx.timeoutParent = ctx.Context
	}
	if ctx.timeoutCancel != nil {
		ctx.timeoutCancel()
	}
	ctx.Context, ctx.timeoutCancel = context.WithTimeout(ctx.timeoutParent, timeout)
}

func (ctx *Context) contextCore() *Context {
	return ctx
}

func (ctx *Context) initContext(c context.Context, self any, app *application, w io.Writer, r *http.Request) {
	ctx.Context = c
	ctx.SetWriter(w)
	ctx.Request = r
	ctx.self = self
	ctx.app = app
	ctx.inheritedLogger = app.Logger()
	ctx.schema = app.schema
	ctx.objects = make(map[objectKey]*object)
	ctx.txs = make(map[*driver.Database]driver.Transaction)
}

func (ctx *Context) transaction(db *driver.Database) driver.Transaction {
	check(ctx.Err())
	if tx := ctx.txs[db]; tx != nil {
		return tx
	}
	ctx.txStarted = true
	tx := must(ctx.app.getConn(db).OpenTransaction(ctx.Context))
	ctx.txs[db] = tx
	return tx
}

// IsReadOnly reports whether the context prevents writes to storage.
func (ctx *Context) IsReadOnly() bool { return ctx.readOnly }

func (ctx *Context) requirePersistent(operation string) {
	if ctx.readOnly {
		panic("mdd: " + operation + " is unavailable in read-only mode")
	}
}

func (ctx *Context) checkWritable() {
	check(ctx.Err())
	if ctx.afterCommit {
		panic("mdd: the current context cannot change data during OnAfterCommit")
	}
}

func (ctx *Context) isAfterCommit() bool { return ctx.afterCommit }

func (ctx *Context) Commit() {
	ctx.commit()
}

func (ctx *Context) Rollback() {
	if ctx.committing {
		panic("mdd: cannot roll back during commit")
	}
	ctx.rollback()
}

// RawTransaction flushes pending model changes and returns the context's
// driver transaction for the named metadata source. Use Context.Commit or
// Context.Rollback to end it. Direct writes bypass model hooks and cache
// invalidation. This method panics in read-only mode, during OnAfterCommit,
// for an unknown source, or when preparing the transaction fails.
func (ctx *Context) RawTransaction(source string) driver.Transaction {
	ctx.requirePersistent("raw transaction")
	ctx.checkWritable()
	db := ctx.schema.databaseByName[source]
	if db == nil {
		panic(fmt.Errorf("mdd: unknown storage source %q", source))
	}
	ctx.flush()
	return ctx.transaction(db)
}

// RawSQLTransaction returns RawTransaction as a driver.SQLTransaction.
// It panics with driver.ErrSQLUnsupported if the source lacks SQL support.
func (ctx *Context) RawSQLTransaction(source string) driver.SQLTransaction {
	tx, ok := ctx.RawTransaction(source).(driver.SQLTransaction)
	if !ok {
		panic(driver.ErrSQLUnsupported)
	}
	return tx
}

func (ctx *Context) txSet(obj *object) {
	ctx.checkWritable()
	if ctx.readOnly {
		return
	}
	if obj.id == 0 && ctx.pending != obj {
		panic("mdd: cannot change an unsaved object while it is being written")
	}
	if ctx.pending != obj {
		ctx.flush()
		ctx.pending = obj
	}
	ctx.track(obj)
}

func (ctx *Context) track(obj *object) {
	if ctx.commitWritten == nil {
		ctx.commitWritten = make(map[*object]bool)
	}
	if _, exists := ctx.commitWritten[obj]; !exists {
		ctx.commitWritten[obj] = false
		ctx.commitQueue = append(ctx.commitQueue, obj)
	}
}

func (ctx *Context) txGet(tab *metaTable, obj *object) driver.DataObject {
	check(ctx.Err())
	newObject := obj.id == 0
	ctx.flush()
	if newObject {
		return nil
	}
	return ctx.readRow(tab, obj.id)
}

// readRow reads storage without flushing pending writes.
func (ctx *Context) readRow(tab *metaTable, id int64) driver.DataObject {
	row, err := ctx.transaction(tab.Database).Get(tab.Table.Name, id)
	if errors.Is(err, driver.ErrNotFound) {
		return nil
	}
	check(err)
	tab.normalizeIDCollections(row)
	return row
}

func (ctx *Context) txDelete(obj *object, exists bool) {
	ctx.checkWritable()
	if ctx.pending == obj {
		ctx.pending = nil
	} else {
		ctx.flush()
	}
	ctx.track(obj)
	if obj.id == 0 {
		return
	}
	for _, tab := range obj.tab.storage {
		check(ctx.transaction(tab.Database).Delete(tab.Table.Name, obj.id))
	}
	if exists {
		ctx.commitWritten[obj] = true
	}
}

func (ctx *Context) txFetch(
	tab *metaTable,
	query *driver.Query,
	rawSQL *driver.SQLExpression,
	fetcher func(row rowData) error,
) {
	check(ctx.Err())
	if rawSQL != nil || len(query.SQLFilters) != 0 {
		ctx.requirePersistent("native SQL")
	}
	ctx.flush()
	tx := ctx.transaction(tab.Database)
	fields := query.Fields
	sources := ctx.selectedSources(tab, query)
	deliver := func(id int64, values []any) error {
		if len(fields) == 0 || id == 0 {
			return fetcher(rowData{id: id})
		}
		if len(values) != len(fields) {
			return fmt.Errorf("mdd: %s query returned %d values for %d prefetched fields", tab.Name, len(values), len(fields))
		}
		row := rowData{id: id}
		for _, source := range sources {
			targetID := id
			if source.idIndex >= 0 {
				if values[source.idIndex] == nil {
					continue
				}
				targetID = values[source.idIndex].(int64)
			}
			data := make(driver.DataObject, len(source.columns))
			for _, i := range source.columns {
				name, value := fields[i].Column, values[i]
				if rawSQL != nil && value != nil {
					value = sqlFieldValue(tab.Table.ColumnByName(name), value)
				}
				data[name] = value
			}
			source.tab.normalizeIDCollections(data)
			if source.idIndex < 0 {
				row.data = data
			} else {
				ctx.newObject(source.tab, targetID, data)
			}
		}
		return fetcher(row)
	}
	if rawSQL != nil {
		sqlTx, ok := tx.(driver.SQLTransaction)
		if !ok {
			panic(driver.ErrSQLUnsupported)
		}
		check(sqlTx.FetchSQL(rawSQL.Text, rawSQL.Args, func(row []any) error {
			if len(row) == 0 {
				return errors.New("SQL query must return an ID in the first column")
			}
			id, err := parseSQLID(row[0])
			if err != nil {
				return err
			}
			return deliver(id, row[1:])
		}))
		return
	}
	check(tx.Fetch(query, deliver))
}

func parseSQLID(value any) (int64, error) {
	if value == nil {
		return 0, errors.New("SQL query returned a NULL ID")
	}
	if data, ok := value.([]byte); ok {
		value = string(data)
	}
	id, err := driver.NormalizeValue(driver.TypeID, value)
	if err != nil {
		return 0, fmt.Errorf("SQL query returned an invalid ID: %w", err)
	}
	return id.(int64), nil
}

func (ctx *Context) flush() {
	check(ctx.Err())
	if ctx.readOnly {
		return
	}
	for ctx.pending != nil {
		check(ctx.Err())
		obj := ctx.pending
		if obj.id == 0 {
			obj.prepareCreated()
		}
		// A lazy value can stage another object while the driver writes.
		ctx.pending = nil
		changes := obj.takeChanges()
		primary := obj.tab
		main := changes
		var others map[*metaTable]driver.DataObject
		for name, value := range changes {
			attr := primary.Attrs[name]
			if tab := attr.storageTable(); tab != primary {
				if others == nil {
					others = make(map[*metaTable]driver.DataObject)
				}
				if others[tab] == nil {
					others[tab] = make(driver.DataObject)
				}
				others[tab][name] = value
			}
		}
		if others != nil {
			main = make(driver.DataObject, len(changes))
			for name, value := range changes {
				if primary.Attrs[name].storageTable() == primary {
					main[name] = value
				}
			}
		}
		id := obj.id
		isNew := id == 0
		if id == 0 || len(main) > 0 {
			id = flushRecord(ctx.transaction(primary.Database).Set(primary.Table.Name, id, main))
		}
		for tab, values := range others {
			flushRecord(ctx.transaction(tab.Database).Set(tab.Table.Name, id, values))
		}
		if isNew || len(main) > 0 {
			obj.setID(id)
			ctx.objects[objectKey{primary, id}] = obj
		}
		ctx.commitWritten[obj] = true
		if isNew {
			if hook, ok := obj.self.(interface{ OnNew() }); ok {
				hook.OnNew()
			}
		}
	}
}

func flushRecord(id int64, err error) int64 {
	if errors.Is(err, driver.ErrUniqueConflict) {
		panic(wrapHTTPError(http.StatusConflict, "A record already exists with the same unique value.", err))
	}
	return must(id, err)
}

func (ctx *Context) clearTxs() {
	clear(ctx.txs)
	for _, obj := range ctx.objects {
		obj.clearCache()
	}
	if ctx.pending != nil {
		ctx.pending.clearCache()
	}
	ctx.pending = nil
	for _, obj := range ctx.transientObjects {
		obj.clearCache()
		obj.isNew = false
	}
	ctx.transientObjects = nil
	clear(ctx.commitWritten)
	for _, obj := range ctx.commitQueue {
		// A failed first write can leave the object without an ID and
		// outside both the object cache and the pending slot.
		if obj.id == 0 {
			obj.clearCache()
		}
		obj.isNew = false
	}
	clear(ctx.commitQueue)
	ctx.commitQueue = ctx.commitQueue[:0]
}

func (ctx *Context) commit() {
	ctx.requirePersistent("commit")
	check(ctx.Err())
	if ctx.committing {
		panic("mdd: recursive commit")
	}
	ctx.committing = true
	defer func() { ctx.committing = false }()
	if hook, ok := ctx.self.(interface{ OnCommit() }); ok {
		hook.OnCommit()
	}
	ctx.flush()
	for i := 0; i < len(ctx.commitQueue); i++ {
		check(ctx.Err())
		obj := ctx.commitQueue[i]
		if obj.deleted {
			continue
		}
		obj.onCommit()

		ctx.flush()
	}
	for _, tx := range ctx.txs {
		check(ctx.Err())
		check(tx.Commit())
	}
	clear(ctx.txs)
	for _, obj := range ctx.objects {
		obj.clearFiles()
	}
	ctx.afterCommit = true
	defer func() {
		ctx.afterCommit = false
		ctx.rollback()
	}()
	var errs []error
	for _, obj := range ctx.commitQueue {
		if !ctx.commitWritten[obj] {
			continue
		}
		if hook, ok := obj.self.(afterCommitHook); ok {
			if err := safeCall(hook.OnAfterCommit); err != nil {
				errs = append(errs, fmt.Errorf("mdd: %s OnAfterCommit failed after commit: %w", hook.UID(), err))
			}
		}
	}
	check(errors.Join(errs...))
}

func (ctx *Context) rollback() {
	defer ctx.clearTxs()
	for _, tx := range ctx.txs {
		tx.Rollback()
	}
}

func (ctx *Context) newObject(tab *metaTable, id int64, data driver.DataObject) *object {
	switch {
	case id < 0:
		panic(driver.ErrInvalidID)
	case id == 0:
		ctx.checkWritable()
	default:
		if obj := ctx.objects[objectKey{tab, id}]; obj != nil {
			obj.prefetch(data)
			return obj
		}
	}
	obj := tab.factory.newObject()
	obj.initObject(ctx, tab, id, data)
	if id == 0 {
		if ctx.readOnly {
			ctx.transientObjects = append(ctx.transientObjects, obj)
			return obj
		}
		ctx.flush()
		ctx.pending = obj
		ctx.track(obj)
	} else {
		ctx.objects[objectKey{tab, id}] = obj
	}
	return obj
}

// AttrByUID finds an attribute on an existing record in this context.
// It returns nil for invalid UIDs, missing records, or unknown attributes.
func (ctx *Context) AttrByUID(uid string) *Attribute {
	modelPath, tail, ok := strings.Cut(uid, "-")
	if ctx == nil || !ok {
		return nil
	}
	idText, name, ok := strings.Cut(tail, "-")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText || name == "" {
		return nil
	}
	model := ctx.Meta().Model(modelPath)
	if model == nil || model.Path() != modelPath {
		return nil
	}
	obj := ctx.NewSet(model.Set().Path()).Get(id)
	if attr := obj.Attr(name); attr != nil && !obj.Deleted() {
		return attr
	}
	return nil
}

// FormValue returns the first value for name from the request's form or URL query.
// It parses each new request on first access and panics if parsing fails.
// A missing value or request returns an empty string.
func (ctx *Context) FormValue(name string) string {
	r := ctx.Request
	if r == nil {
		return ""
	}
	if ctx.parsedFormRequest != r {
		checkFormError(r.ParseForm())
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType == "multipart/form-data" {
			checkFormError(r.ParseMultipartForm(32 << 20))
		}
		ctx.parsedFormRequest = r
	}
	return r.Form.Get(name)
}

func checkFormError(err error) {
	if err == nil {
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
		panic(wrapHTTPError(http.StatusRequestEntityTooLarge, "The form is too large.", err))
	}
	panic(wrapHTTPError(http.StatusBadRequest, "The form could not be read.", err))
}

// SetWriter sets the output for response methods. A nil writer selects os.Stdout.
func (ctx *Context) SetWriter(w io.Writer) {
	if w == nil {
		w = os.Stdout
	}
	ctx.writer = w
}

// Header returns the response header or a local header for plain writers.
func (ctx *Context) Header() http.Header {
	if w, ok := ctx.writer.(http.ResponseWriter); ok {
		return w.Header()
	}
	if ctx.httpHeader == nil {
		ctx.httpHeader = make(http.Header)
	}
	return ctx.httpHeader
}

// WriteHeader sends an HTTP status code when the writer supports it.
func (ctx *Context) WriteHeader(statusCode int) {
	if w, ok := ctx.writer.(http.ResponseWriter); ok {
		w.WriteHeader(statusCode)
		if statusCode >= 200 || statusCode == http.StatusSwitchingProtocols {
			ctx.responseStarted = true
		}
	}
}

// Write writes p to the underlying writer.
func (ctx *Context) Write(p []byte) (int, error) {
	ctx.responseStarted = true
	return ctx.writer.Write(p)
}

// WriteText sends a UTF-8 plain text body and returns any write error.
func (ctx *Context) WriteText(text string) error {
	ctx.Header().Set("Content-Type", "text/plain; charset=utf-8")
	ctx.responseStarted = true
	_, err := io.WriteString(ctx.writer, text)
	return err
}

// WriteJSON encodes value before sending a JSON response and returns any error.
func (ctx *Context) WriteJSON(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ctx.Header().Set("Content-Type", "application/json")
	_, err = ctx.Write(data)
	return err
}

// Group column positions once per query. The driver supplies the primary ID
// separately, while each selected join has its own ID column.
func (ctx *Context) selectedSources(tab *metaTable, query *driver.Query) []selectedSource {
	if len(query.Fields) == 0 {
		return nil
	}
	sources := []selectedSource{{tab: tab, idIndex: -1}}
	for i, field := range query.Fields {
		if field.Source == "" {
			sources[0].columns = append(sources[0].columns, i)
		}
	}
	for _, join := range query.Joins {
		source := selectedSource{idIndex: -1}
		for i, field := range query.Fields {
			if field.Source != join.Alias {
				continue
			}
			if field.Column == "id" {
				source.idIndex = i
			} else {
				source.columns = append(source.columns, i)
			}
		}
		if source.idIndex >= 0 {
			source.tab = ctx.schema.storageTables[[2]string{join.Table, tab.SourceName}]
			sources = append(sources, source)
		}
	}
	return sources
}

func (tab *metaTable) normalizeIDCollections(row driver.DataObject) {
	// Drivers store collections as JSON and do not know their element types.
	for _, name := range tab.idCollections {
		if values := row[name]; values != nil {
			row[name] = driver.Cast(values, driver.TypeID, true)
		}
	}
}

// FetchSQL returns physical SQL values. Structured Fetch already performs
// these conversions in the driver.
func sqlFieldValue(col *driver.Column, value any) any {
	switch col.Type {
	case driver.TypeBoolean:
		if n, ok := value.(int64); ok {
			return n != 0
		}
	case driver.TypeDecimal:
		if n, ok := value.(float64); ok {
			return strconv.FormatFloat(n, 'f', col.Scale, 64)
		}
	case driver.TypeJSON:
		text := driver.Cast(value, driver.TypeString, false).(string)
		if text == "" {
			return nil
		}
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		var decoded any
		check(decoder.Decode(&decoded))
		return decoded
	case driver.TypeFile:
		value = driver.Cast(value, driver.TypeBinary, false)
	}
	return driver.Cast(value, col.Type, false)
}
