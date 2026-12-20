package mem

import (
	"fmt"
	"reflect"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/rename"
)

// Snapshot is the persisted state used by storage adapters built on mem.
// Row IDs are keys and are not included in the row values.
type Snapshot struct {
	Tables    map[string]map[uint64]driver.DataObject `json:"tables" yaml:"tables"`
	Sequences map[string]uint64                       `json:"sequences" yaml:"sequences"`
}

// SaveFunc persists a complete snapshot before a transaction becomes visible.
// It must not open a transaction on the same connection.
type SaveFunc func(*Snapshot) error

func renameSnapshot(schema *driver.Database, snapshot *Snapshot) (bool, error) {
	plan, err := rename.Build(schema, nil, nil)
	if err != nil {
		return false, err
	}
	changed := false
	for _, table := range schema.Tables {
		if pair, ok := plan.Tables[table.Name]; ok {
			_, oldTable := snapshot.Tables[pair.From]
			_, newTable := snapshot.Tables[pair.To]
			_, oldSequence := snapshot.Sequences[pair.From]
			_, newSequence := snapshot.Sequences[pair.To]
			pending, err := pair.Pending(oldTable || oldSequence, newTable || newSequence)
			if err != nil {
				return false, err
			}
			if pending {
				if oldTable {
					snapshot.Tables[pair.To] = snapshot.Tables[pair.From]
					delete(snapshot.Tables, pair.From)
				}
				if oldSequence {
					snapshot.Sequences[pair.To] = snapshot.Sequences[pair.From]
					delete(snapshot.Sequences, pair.From)
				}
				changed = true
			}
		}
		pairs := plan.Columns[table.Name]
		if len(pairs) == 0 {
			continue
		}
		for id, row := range snapshot.Tables[table.Name] {
			for _, pair := range pairs {
				moved, err := rename.Move(row, pair)
				if err != nil {
					return false, fmt.Errorf("table %q, record %d: %w", table.Name, id, err)
				}
				changed = changed || moved
			}
		}
	}
	return changed, nil
}

func copySnapshot(src *Snapshot) *Snapshot {
	dst := &Snapshot{Tables: map[string]map[uint64]driver.DataObject{}, Sequences: map[string]uint64{}}
	if src == nil {
		return dst
	}
	for name, seq := range src.Sequences {
		dst.Sequences[name] = seq
	}
	for name, rows := range src.Tables {
		dst.Tables[name] = map[uint64]driver.DataObject{}
		for id, row := range rows {
			dst.Tables[name][id] = copyObject(row)
		}
	}
	return dst
}

func copyObject(obj driver.DataObject) driver.DataObject {
	if obj == nil {
		return nil
	}
	out := make(driver.DataObject, len(obj))
	for k, v := range obj {
		out[k] = clone(v)
	}
	return out
}

func clone(v any) any {
	if v == nil {
		return nil
	}
	return cloneValue(reflect.ValueOf(v)).Interface()
}

func cloneValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		x := reflect.New(v.Type()).Elem()
		x.Set(cloneValue(v.Elem()))
		return x
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		x := reflect.MakeMapWithSize(v.Type(), v.Len())
		it := v.MapRange()
		for it.Next() {
			x.SetMapIndex(it.Key(), cloneValue(it.Value()))
		}
		return x
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		x := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			x.Index(i).Set(cloneValue(v.Index(i)))
		}
		return x
	case reflect.Array:
		x := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			x.Index(i).Set(cloneValue(v.Index(i)))
		}
		return x
	default:
		return v
	}
}
