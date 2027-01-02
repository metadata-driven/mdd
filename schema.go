package mdd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
	"github.com/metadata-driven/mdd/xquery"
)

// schema contains storage schemas and predefined records.
type schema struct {
	config         meta.Config
	databases      []*driver.Database
	databaseByName map[string]*driver.Database
	items          []schemaItem
	tables         map[string]*metaTable    // Keyed by model path and query root.
	storageTables  map[[2]string]*metaTable // Keyed by physical table name and source name.
	prepared       bool
	factories      map[reflect.Type]objectFactory
	queries        sync.Map
	queryTemplates *templateCache
}

// Configurations are registered and prepared during startup.
var schemas = make(map[meta.Config]*schema)

func schemaByConfig(config meta.Config) *schema {
	if s := schemas[config]; s != nil {
		return s
	}
	s := &schema{
		config:    config,
		factories: make(map[reflect.Type]objectFactory),
	}
	schemas[config] = s
	return s
}

func (s *schema) prepare() error {
	if s.prepared {
		return nil
	}
	if err := s.convert(); err != nil {
		return fmt.Errorf("convert metadata: %w", err)
	}
	for _, model := range s.config.AllModels() {
		factory, err := s.factoryFor(model.GoType())
		if err != nil {
			return fmt.Errorf("schema: model %s: %w", model.Path(), err)
		}
		s.tables[model.Path()].factory = factory
	}
	if err := s.warmTemplates(); err != nil {
		return err
	}
	s.prepared = true
	return nil
}

func (s *schema) metaTableByType(typ reflect.Type) *metaTable {
	if s.prepared {
		if model := s.config.ModelByType(typ); model != nil {
			if table := s.tables[model.Path()]; table != nil && table.factory.typ == typ {
				return table
			}
		}
	}
	panic(fmt.Errorf("mdd: unknown model type %v", typ))
}

func (s *schema) factoryFor(typ reflect.Type) (objectFactory, error) {
	if typ == nil {
		return objectFactory{}, nil
	}
	factory, ok := s.factories[typ]
	if !ok {
		var err error
		factory, err = newObjectFactory(typ)
		if err != nil {
			return objectFactory{}, err
		}
		s.factories[typ] = factory
	}
	return factory, nil
}

func (s *schema) convertQuery(q *xquery.Query) *driver.Query {
	tab := s.tables[q.From]
	if tab == nil || tab.Table == nil {
		panic(fmt.Errorf("mdd: unknown query source %q", q.From))
	}
	result := &driver.Query{Table: tab.Table.Name, Limit: q.Limit, Cursor: q.Cursor}
	for _, field := range q.Select {
		s.selectField(tab, result, field.String())
	}
	for _, condition := range q.Where {
		name := condition.Field.String()
		result.Filters = append(result.Filters, s.queryFilter(tab, result, name, condition.Op, condition.Values))
	}
	for _, order := range q.Order {
		name := order.Field.String()
		field, _ := s.resolveQueryField(tab, result, name)
		result.Order = append(result.Order, driver.QueryOrder{QueryField: field, Desc: order.Desc})
	}
	return result
}

