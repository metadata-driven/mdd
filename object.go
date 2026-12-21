package mdd

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

// Object is the common interface embedded by model types.
type Object interface {
	ID() int64
	UID() string
	String() string
	Icon() string
	Description() string

	Meta() meta.Model
	MDDContext() *Context

	Is(values ...any) bool
	IsNew() bool
	IsPredefined() bool
	Deleted() bool
	Attr(name string) *Attribute
	Attrs() []*Attribute
	// Get reads an attribute, resolving model and enum references to their values.
	Get(attr string) any
	// Changed returns the value before the first change in this transaction,
	// resolving references like Get. It returns nil, false for unchanged fields.
	Changed(name string) (old any, changed bool)
	Set(attr string, v any)
	NewAttrSet(name string) *ObjectSet
	Delete()

	objectValue
	getValue(string) (any, *metaAttribute, *Context)
}

type objectKey struct {
	tab *metaTable
	id  int64 // object id
}

type afterCommitHook interface {
	OnAfterCommit()
	UID() string
}

type objectValue interface {
	objectCore() *object
}

type object struct {
	self     objectValue
	ctx      *Context
	tab      *metaTable
	id       int64
	data     driver.DataObject
	changes  driver.DataObject
	original driver.DataObject
	isNew    bool
	loaded   bool
	deleted  bool
	deleting bool
}

var _ Object = (*object)(nil)

// ID returns zero for a new object in a read-only context.
// In a writable context it assigns an ID on first use.
func (o *object) ID() int64 {
	if o == nil {
		return 0
	}
	if o.id == 0 && o.ctx != nil && !o.ctx.readOnly && !o.deleted {
		o.ctx.txGet(o.tab, o)
	}
	return o.id
}

// UID returns the model path and numeric ID, separated by a hyphen.
// Like ID, it assigns an ID on first use in a writable context.
// New objects in a read-only context have no UID.
func (o *object) UID() string {
	if o == nil {
		return ""
	}
	if o.tab == nil || o.tab.Model == nil {
		return ""
	}
	id := o.ID()
	if id == 0 {
		return ""
	}
	return fmt.Sprintf("%s-%d", o.tab.Model.Path(), id)
}

// String returns the evaluated title for this object.
func (o *object) String() string {
	return o.presentation(func(tab *metaTable) Template { return tab.title })
}

// Icon returns the icon evaluated for this object.
func (o *object) Icon() string {
	return o.presentation(func(tab *metaTable) Template { return tab.icon })
}

// Description returns the description evaluated for this object.
func (o *object) Description() string {
	return o.presentation(func(tab *metaTable) Template { return tab.description })
}

// Meta returns the metadata for the object's model.
func (o *object) Meta() meta.Model {
	if o == nil {
		return nil
	}
	if o.tab == nil {
		return nil
	}
	return o.tab.Model
}

// MDDContext returns the object's transaction context.
func (o *object) MDDContext() *Context {
	if o == nil {
		return nil
	}
	return o.ctx
}

// Is reports whether this object matches any supplied ID or object.
func (o *object) Is(values ...any) bool {
	if o == nil || len(values) == 0 {
		return false
	}
	key := o.objectKey()
	for _, val := range values {
		if candidate, ok := val.(objectValue); ok {
			if nilModel(candidate) {
				continue
			}
			other := candidate.objectCore()
			if other == nil {
				continue
			}
			if o == other {
				return true
			}
			if o.ctx != nil && other.ctx != nil && o.ctx.app != other.ctx.app {
				continue
			}
			if otherKey := other.objectKey(); key.tab != nil && key.id > 0 && key == otherKey {
				return true
			}
		} else if id := comparableID(val); id > 0 && key.id == id {
			return true
		}
	}
	return false
}

// IsNew reports whether Add created this object in the current transaction.
// It remains true after writes and throughout commit hooks, then becomes false
// when commit or rollback completes. A nil object returns false.
func (o *object) IsNew() bool {
	return o != nil && o.isNew
}

// IsPredefined reports whether metadata declares an item with this object's ID.
// It does not access storage or assign an ID to a new object.
func (o *object) IsPredefined() bool {
	if o == nil || o.tab == nil {
		return false
	}
	_, predefined := o.tab.items[o.id]
	return predefined
}

