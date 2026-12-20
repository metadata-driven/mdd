// Package rename validates and resolves same-scope storage renames.
package rename

import (
	"fmt"
	"strings"

	"github.com/metadata-driven/mdd/driver"
)

type Plan struct {
	Tables  map[string]Pair   // by current table name
	Columns map[string][]Pair // by current table name
}

type Pair struct {
	From string
	To   string
}

// Build rejects rename declarations that would claim the same storage object.
// The key functions encode a driver's identifier equality. Nil means exact equality.
func Build(schema *driver.Database, tableKey, columnKey func(string) string) (Plan, error) {
	var plan Plan
	if schema == nil {
		return plan, nil
	}
	var tables []Pair
	plan.Tables = make(map[string]Pair)
	plan.Columns = make(map[string][]Pair)
	for _, table := range schema.Tables {
		if table == nil {
			return Plan{}, fmt.Errorf("invalid table")
		}
		tables = append(tables, Pair{From: table.PreviousName, To: table.Name})
		var columns []Pair
		for _, col := range table.Columns {
			if col == nil {
				return Plan{}, fmt.Errorf("table %q: invalid column", table.Name)
			}
			columns = append(columns, Pair{From: col.PreviousName, To: col.Name})
		}
		pairs, err := validate(columns, columnKey)
		if err != nil {
			return Plan{}, fmt.Errorf("table %q: %w", table.Name, err)
		}
		for _, pair := range pairs {
			if strings.EqualFold(pair.From, "id") || strings.EqualFold(pair.To, "id") {
				return Plan{}, fmt.Errorf("table %q: id is reserved for the primary key", table.Name)
			}
		}
		if len(pairs) > 0 {
			plan.Columns[table.Name] = pairs
		}
	}
	pairs, err := validate(tables, tableKey)
	if err != nil {
		return Plan{}, fmt.Errorf("tables: %w", err)
	}
	for _, pair := range pairs {
		plan.Tables[pair.To] = pair
	}
	return plan, nil
}

// Pending reports whether the old object can be moved without replacing an object.
func (p Pair) Pending(oldExists, newExists bool) (bool, error) {
	if oldExists && newExists {
		return false, fmt.Errorf("cannot rename %q to %q: both names exist", p.From, p.To)
	}
	return oldExists, nil
}

// Move changes the key of a map entry while preserving its value.
func Move[T any](values map[string]T, pair Pair) (bool, error) {
	value, oldExists := values[pair.From]
	_, newExists := values[pair.To]
	pending, err := pair.Pending(oldExists, newExists)
	if pending {
		values[pair.To] = value
		delete(values, pair.From)
	}
	return pending, err
}

func validate(pairs []Pair, key func(string) string) ([]Pair, error) {
	if key == nil {
		key = func(name string) string { return name }
	}
	current := make(map[string]int, len(pairs))
	for _, pair := range pairs {
		current[key(pair.To)]++
	}
	previous := make(map[string]bool)
	var result []Pair
	for _, pair := range pairs {
		if pair.From == "" || key(pair.From) == key(pair.To) {
			continue
		}
		if pair.To == "" || current[key(pair.To)] > 1 {
			return nil, fmt.Errorf("invalid rename destination %q", pair.To)
		}
		from := key(pair.From)
		if current[from] > 0 || previous[from] {
			return nil, fmt.Errorf("previous name %q is claimed by multiple objects", pair.From)
		}
		previous[from] = true
		result = append(result, pair)
	}
	return result, nil
}