// resolveQueryField follows model references, adds the required joins, and
// returns the storage field and its attribute metadata.
func (s *schema) resolveQueryField(root *metaTable, query *driver.Query, name string) (driver.QueryField, *metaAttribute) {
	if name == "" {
		panic(fmt.Errorf("mdd: empty query field on %s", root.Name))
	}
	current := root
	source := ""
	end := 0
	for part := range xquery.Field(name).Parts() {
		end += len(part)
		last := end == len(name)
		if last && part == "id" {
			return driver.QueryField{Source: source, Column: "id"}, nil
		}
		attr := current.Attrs[part]
		if attr == nil || attr.column == nil || attr.table == nil || attr.table.Table == nil {
			panic(fmt.Errorf("mdd: unknown query field %s.%s", current.Name, part))
		}
		if attr.table.Database != root.Database {
			panic(fmt.Errorf("mdd: query field %s.%s is stored in a different database", root.Name, name))
		}
		if attr.table.Table != current.Table {
			panic(fmt.Errorf("mdd: query field %s.%s is not stored in its model's primary table", root.Name, name))
		}
		field := driver.QueryField{Source: source, Column: attr.column.Name}
		if last {
			return field, attr
		}
		alias := name[:end]
		info := attr.Type()
		if info.Collection || info.Set || !info.IsModel() {
			panic(fmt.Errorf("mdd: query path %s.%s is not a single model reference", root.Name, alias))
		}
		target := s.tables[info.Model.Path()]
		if target == nil || target.Table == nil || target.Database == nil {
			panic(fmt.Errorf("mdd: query reference %s has no storage table", info.Model.Path()))
		}
		if target.Database != root.Database {
			panic(fmt.Errorf("mdd: query path %s.%s joins different databases", root.Name, alias))
		}
		addQueryJoins(query, driver.QueryJoin{
			QueryField: field,
			Table:      target.Table.Name,
			Alias:      alias,
		})
		current = target
		source = alias
		end++
	}
	panic(fmt.Errorf("mdd: invalid query field %s.%s", root.Name, name))
}

func (s *schema) selectField(root *metaTable, query *driver.Query, name string) {
	field, _ := s.resolveQueryField(root, query, name)
	// Keep the stored reference even when the left join finds no target.
	// The joined ID tells us which object can receive the selected values.
	for _, join := range query.Joins {
		if field.Source == join.Alias || strings.HasPrefix(field.Source, join.Alias+".") {
			addQueryFields(query, join.QueryField, driver.QueryField{Source: join.Alias, Column: "id"})
		}
	}
	if field.Column != "id" {
		addQueryFields(query, field)
	}
}

func addQueryFields(query *driver.Query, fields ...driver.QueryField) {
	for _, field := range fields {
		if !slices.Contains(query.Fields, field) {
			query.Fields = append(query.Fields, field)
		}
	}
}

func (s *schema) queryFilter(root *metaTable, query *driver.Query, name, op string, values []any) driver.QueryFilter {
	field, attr := s.resolveQueryField(root, query, name)
	if op == driver.OpContainsAll || op == driver.OpContainsAny {
		if attr == nil || !attr.Type().Collection {
			panic(fmt.Errorf("mdd: operator %s requires a collection: %s.%s", op, root.Name, name))
		}
		if len(values) == 0 {
			panic(fmt.Errorf("mdd: operator %s requires at least one value", op))
		}
		return driver.QueryFilter{QueryField: field, Op: op, Values: castCollectionQueryValues(attr, values)}
	}
	return driver.QueryFilter{QueryField: field, Op: op, Values: castQueryValues(attr, values)}
}

type staticQuery struct {
	parsed *xquery.Query
	query  *driver.Query
}

func (s *schema) parseQuery(queryExpr string, defaultFrom string, obj any) *driver.Query {
	template := must(s.queryTemplates.parse(queryExpr))
	var buf bytes.Buffer
	check(template.Execute(&buf, obj))
	resultExpr := buf.String()
	static := resultExpr == queryExpr
	key := [2]string{queryExpr, defaultFrom}
	if static {
		if value, ok := s.queries.Load(key); ok {
			cached := value.(*staticQuery)
			if cached.query == nil {
				return s.convertQuery(cached.parsed)
			}
			return copyPtr(cached.query)
		}
	}
	queryExpr = resultExpr
	var args xquery.Args
	if defaultFrom != "" {
		args = xquery.Args{"from": defaultFrom}
	}
	q := must(xquery.Parse(queryExpr, args))
	if defaultFrom != "" {
		defaultTable := s.tables[defaultFrom]
		queryTable := s.tables[q.From]
		if queryTable != nil && queryTable != defaultTable {
			panic(fmt.Errorf("mdd: query source %q does not match %q", q.From, defaultFrom))
		}
	}
	result := s.convertQuery(q)
	if !static {
		return result
	}
	cached := &staticQuery{parsed: q, query: result}
	for _, filter := range result.Filters {
		for _, value := range filter.Values {
			if _, ok := value.(driver.File); ok {
				// A file reader has mutable state, so recreate it from the parsed query.
				cached.query = nil
			}
		}
	}
	if cached.query != nil {
		// Cached elements are read-only. Appending must allocate separate storage.
		result.Joins = slices.Clip(result.Joins)
		result.Fields = slices.Clip(result.Fields)
		result.Order = slices.Clip(result.Order)
		result.Filters = slices.Clip(result.Filters)
		result.SQLFilters = slices.Clip(result.SQLFilters)
	}
	actual, _ := s.queries.LoadOrStore(key, cached)
	cached = actual.(*staticQuery)
	if cached.query == nil {
		return result
	}
	return copyPtr(cached.query)
}