// Deleted reports whether this object is absent from its primary source.
func (o *object) Deleted() bool {
	if o == nil {
		return true
	}
	if o.deleted {
		return true
	}
	if o.id == 0 {
		return false
	}
	if !o.loaded {
		row := o.ctx.txGet(o.tab, o)
		if row == nil {
			o.deleted = true
			return true
		}
		o.loaded = true
		o.mergeData(o.tab, row)
	}
	return false
}

// Attr returns the named attribute, or nil when it is absent.
func (o *object) Attr(name string) *Attribute {
	if o == nil || o.tab == nil {
		return nil
	}
	attr := o.tab.Attrs[name]
	if attr == nil {
		return nil
	}
	return &Attribute{owner: o, meta: attr.Attribute}
}

// Attrs returns the object's attributes in metadata order.
func (o *object) Attrs() []*Attribute {
	if o == nil || o.tab == nil {
		return nil
	}
	metaAttrs := o.tab.Model.Attrs()
	attrs := make([]*Attribute, len(metaAttrs))
	for i, metaAttr := range metaAttrs {
		attrs[i] = &Attribute{owner: o, meta: metaAttr}
	}
	return attrs
}

func (o *object) Get(attr string) any {
	if o != nil && o.tab != nil {
		if field := o.tab.Attrs[attr]; field != nil && field.Type().Set {
			return o.NewAttrSet(attr)
		}
	}
	value, field, ctx := o.getValue(attr)
	return resolveAttributeValue(value, field, ctx)
}

func (o *object) Changed(name string) (old any, changed bool) {
	value, changed := o.changedValue(name)
	if !changed {
		return nil, false
	}
	return resolveAttributeValue(value, o.tab.Attrs[name], o.ctx), true
}

func (o *object) Set(attr string, v any) {
	if o == nil {
		return
	}
	o.ctx.checkWritable()
	if o.deleted {
		panic(ErrNotFound)
	}
	metaAttr := o.attribute(attr)
	if attr == "id" {
		panic(NewHTTPError(http.StatusUnprocessableEntity, "mdd: id cannot be changed"))
	}
	if _, fixed := o.tab.items[o.id][attr]; fixed {
		panic(NewHTTPError(http.StatusUnprocessableEntity, fmt.Sprintf("mdd: %s is fixed by metadata for %s", metaAttr.Path(), o.UID())))
	}
	metaAttr.storageTable()
	if metaAttr.column == nil {
		panic(fmt.Errorf("mdd: %s has no storage column", metaAttr.Path()))
	}
	value := o.castValue(metaAttr, v)
	if o.id == 0 && metaAttr.IsCreated() && (v == nil || reflect.ValueOf(v).IsZero()) {
		value = time.Time{}
	}
	o.ctx.txSet(o)
	if o.changes == nil {
		o.changes = make(driver.DataObject)
	}
	o.changes[attr] = value
}

// Delete removes this object without changing references to it.
func (o *object) Delete() {
	if o == nil {
		return
	}
	o.ctx.requirePersistent("delete")
	o.ctx.checkWritable()
	if o.IsPredefined() {
		panic(NewHTTPError(http.StatusUnprocessableEntity, "mdd: predefined records cannot be deleted"))
	}
	if o.deleted || o.deleting {
		return
	}
	o.deleting = true
	defer func() { o.deleting = false }()
	hook, onDelete := o.self.(interface{ OnDelete() })
	_, onAfterCommit := o.self.(interface{ OnAfterCommit() })
	exists := o.id > 0
	if exists && (onDelete || onAfterCommit) {
		exists = !o.Deleted()
	}
	o.ctx.txDelete(o, exists)
	o.clearCache()
	o.deleted = true
	if onDelete && exists {
		hook.OnDelete()
	}
}

func (o *object) initObject(ctx *Context, tab *metaTable, id int64) {
	o.ctx = ctx
	o.id = id
	o.tab = tab
	o.isNew = id == 0
	if o.isNew && len(tab.defaults) != 0 {
		o.changes = make(driver.DataObject, len(tab.defaults))
		for name, value := range tab.defaults {
			o.changes[name] = cloneDataValue(value)
		}
	}
}

