package mdd

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

// ObjectSet queries one model selected at runtime.
type ObjectSet struct {
	ctx    *Context
	tab    *metaTable
	query  *driver.Query
	rawSQL *driver.SQLExpression
}

type rowData struct {
	id   int64
	data driver.DataObject
}

// NewSet returns a set by model path or qualified set name.
func (ctx *Context) NewSet(name string) *ObjectSet {
	if ctx == nil {
		return nil
	}
	tab := ctx.schema.tables[name]
	if tab == nil || tab.Table == nil {
		panic(fmt.Errorf("mdd: unknown model set %q", name))
	}
	set := newObjectSet(ctx, tab)
	return &set
}

// NewAttrSet creates a set from an attribute of an object belonging to ctx.
func (ctx *Context) NewAttrSet(obj Object, name string) *ObjectSet {
	if nilModel(obj) {
		return nil
	}
	return ctx.newAttrSet(obj.objectCore(), name)
}

// NewAttrSet creates a set from an attribute in the object's transaction context.
func (o *object) NewAttrSet(name string) *ObjectSet {
	if o == nil {
		return nil
	}
	return o.MDDContext().newAttrSet(o, name)
}

func (ctx *Context) newAttrSet(owner *object, name string) *ObjectSet {
	attr := ctx.setAttribute(owner, name)
	set := ctx.NewSet(attr.Type().Node.Path())
	set.applyAttrQuery(attr, owner.self)
	return set
}

func (ctx *Context) setAttribute(owner *object, name string) *metaAttribute {
	if owner == nil || owner.tab == nil {
		panic("mdd: set attribute owner has no initialized model")
	}
	attr := owner.tab.Attrs[name]
	if attr == nil {
		panic(fmt.Errorf("mdd: unknown attribute %s.%s", owner.tab.Name, name))
	}
	if !attr.Type().Set {
		panic(fmt.Errorf("mdd: %s is not a set", attr.Path()))
	}
	if ctx == nil || ctx.app == nil {
		panic(fmt.Errorf("mdd: %s requires an active transaction context", attr.Path()))
	}
	if owner.ctx != ctx {
		panic(fmt.Errorf("mdd: %s requires the owner's transaction context", attr.Path()))
	}
	return attr
}

func (s *ObjectSet) applyAttrQuery(attr *metaAttribute, owner any) {
	if attr.Type().Node.Path() != s.tab.Model.Path() {
		panic("mdd: set attribute " + attr.Path() + " does not match model " + s.tab.Model.Path())
	}
	s.query = s.ctx.schema.parseQuery(attr.Query(), s.tab.Model.Set().Path(), owner)
}

// NewSQLQuery creates a model set selected by a driver-native SQL query.
// The first column must contain model IDs. The statement controls selection.
func (ctx *Context) NewSQLQuery(name, statement string, args ...any) *ObjectSet {
	return ctx.NewSet(name).withSQLQuery(statement, args)
}

// Model returns the metadata for this set's model.
func (s *ObjectSet) Model() meta.Model {
	if s == nil {
		return nil
	}
	return s.tab.Model
}

func newObjectSet(ctx *Context, tab *metaTable) ObjectSet {
	return ObjectSet{ctx: ctx, tab: tab, query: &driver.Query{Table: tab.Table.Name}}
}

func (s *ObjectSet) Get(id int64) Object {
	return s.get(id).modelObject()
}

func (s *ObjectSet) get(id int64) *object {
	if s == nil {
		return nil
	}
	if id <= 0 {
		panic(driver.ErrInvalidID)
	}
	return s.ctx.newObject(s.tab, id, nil)
}

func (s *ObjectSet) GetObject(id int64) any {
	return s.Get(id)
}

// Add creates an object with defaults overridden by single-value equality filters.
func (s *ObjectSet) Add() Object {
	return s.add().modelObject()
}

func (s *ObjectSet) add() *object {
	if s == nil {
		return nil
	}
	obj := s.ctx.newObject(s.tab, 0, nil)
	if s.rawSQL != nil {
		return obj
	}
	for _, filter := range s.query.Filters {
		if filter.Source != "" || filter.Column == "id" || filter.Op != driver.OpEqual || len(filter.Values) != 1 {
			continue
		}
		value := cloneDataValue(filter.Values[0])
		field := s.tab.Attrs[filter.Column]
		if field.Type().IsEnum() {
			// Filters store IDs, but enum setters require the corresponding items.
			value = resolveAttributeValue(value, field, s.ctx)
		}
		obj.modelObject().Set(filter.Column, value)
	}
	return obj
}