func addQueryJoins(query *driver.Query, joins ...driver.QueryJoin) {
	for _, join := range joins {
		found := false
		for _, existing := range query.Joins {
			if existing.Alias == join.Alias {
				if existing != join {
					panic(fmt.Errorf("mdd: conflicting query join %s", join.Alias))
				}
				found = true
				break
			}
		}
		if !found {
			query.Joins = append(query.Joins, join)
		}
	}
}

func castQueryValues(attr *metaAttribute, values []any) []any {
	typ := driver.TypeID
	var enum meta.Enum
	if attr != nil {
		typ = attr.column.Type
		enum = attr.Type().Enum
	}
	result := make([]any, len(values))
	for i, value := range values {
		if enum != nil {
			value = enumQueryValue(attr, enum, value)
		}
		value = driver.Cast(value, typ, false)
		switch typ {
		case driver.TypeFile:
			value = must(driver.FileBytes(value))
		}
		result[i] = value
	}
	return result
}

func enumQueryValue(attr *metaAttribute, enum meta.Enum, value any) any {
	switch v := value.(type) {
	case EnumItem:
		return attr.enumValueID(enum, v)
	case string:
		if item := enum.Item(v); item != nil {
			return item.ID()
		}
	}
	return value
}

func collectionElementType(info meta.TypeInfo) driver.DataType {
	switch info.StorageType() {
	case meta.TypeID:
		return driver.TypeID
	case meta.TypeBool:
		return driver.TypeBoolean
	case meta.TypeInt:
		return driver.TypeInteger
	case meta.TypeNumber:
		return driver.TypeDecimal
	case meta.TypeDatetime:
		return driver.TypeDatetime
	case meta.TypeString:
		return driver.TypeString
	case meta.TypeBinary:
		return driver.TypeBinary
	default:
		panic(fmt.Errorf("mdd: unsupported collection type %s", info))
	}
}

func castCollectionQueryValues(attr *metaAttribute, values []any) []any {
	info := attr.Type()
	typ := collectionElementType(info)
	enum := info.Enum
	items := make([]any, len(values))
	for i, value := range values {
		if enum != nil {
			value = enumQueryValue(attr, enum, value)
		}
		items[i] = value
	}
	result := driver.Cast(items, typ, true).([]any)
	for i, value := range result {
		switch typ {
		case driver.TypeID, driver.TypeInteger:
			result[i] = driver.Cast(value, typ, false)
		case driver.TypeDecimal:
			if value == nil {
				result[i] = json.Number("0")
			}
		case driver.TypeString, driver.TypeBoolean:
			if value == nil {
				result[i] = driver.Cast(nil, typ, false)
			}
		}
	}
	return result
}

// metaTable maps a model or one of its attributes to its storage table.
// Name is the full model path.
// Database and Table may be nil when the model has no corresponding storage.
// Attrs maps attribute names to their metadata and primary source tables.
type metaTable struct {
	Name          string
	Model         meta.Model
	SourceName    string
	Source        meta.Source
	Database      *driver.Database
	Table         *driver.Table
	Attrs         map[string]*metaAttribute
	defaults      driver.DataObject
	items         map[int64]driver.DataObject // Fields fixed by metadata for each predefined ID.
	factory       objectFactory
	storage       []*metaTable
	idCollections []string
	created       *metaAttribute
	updated       *metaAttribute
	title         Template
	description   Template
	icon          Template
}