func (o *object) prepareCreated() {
	if o.tab.created == nil {
		return
	}
	name := o.tab.created.Name()
	if value, ok := o.changes[name].(time.Time); ok && !value.IsZero() {
		return
	}
	o.Set(name, time.Now())
}

func (o *object) onCommit() {
	if attr := o.tab.updated; attr != nil {
		name := attr.Name()
		if _, fixed := o.tab.items[o.id][name]; !fixed {
			o.Set(name, time.Now())
		}
	}
	if hook, ok := o.self.(interface{ OnCommit() }); ok {
		hook.OnCommit()
	}
}

// takeChanges merges non-file values into the cache and returns the fields to write.
func (o *object) takeChanges() driver.DataObject {
	o.rememberOriginals()
	changes := o.changes
	o.changes = nil
	for name, value := range changes {
		if o.tab.Attrs[name].Type().IsFile() {
			delete(o.data, name)
			if literal, ok := value.(string); ok {
				changes[name] = driver.NewFile(literal)
			}
			continue
		}
		if o.data == nil {
			o.data = make(driver.DataObject, len(changes))
		}
		o.data[name] = value
	}
	return changes
}

// Snapshot each field once, before its first write or an earlier Changed call.
// Read at most one row per source without flushing the buffered changes.
func (o *object) rememberOriginals() {
	if len(o.changes) == 0 {
		return
	}
	if o.original == nil {
		o.original = make(driver.DataObject, len(o.changes))
	}
	if o.isNew {
		for name := range o.changes {
			o.original[name] = nil
		}
		return
	}
	// Open transactions in storage order, starting with the primary source.
	for _, tab := range o.tab.storage {
		var row driver.DataObject
		loaded := false
		for name := range o.changes {
			if _, tracked := o.original[name]; tracked || o.tab.Attrs[name].table != tab {
				continue
			}
			value, cached := o.data[name]
			// Maps and slices may have been edited in place, and a file
			// reader may have been partially consumed.
			switch value.(type) {
			case []byte, []any, map[string]any, driver.File:
				cached = false
			}
			if !cached {
				if !loaded {
					row = o.ctx.readRow(tab, o.id)
					loaded = true
				}
				value = row[name]
				if file, ok := value.(driver.File); ok {
					// Reopening the reader after the write would read the new file.
					value = file.Bytes()
				}
			}
			o.original[name] = value
		}
	}
}

func (o *object) getValue(attr string) (any, *metaAttribute, *Context) {
	if o == nil {
		return nil, nil, nil
	}
	if o.tab == nil {
		if attr == "id" {
			return o.ID(), nil, nil
		}
		return nil, nil, nil
	}
	if attr == "id" {
		return o.ID(), o.tab.Attrs[attr], o.ctx
	}
	metaAttr := o.attribute(attr)
	if o.deleted {
		return nil, metaAttr, o.ctx
	}
	if value, fixed := o.tab.items[o.id][attr]; fixed {
		if value != nil && metaAttr.Type().IsFile() {
			value = driver.NewFile(value)
		} else {
			value = cloneDataValue(value)
		}
		return value, metaAttr, o.ctx
	}
	if value, ok := o.changes[attr]; ok {
		if !metaAttr.Type().IsFile() {
			return value, metaAttr, o.ctx
		}
		if literal, ok := value.(string); ok {
			return driver.NewFile(literal), metaAttr, o.ctx
		}
		if o.ctx.readOnly {
			return value, metaAttr, o.ctx
		}
	} else if value, ok := o.data[attr]; ok {
		return value, metaAttr, o.ctx
	}
	if o.id == 0 {
		return nil, metaAttr, o.ctx
	}
	tab := metaAttr.storageTable()
	if tab != o.tab && !o.loaded && o.Deleted() {
		return nil, metaAttr, o.ctx
	}
	row := o.ctx.txGet(tab, o)
	if row != nil {
		if tab == o.tab {
			o.loaded = true
		}
		o.mergeData(tab, row)
		return o.data[attr], metaAttr, o.ctx
	}
	if tab == o.tab {
		o.deleted = true
	}
	return nil, metaAttr, o.ctx
}