func (s *ObjectSet) newObject(row rowData) *object {
	if s == nil || row.id == 0 {
		return nil
	}
	return s.ctx.newObject(s.tab, row.id, row.data)
}

// Delete removes the objects selected by the current query.
func (s *ObjectSet) Delete() {
	if s == nil {
		return
	}
	s.ctx.requirePersistent("delete")
	s.ctx.checkWritable()
	for obj := range s.all() {
		obj.Delete()
	}
}

func (s *ObjectSet) IDs() (ids []int64) {
	for r := range s.rows(true, false) {
		ids = append(ids, r.id)
	}
	return
}

// All executes the query when iteration begins.
func (s *ObjectSet) All() iter.Seq[Object] {
	return mapSeq(s.all(), (*object).modelObject)
}

// AllFiltered iterates over the query results for which match returns true.
func (s *ObjectSet) AllFiltered(match func(Object) bool) iter.Seq[Object] {
	return filterSeq(s.All(), match)
}

// Fetch calls fn for each object in the query and returns the set.
func (s *ObjectSet) Fetch(fn func(Object)) *ObjectSet {
	for obj := range s.All() {
		fn(obj)
	}
	return s
}

// Select prefetches attributes, including paths through single model references.
// For native SQL, list the columns following the ID in result order.
func (s *ObjectSet) Select(names ...string) *ObjectSet {
	if s == nil {
		return nil
	}
	for _, name := range names {
		if s.rawSQL != nil && strings.Contains(name, ".") {
			panic("mdd: native SQL selection requires primary table attributes")
		}
		s.ctx.schema.selectField(s.tab, s.query, name)
	}
	return s
}

// Query adds selected fields, conditions and ordering from an xquery expression.
// Nonzero limits and cursors replace the current values.
func (s *ObjectSet) Query(expr string) *ObjectSet {
	if s == nil {
		return nil
	}
	q := s.ctx.schema.parseQuery(expr, s.tab.Model.Set().Path(), s.ctx.self)
	if s.rawSQL != nil {
		for _, field := range q.Fields {
			if field.Source != "" {
				panic("mdd: native SQL selection requires primary table attributes")
			}
		}
	}
	addQueryJoins(s.query, q.Joins...)
	addQueryFields(s.query, q.Fields...)
	s.query.Filters = append(s.query.Filters, q.Filters...)
	s.query.Order = append(s.query.Order, q.Order...)
	if q.Limit != 0 {
		s.query.Limit = q.Limit
	}
	if q.Cursor != 0 {
		s.query.Cursor = q.Cursor
	}
	return s
}

// Where adds a condition to the query. Multiple conditions are combined with AND.
func (s *ObjectSet) Where(name, op string, values ...any) *ObjectSet {
	if s == nil {
		return nil
	}
	filter := s.ctx.schema.queryFilter(s.tab, s.query, name, op, values)
	s.query.Filters = append(s.query.Filters, filter)
	return s
}

// Filter adds an equality condition. Multiple values are alternatives.
func (s *ObjectSet) Filter(name string, values ...any) *ObjectSet {
	return s.Where(name, driver.OpEqual, values...)
}

// WhereContainsAll matches collections containing every supplied value.
func (s *ObjectSet) WhereContainsAll(name string, values ...any) *ObjectSet {
	return s.Where(name, OpContainsAll, values...)
}

// WhereContainsAny matches collections containing at least one supplied value.
func (s *ObjectSet) WhereContainsAny(name string, values ...any) *ObjectSet {
	return s.Where(name, OpContainsAny, values...)
}

// SetOrder sets the sort columns. A trailing "-" selects descending order.
// A trailing "+" or an unmarked column selects ascending order.
func (s *ObjectSet) SetOrder(names ...string) *ObjectSet {
	if s == nil {
		return nil
	}
	order := make([]driver.QueryOrder, 0, len(names))
	for _, name := range names {
		name, desc := strings.CutSuffix(name, "-")
		if !desc {
			name = strings.TrimSuffix(name, "+")
		}
		if name == "" {
			panic("mdd: empty order column")
		}
		field, _ := s.ctx.schema.resolveQueryField(s.tab, s.query, name)
		order = append(order, driver.QueryOrder{QueryField: field, Desc: desc})
	}
	s.query.Order = order
	return s
}

// SetLimit sets the maximum number of results of a structured query. Zero removes the limit.
func (s *ObjectSet) SetLimit(n int64) *ObjectSet {
	if s == nil {
		return nil
	}
	if n < 0 {
		panic(fmt.Errorf("mdd: invalid limit %d", n))
	}
	s.query.Limit = n
	return s
}