type metaAttribute struct {
	meta.Attribute
	table  *metaTable
	column *driver.Column
	unit   Template
}

func (table *metaTable) hasAttr(name string, typ driver.DataType) bool {
	attr := table.Attrs[name]
	return attr != nil && attr.column != nil && attr.column.Type == typ
}

func (a *metaAttribute) storageTable() *metaTable {
	if a.table == nil || a.table.Table == nil || a.table.Database == nil {
		panic(fmt.Errorf("mdd: %s has no storage table", a.Path()))
	}
	return a.table
}

func (a *metaAttribute) enumValueID(enum meta.Enum, value any) any {
	if nilModel(value) {
		return nil
	}
	if item, ok := value.(EnumItem); ok && item.Kind() == meta.KindEnumItem && item.Parent() == enum {
		id := item.ID()
		if enum.ItemByID(id) == item {
			return id
		}
	}
	panic(NewHTTPError(http.StatusUnprocessableEntity, fmt.Sprintf("mdd: %s requires an item of %s", a.Path(), enum.Path())))
}

// schemaItem is a predefined record for one source and table.
// Its values contain only fields stored in that source and exclude the ID.
type schemaItem struct {
	source string
	table  *driver.Table
	id     int64
	values driver.DataObject
}

func (s *schema) convert() (err error) {
	cfg := s.config
	if cfg == nil {
		return fmt.Errorf("schema: config is nil")
	}
	// Metadata implementations can report invalid relationships through a panic.
	defer func() {
		if v := recover(); v != nil {
			if e, ok := v.(error); ok {
				err = fmt.Errorf("schema: %w", e)
			} else {
				err = fmt.Errorf("schema: %v", v)
			}
		}
	}()
	// Rebuild the storage metadata if an earlier prepare attempt failed.
	s.databases = nil
	s.databaseByName = make(map[string]*driver.Database)
	s.items = nil
	s.tables = make(map[string]*metaTable)
	s.storageTables = make(map[[2]string]*metaTable)
	for _, source := range cfg.Sources() {
		if source == nil || source.Name() == "" {
			return fmt.Errorf("schema: invalid source")
		}
		if s.databaseByName[source.Name()] != nil {
			return fmt.Errorf("schema: duplicate source %q", source.Name())
		}
		db := &driver.Database{Name: source.Name(), Connection: source.Conn(), Options: copyOptions(source.Options())}
		s.databases = append(s.databases, db)
		s.databaseByName[db.Name] = db
	}
	for _, model := range cfg.AllModels() {
		if err := s.convertModel(model); err != nil {
			return err
		}
	}
	for _, d := range s.databases {
		d.TableByName("") // warm cache
	}
	return nil
}

func copyOptions(in map[string]any) driver.Options {
	if len(in) == 0 {
		return nil
	}
	out := driver.Options{}
	maps.Copy(out, in)
	return out
}

func column(attr meta.Attribute) (*driver.Column, error) {
	info := attr.Type()
	col := &driver.Column{Name: attr.Name(), PreviousName: attr.PreviousName(), Options: copyOptions(attr.Options())}
	if info.Collection {
		col.Type = driver.TypeJSON
		return col, nil
	}
	switch info.StorageType() {
	case "":
		return nil, fmt.Errorf("schema: %s has no storage type", attr.Path())
	case meta.TypeID:
		col.Type = driver.TypeID
	case meta.TypeBool:
		col.Type = driver.TypeBoolean
	case meta.TypeInt:
		col.Type = driver.TypeInteger
	case meta.TypeNumber:
		col.Type = driver.TypeDecimal
		col.Precision = info.Precision
		col.Scale = info.Scale
	case meta.TypeDatetime:
		col.Type = driver.TypeDatetime
	case meta.TypeString:
		col.Type = driver.TypeString
		col.Length = info.Length
	case meta.TypeBinary:
		col.Type = driver.TypeBinary
		col.Length = info.Length
	case meta.TypeFile:
		col.Type = driver.TypeFile
	case meta.TypeJSON:
		col.Type = driver.TypeJSON
	default:
		return nil, fmt.Errorf("schema: %s has unsupported type %q", attr.Path(), info)
	}
	return col, nil
}