func (o *object) changedValue(name string) (any, bool) {
	if o == nil {
		return nil, false
	}
	current, pending := o.changes[name]
	old, tracked := o.original[name]
	if !tracked {
		if !pending {
			return nil, false
		}
		o.rememberOriginals()
		old = o.original[name]
	}
	attr := o.tab.Attrs[name]
	if attr.Type().IsFile() {
		return o.changedFile(attr, old)
	}
	if !pending {
		current = o.data[name]
	}
	if equalAttributeValues(attr, old, current) {
		return nil, false
	}
	return cloneDataValue(old), true
}

func (o *object) changedFile(attr *metaAttribute, old any) (any, bool) {
	name := attr.Name()
	previous, _ := old.([]byte)
	var current []byte
	if value, pending := o.changes[name]; pending {
		// Make a one-shot input replayable if inspected before the write.
		if literal, ok := value.(string); ok {
			current = []byte(literal)
		} else if value != nil {
			current = driver.NewFile(value).Bytes()
			o.changes[name] = driver.NewFile(current)
		}
	} else if file := o.ctx.readRow(attr.table, o.id)[name]; file != nil {
		if previous == nil {
			return nil, true
		}
		current = file.(driver.File).Bytes()
	}
	if bytes.Equal(previous, current) {
		return nil, false
	}
	if previous == nil {
		return nil, true
	}
	return driver.NewFile(previous), true
}

func (o *object) mergeData(tab *metaTable, row driver.DataObject) {
	if o.data == nil {
		o.data = row
		for name := range row {
			if field := o.tab.Attrs[name]; field == nil || field.table != tab {
				o.data = make(driver.DataObject, len(row))
				break
			}
		}
	}
	preserveCached := o.ctx.isAfterCommit()
	for name, item := range row {
		if field := o.tab.Attrs[name]; field != nil && field.table == tab {
			if _, cached := o.data[name]; cached && preserveCached {
				continue
			}
			o.data[name] = item
		}
	}
}

func (o *object) castValue(attr *metaAttribute, value any) any {
	info := attr.Type()
	if info.IsEnum() {
		if !info.Collection {
			return driver.Cast(attr.enumValueID(info.Enum, value), driver.TypeID, false)
		}
		if value == nil {
			return nil
		}
		list := reflect.ValueOf(value)
		if list.Kind() != reflect.Slice && list.Kind() != reflect.Array {
			panic(NewHTTPError(http.StatusUnprocessableEntity, fmt.Sprintf("mdd: %s requires a list of enum items", attr.Path())))
		}
		ids := make([]any, list.Len())
		for i := range ids {
			ids[i] = attr.enumValueID(info.Enum, list.Index(i).Interface())
		}
		return driver.Cast(ids, driver.TypeID, true)
	}
	if !info.Collection {
		result := driver.Cast(value, attr.column.Type, false)
		if attr.column.Type == driver.TypeString && info.Length > 0 {
			if size := utf8.RuneCountInString(result.(string)); size > info.Length {
				panic(NewHTTPError(http.StatusUnprocessableEntity,
					fmt.Sprintf("mdd: %s has %d characters, maximum is %d", attr.Path(), size, info.Length)))
			}
		}
		if data, ok := result.([]byte); ok && info.Length > 0 && len(data) > info.Length {
			panic(NewHTTPError(http.StatusUnprocessableEntity,
				fmt.Sprintf("mdd: %s has %d bytes, maximum is %d", attr.Path(), len(data), info.Length)))
		}
		return result
	}
	typ := collectionElementType(info)
	result := driver.Cast(value, typ, true)
	if typ == driver.TypeBinary && info.Length > 0 && result != nil {
		for i, item := range result.([]any) {
			if item == nil {
				continue
			}
			encoded := item.(string)
			size := base64.StdEncoding.DecodedLen(len(encoded))
			if strings.HasSuffix(encoded, "==") {
				size -= 2
			} else if strings.HasSuffix(encoded, "=") {
				size--
			}
			if size > info.Length {
				panic(NewHTTPError(http.StatusUnprocessableEntity,
					fmt.Sprintf("mdd: %s[%d] has %d bytes, maximum is %d", attr.Path(), i, size, info.Length)))
			}
		}
	}
	return result
}