// Limit returns the configured result limit. Zero means unlimited.
func (s *ObjectSet) Limit() int64 {
	if s == nil {
		return 0
	}
	return s.query.Limit
}

// SetCursor resumes the query after id in query order. Zero starts at the beginning.
func (s *ObjectSet) SetCursor(id int64) *ObjectSet {
	if s == nil {
		return nil
	}
	if id < 0 {
		panic(driver.ErrInvalidID)
	}
	s.query.Cursor = id
	return s
}

// WhereSQL adds a driver-native WHERE predicate, combined with AND.
// Reference the primary table as j0 and bind values with ? placeholders.
func (s *ObjectSet) WhereSQL(predicate string, args ...any) *ObjectSet {
	if s == nil {
		return nil
	}
	s.query.SQLFilters = append(s.query.SQLFilters, newSQLExpression(predicate, args))
	return s
}

func (s *ObjectSet) withSQLQuery(statement string, args []any) *ObjectSet {
	if s == nil {
		return nil
	}
	expression := newSQLExpression(statement, args)
	s.rawSQL = &expression
	return s
}

func newSQLExpression(text string, args []any) driver.SQLExpression {
	if strings.TrimSpace(text) == "" {
		panic("mdd: empty SQL expression")
	}
	args = slices.Clone(args)
	for i, arg := range args {
		if data, ok := arg.([]byte); ok {
			args[i] = slices.Clone(data)
		}
	}
	return driver.SQLExpression{Text: text, Args: args}
}

// Count returns the number of objects in the current query.
func (s *ObjectSet) Count() (count int64) {
	for range s.rows(true, false) {
		count++
	}
	return
}

// Exists reports whether the current query contains at least one object.
func (s *ObjectSet) Exists() bool {
	return seqFirst(s.rows(true, true)).id != 0
}

func (s *ObjectSet) First() Object {
	return s.first().modelObject()
}

func (s *ObjectSet) first() *object {
	return s.newObject(seqFirst(s.rows(false, true)))
}

func (s *ObjectSet) Last() Object {
	return s.last().modelObject()
}

func (s *ObjectSet) last() *object {
	return s.newObject(seqLast(s.rows(false, false)))
}

func (s *ObjectSet) FindOrAdd() Object {
	return s.findOrAdd().modelObject()
}

func (s *ObjectSet) findOrAdd() *object {
	if result := s.first(); result != nil {
		return result
	}
	return s.add()
}

// FindOrAddBy finds the first match or creates an object using an additional equality filter.
// It leaves the set's query unchanged.
func (s *ObjectSet) FindOrAddBy(name string, val any) Object {
	return s.findOrAddBy(name, val).modelObject()
}

func (s *ObjectSet) findOrAddBy(name string, val any) *object {
	return s.clone().Filter(name, val).findOrAdd()
}

func (s *ObjectSet) Find() Object {
	return s.First()
}

func (s *ObjectSet) MustFind() Object {
	return s.mustFind().modelObject()
}

func (s *ObjectSet) mustFind() *object {
	if result := s.first(); result != nil {
		return result
	}
	panic(ErrNotFound)
}

func (s *ObjectSet) FindBy(name string, value any) Object {
	return s.findBy(name, value).modelObject()
}

func (s *ObjectSet) findBy(name string, value any) *object {
	return s.clone().Filter(name, value).first()
}

func (s *ObjectSet) all() iter.Seq[*object] {
	return mapSeq(s.rows(false, false), s.newObject)
}

func (s *ObjectSet) rows(idsOnly, firstOnly bool) iter.Seq[rowData] {
	if s == nil {
		return func(func(rowData) bool) {}
	}
	c := s.clone()
	if idsOnly {
		c.query.Fields = nil
	}
	if firstOnly {
		c.query.Limit = 1
	}
	return func(yield func(rowData) bool) {
		c.ctx.txFetch(c.tab, c.query, c.rawSQL, func(row rowData) error {
			if !yield(row) {
				return driver.ErrBreak
			}
			return nil
		})
	}
}

func (s *ObjectSet) clone() *ObjectSet {
	if s == nil {
		return nil
	}
	q := *s.query
	q.Joins = slices.Clone(q.Joins)
	q.Fields = slices.Clone(q.Fields)
	q.Filters = slices.Clone(q.Filters)
	q.Order = slices.Clone(q.Order)
	q.SQLFilters = slices.Clone(q.SQLFilters)
	set := *s
	set.query = &q
	return &set
}