func (s *schema) convertModel(model meta.Model) error {
	newTable := func(source meta.Source) *metaTable {
		tab := &metaTable{Name: model.Path(), Model: model, Source: source}
		if source != nil {
			tab.SourceName = source.Name()
			tab.Database = s.databaseByName[tab.SourceName]
		}
		return tab
	}
	tab := newTable(model.Source())
	tab.Attrs = make(map[string]*metaAttribute, len(model.Attrs()))
	for _, attr := range model.Attrs() {
		tab.Attrs[attr.Name()] = &metaAttribute{Attribute: attr}
	}
	set := model.Set()
	s.tables[model.Path()] = tab
	s.tables[set.Path()] = tab

	tableName := strings.ReplaceAll(set.Path(), ".", "_")
	previousTable := strings.ReplaceAll(set.PreviousPath(), ".", "_")
	owner := model.Path()
	ensureTable := func(source meta.Source) (*metaTable, error) {
		if source == nil {
			return nil, fmt.Errorf("schema: %s has no source", owner)
		}
		name := source.Name()
		db := s.databaseByName[name]
		if db == nil {
			return nil, fmt.Errorf("schema: %s has unknown source %q", owner, name)
		}
		key := [2]string{tableName, name}
		if storage := s.storageTables[key]; storage != nil {
			if other := storage.Model.Path(); other != owner {
				return nil, fmt.Errorf("schema: %s and %s use table %q in source %q", owner, other, tableName, name)
			}
			return storage, nil
		}
		storage := tab
		if name != tab.SourceName {
			storage = newTable(source)
		}
		storage.Table = &driver.Table{Name: tableName, PreviousName: previousTable}
		db.Tables = append(db.Tables, storage.Table)
		s.storageTables[key] = storage
		return storage, nil
	}

	id := tab.Attrs["id"]
	if id == nil || id.Type().PrimitiveTypeName() != meta.TypeID {
		return fmt.Errorf("schema: %s requires an int64 id", model.Path())
	}
	if model.Source() != nil {
		if _, err := ensureTable(model.Source()); err != nil {
			return err
		}
	}
	for _, attr := range model.Attrs() {
		if attr.Name() == "id" || attr.Type().Set {
			continue
		}
		storage, err := ensureTable(attr.Source())
		if err != nil {
			return err
		}
		field := tab.Attrs[attr.Name()]
		field.table = storage
		col, err := column(attr)
		if err != nil {
			return err
		}
		storage.Table.Columns = append(storage.Table.Columns, col)
		field.column = col
		if info := attr.Type(); info.Collection && info.StorageType() == meta.TypeID {
			storage.idCollections = append(storage.idCollections, col.Name)
		}
		if literal := attr.DefaultValue(); literal != nil {
			value, err := itemValue(attr, literal)
			if err != nil {
				return err
			}
			// Keep file literals reusable. Each read and write gets its own reader.
			if attr.Type().Collection {
				value = driver.Cast(value, collectionElementType(attr.Type()), true)
			} else if !attr.Type().IsFile() {
				value = driver.Cast(value, col.Type, false)
			}
			if tab.defaults == nil {
				tab.defaults = make(driver.DataObject)
			}
			tab.defaults[attr.Name()] = value
		}
		switch {
		case attr.IsCreated():
			tab.created = field
		case attr.IsUpdated():
			tab.updated = field
		}
	}
	for _, idx := range model.Indexes() {
		kind := idx.IndexType()
		var indexType driver.IndexType
		switch kind {
		case meta.IndexTypeRegular:
			indexType = driver.IndexTypeIndex
		case meta.IndexTypeUnique:
			indexType = driver.IndexTypeUnique
		case meta.IndexTypeFulltext:
			indexType = driver.IndexTypeFulltext
		default:
			return fmt.Errorf("schema: %s has unsupported index type %q", idx.Path(), kind)
		}
		storage, err := ensureTable(idx.Source())
		if err != nil {
			return err
		}
		table := storage.Table
		var names []string
		for _, attr := range idx.Attrs() {
			name := attr.Name()
			if name != "id" && columnByName(table, name) == nil {
				return fmt.Errorf("schema: index %s requires column %q in table %q in source %q", idx.Path(), name, table.Name, idx.Source().Name())
			}
			names = append(names, name)
		}
		if indexByName(table, idx.Name()) != nil {
			return fmt.Errorf("schema: duplicate index %s", idx.Path())
		}
		table.Indexes = append(table.Indexes, &driver.Index{
			Name:    idx.Name(),
			Type:    indexType,
			Columns: names,
			Options: copyOptions(idx.Options()),
		})
	}
	if source := id.Source(); source != nil {
		if storage := s.storageTables[[2]string{tableName, source.Name()}]; storage != nil && storage.Model.Path() == owner {
			id.table = storage
		}
	}
	tab.storage = []*metaTable{tab}
	seen := map[*metaTable]bool{tab: true}
	for _, attr := range model.Attrs() {
		storage := tab.Attrs[attr.Name()].table
		if storage != nil && !seen[storage] {
			seen[storage] = true
			tab.storage = append(tab.storage, storage)
		}
	}
	items := model.Predefined()
	if len(items) != 0 {
		tab.items = make(map[int64]driver.DataObject, len(items))
	}
	for _, item := range items {
		id := item.ID()
		if _, exists := tab.items[id]; exists {
			return fmt.Errorf("schema: %s has duplicate id %d", item.Path(), id)
		}
		data := item.Data()
		fields := make(driver.DataObject, len(data))
		tab.items[id] = fields
		rows := map[string]driver.DataObject{}
		for _, db := range s.databases {
			storage := s.storageTables[[2]string{tableName, db.Name}]
			if storage != nil && storage.Model.Path() == owner {
				rows[db.Name] = driver.DataObject{}
			}
		}
		if len(rows) == 0 {
			return fmt.Errorf("schema: %s has no storage source", item.Path())
		}
		for key, val := range data {
			attr := tab.Attrs[key]
			if attr == nil || attr.column == nil {
				return fmt.Errorf("schema: %s has invalid field %q", item.Path(), key)
			}
			val, err := itemValue(attr, val)
			if err != nil {
				return err
			}
			rows[attr.table.SourceName][key] = val
			if !attr.Type().IsFile() {
				val = driver.Cast(val, attr.column.Type, false)
			}
			fields[key] = val
		}
		for _, db := range s.databases {
			if values, ok := rows[db.Name]; ok {
				table := s.storageTables[[2]string{tableName, db.Name}].Table
				s.items = append(s.items, schemaItem{source: db.Name, table: table, id: id, values: values})
			}
		}
	}
	return nil
}

