package mdd

import (
	"iter"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

// Set is a typed view of a model query.
type Set[T any] struct {
	set ObjectSet
}

func (s *Set[T]) objectSet() *ObjectSet {
	if s == nil {
		return nil
	}
	return &s.set
}

func typedObject[T any](obj *object) *T {
	if obj == nil {
		return nil
	}
	return any(obj.self).(*T)
}

// Model returns the metadata for this set's model.
func (s *Set[T]) Model() meta.Model {
	return s.objectSet().Model()
}

func (s *Set[T]) Get(id int64) *T {
	return typedObject[T](s.objectSet().get(id))
}

func (s *Set[T]) GetObject(id int64) any {
	obj := s.Get(id)
	if obj == nil {
		return nil
	}
	return obj
}

// Add creates an object with defaults overridden by single-value equality filters.
func (s *Set[T]) Add() *T {
	return typedObject[T](s.objectSet().add())
}

// Delete removes the objects selected by the current query.
func (s *Set[T]) Delete() {
	s.objectSet().Delete()
}

func (s *Set[T]) IDs() []int64 {
	return s.objectSet().IDs()
}

// All executes the query when iteration begins.
func (s *Set[T]) All() iter.Seq[*T] {
	return mapSeq(s.objectSet().all(), typedObject[T])
}

// AllFiltered iterates over the query results for which match returns true.
func (s *Set[T]) AllFiltered(match func(*T) bool) iter.Seq[*T] {
	return filterSeq(s.All(), match)
}

// Fetch calls fn for each object in the query and returns the set.
func (s *Set[T]) Fetch(fn func(*T)) *Set[T] {
	for obj := range s.All() {
		fn(obj)
	}
	return s
}

// Select prefetches attributes, including paths through single model references.
// For native SQL, list the columns following the ID in result order.
func (s *Set[T]) Select(names ...string) *Set[T] {
	s.objectSet().Select(names...)
	return s
}

// Query adds selected fields, conditions and ordering from an xquery expression.
// Nonzero limits and cursors replace the current values.
func (s *Set[T]) Query(expr string) *Set[T] {
	s.objectSet().Query(expr)
	return s
}

// Where adds a condition to the query. Multiple conditions are combined with AND.
func (s *Set[T]) Where(name, op string, values ...any) *Set[T] {
	s.objectSet().Where(name, op, values...)
	return s
}

// Filter adds an equality condition. Multiple values are alternatives.
func (s *Set[T]) Filter(name string, values ...any) *Set[T] {
	return s.Where(name, driver.OpEqual, values...)
}

// WhereContainsAll matches collections containing every supplied value.
func (s *Set[T]) WhereContainsAll(name string, values ...any) *Set[T] {
	return s.Where(name, OpContainsAll, values...)
}

// WhereContainsAny matches collections containing at least one supplied value.
func (s *Set[T]) WhereContainsAny(name string, values ...any) *Set[T] {
	return s.Where(name, OpContainsAny, values...)
}

// SetOrder sets the sort columns. A trailing "-" selects descending order.
// A trailing "+" or an unmarked column selects ascending order.
func (s *Set[T]) SetOrder(names ...string) *Set[T] {
	s.objectSet().SetOrder(names...)
	return s
}

// SetLimit sets the maximum number of results of a structured query. Zero removes the limit.
func (s *Set[T]) SetLimit(n int64) *Set[T] {
	s.objectSet().SetLimit(n)
	return s
}

// Limit returns the configured result limit. Zero means unlimited.
func (s *Set[T]) Limit() int64 {
	return s.objectSet().Limit()
}

// SetCursor resumes the query after id in query order. Zero starts at the beginning.
func (s *Set[T]) SetCursor(id int64) *Set[T] {
	s.objectSet().SetCursor(id)
	return s
}

// WhereSQL adds a driver-native WHERE predicate, combined with AND.
// Reference the primary table as j0 and bind values with ? placeholders.
func (s *Set[T]) WhereSQL(predicate string, args ...any) *Set[T] {
	s.objectSet().WhereSQL(predicate, args...)
	return s
}

// Count returns the number of objects in the current query.
func (s *Set[T]) Count() int64 {
	return s.objectSet().Count()
}

// Exists reports whether the current query contains at least one object.
func (s *Set[T]) Exists() bool {
	return s.objectSet().Exists()
}

func (s *Set[T]) First() *T {
	return typedObject[T](s.objectSet().first())
}

func (s *Set[T]) Last() *T {
	return typedObject[T](s.objectSet().last())
}

func (s *Set[T]) FindOrAdd() *T {
	return typedObject[T](s.objectSet().findOrAdd())
}

// FindOrAddBy finds the first match or creates an object using an additional equality filter.
// It leaves the set's query unchanged.
func (s *Set[T]) FindOrAddBy(name string, val any) *T {
	return typedObject[T](s.objectSet().findOrAddBy(name, val))
}

func (s *Set[T]) Find() *T {
	return s.First()
}

func (s *Set[T]) MustFind() *T {
	return typedObject[T](s.objectSet().mustFind())
}

func (s *Set[T]) FindBy(name string, value any) *T {
	return typedObject[T](s.objectSet().findBy(name, value))
}