func (o *object) setID(id int64) {
	o.id = id
	o.loaded = true
	o.deleted = false
}

func (o *object) clearCache() {
	clear(o.data)
	clear(o.changes)
	o.original = nil
	o.loaded = false
	o.deleted = false
}

func (o *object) clearFiles() {
	for name := range o.data {
		if attr := o.tab.Attrs[name]; attr != nil && attr.Type().IsFile() {
			delete(o.data, name)
		}
	}
}

func (o *object) presentation(get func(*metaTable) Template) string {
	if o == nil || o.tab == nil || o.tab.Model == nil {
		return ""
	}
	return o.execTemplate(get(o.tab))
}

func (o *object) execTemplate(template Template) string {
	if o == nil || template == nil {
		return ""
	}
	var result strings.Builder
	check(template.Execute(&result, o.self))
	return strings.TrimSpace(result.String())
}

func (o *object) attribute(name string) *metaAttribute {
	attr := o.tab.Attrs[name]
	if attr == nil {
		panic(fmt.Errorf("mdd: unknown attribute %s.%s", o.tab.Name, name))
	}
	if attr.Type().Set {
		panic(fmt.Errorf("mdd: %s is a set, not a stored attribute", attr.Path()))
	}
	return attr
}

func (o *object) objectCore() *object { return o }

func (o *object) modelObject() Object {
	if o == nil {
		return nil
	}
	return o.self.(Object)
}

func (o *object) objectKey() objectKey {
	if o == nil {
		return objectKey{}
	}
	return objectKey{tab: o.tab, id: o.ID()}
}

func comparableID(value any) int64 {
	n := reflect.ValueOf(value)
	if n.CanInt() {
		return n.Int()
	}
	if n.CanUint() {
		return int64(n.Uint())
	}
	return 0
}

func resolveAttributeValue(value any, field *metaAttribute, ctx *Context) any {
	if value == nil || field == nil {
		return value
	}
	info := field.Type()
	if !info.IsRef() {
		return value
	}
	target := reflect.TypeFor[Object]()
	if info.IsEnum() {
		target = reflect.TypeFor[EnumItem]()
	}
	if info.Collection {
		target = reflect.SliceOf(target)
	}
	return convertAttribute(value, field, ctx, target, field.Name()).Interface()
}

func cloneDataValue(value any) any {
	switch v := value.(type) {
	case []byte:
		return bytes.Clone(v)
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = cloneDataValue(item)
		}
		return result
	case map[string]any:
		result := make(map[string]any, len(v))
		for name, item := range v {
			result[name] = cloneDataValue(item)
		}
		return result
	default:
		return value
	}
}

func equalAttributeValues(attr *metaAttribute, old, current any) bool {
	// An unset reference is stored as ID zero.
	if old == nil && attr.Type().IsRef() && current == int64(0) {
		return true
	}
	if reflect.DeepEqual(old, current) {
		return true
	}
	// SQL drivers can return the same number with a different scale.
	if old == nil || current == nil || attr.Type().StorageType() != meta.TypeNumber {
		return false
	}
	if attr.Type().Collection {
		return slices.EqualFunc(old.([]any), current.([]any), equalDecimal)
	}
	return equalDecimal(old, current)
}

func equalDecimal(a, b any) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	x, xExp := normDecimal(primitiveNumber(a))
	y, yExp := normDecimal(primitiveNumber(b))
	return x == y && xExp == yExp
}

// normDecimal represents a decimal as signed digits times a power of ten.
// Keep the exponent separate so large powers never require padding the digits.
func normDecimal(text string) (string, int64) {
	var exponent int64
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		n, err := strconv.ParseInt(text[i+1:], 10, 32)
		if err != nil {
			return text, 0
		}
		text, exponent = text[:i], n
	}
	unsigned, negative := strings.CutPrefix(text, "-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0", 0
	}
	significant := strings.TrimRight(digits, "0")
	exponent += int64(len(digits) - len(significant) - len(fraction))
	if negative {
		significant = "-" + significant
	}
	return significant, exponent
}