func columnByName(t *driver.Table, name string) *driver.Column {
	for _, c := range t.Columns {
		if c != nil && c.Name == name {
			return c
		}
	}
	return nil
}

func indexByName(t *driver.Table, name string) *driver.Index {
	for _, i := range t.Indexes {
		if i != nil && i.Name == name {
			return i
		}
	}
	return nil
}

func itemValue(attr meta.Attribute, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	info := attr.Type()
	if info.Collection {
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Array && rv.Kind() != reflect.Slice {
			return nil, fmt.Errorf("schema: %s requires a list", attr.Path())
		}
		out := make([]any, rv.Len())
		for i := range out {
			value, err := itemScalarValue(info, rv.Index(i).Interface())
			if err != nil {
				return nil, fmt.Errorf("schema: %s[%d]: %w", attr.Path(), i, err)
			}
			if info.PrimitiveTypeName() == meta.TypeBinary && value != nil {
				if text, ok := value.(string); ok {
					value = []byte(text)
				}
			}
			out[i] = value
		}
		return out, nil
	}
	value, err := itemScalarValue(info, v)
	if err != nil {
		return nil, fmt.Errorf("schema: %s: %w", attr.Path(), err)
	}
	return value, nil
}

func itemScalarValue(info meta.TypeInfo, v any) (any, error) {
	if v != nil && info.IsRef() {
		return info.ResolveItemID(v)
	}
	return v, nil
}
