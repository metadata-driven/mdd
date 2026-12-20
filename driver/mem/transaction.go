package mem

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/metadata-driven/mdd/driver"
)

type transaction struct {
	conn  *Connection
	ctx   context.Context
	state *Snapshot
	dirty bool
	done  bool
}

func (t *transaction) Commit() error {
	if t.done {
		return errors.New("mem: transaction is closed")
	}
	defer t.finish()
	if err := t.ctx.Err(); err != nil {
		return err
	}
	if t.dirty && t.conn.save != nil {
		if err := t.conn.save(copySnapshot(t.state)); err != nil {
			return err
		}
	}
	if t.dirty {
		t.conn.state = t.state
	}
	return nil
}

func (t *transaction) Rollback() {
	if !t.done {
		t.finish()
	}
}

func (t *transaction) Get(table string, id uint64) (driver.DataObject, error) {
	tab, rows, err := t.table(table, id)
	if err != nil {
		return nil, err
	}
	if row, ok := rows[id]; ok {
		result := copyObject(row)
		for _, col := range tab.Columns {
			value, err := readColumn(table, col, result[col.Name])
			if err != nil {
				return nil, err
			}
			result[col.Name] = value
		}
		return result, nil
	}
	return nil, driver.ErrNotFound
}

func (t *transaction) Set(table string, id uint64, values driver.DataObject) (uint64, error) {
	tab, rows, err := t.table(table, id)
	if err != nil {
		return 0, err
	}
	normalized := make(driver.DataObject, len(values))
	for name, value := range values {
		col := tab.ColumnByName(name)
		if name == "id" || col == nil {
			return 0, fmt.Errorf("mem: unknown or reserved column %q", name)
		}
		value, err = driver.NormalizeColumnValue(col, value)
		if err != nil {
			return 0, fmt.Errorf("mem: %s.%s: %w", table, name, err)
		}
		normalized[name] = value
	}
	if id == 0 {
		if t.state.Sequences[table] >= driver.MaxID {
			return 0, errors.New("mem: ID sequence exhausted")
		}
		id = t.state.Sequences[table] + 1
	}
	row, ok := rows[id]
	indexes := t.conn.unique[tab]
	var candidate driver.DataObject
	if !ok {
		candidate = driver.DataObject{}
		for _, col := range tab.Columns {
			candidate[col.Name] = driver.DefaultValue(col.Type)
		}
	} else if len(indexes) != 0 {
		candidate = copyObject(row)
	}
	if len(indexes) != 0 {
		maps.Copy(candidate, normalized)
		if err := checkUnique(table, indexes, rows, id, candidate); err != nil {
			return 0, err
		}
	}
	if !ok {
		row = candidate
		rows[id] = candidate
		if t.state.Sequences[table] < id {
			t.state.Sequences[table] = id
		}
		t.dirty = true
	}
	for name, value := range normalized {
		row[name] = clone(value)
	}
	if len(values) > 0 {
		t.dirty = true
	}
	return id, nil
}

func (t *transaction) Increment(table string, id uint64, values driver.DataObject) error {
	tab, rows, err := t.table(table, id)
	if err != nil {
		return err
	}
	row, ok := rows[id]
	if !ok {
		return nil
	}
	updates := driver.DataObject{}
	for name, delta := range values {
		col := tab.ColumnByName(name)
		if col == nil || (col.Type != driver.TypeInteger && col.Type != driver.TypeDecimal && col.Type != driver.TypeID) {
			return fmt.Errorf("mem: cannot increment column %q", name)
		}
		left, err := numeric(row[name])
		if err != nil {
			return err
		}
		right, err := numeric(delta)
		if err != nil {
			return err
		}
		left.Add(left, right)
		switch col.Type {
		case driver.TypeInteger:
			if !left.IsInt() || !left.Num().IsInt64() {
				return fmt.Errorf("mem: integer overflow for %q", name)
			}
			updates[name] = left.Num().Int64()
		case driver.TypeID:
			if !left.IsInt() || !left.Num().IsUint64() || left.Num().Uint64() > driver.MaxID {
				return fmt.Errorf("mem: ID overflow for %q", name)
			}
			updates[name] = left.Num().Uint64()
		case driver.TypeDecimal:
			updates[name] = left.FloatString(col.Scale)
		}
	}
	if indexes := t.conn.unique[tab]; len(indexes) != 0 {
		candidate := copyObject(row)
		maps.Copy(candidate, updates)
		if err := checkUnique(table, indexes, rows, id, candidate); err != nil {
			return err
		}
	}
	maps.Copy(row, updates)
	if len(updates) > 0 {
		t.dirty = true
	}
	return nil
}

func (t *transaction) Delete(table string, id uint64) error {
	_, rows, err := t.table(table, id)
	if err != nil {
		return err
	}
	if _, ok := rows[id]; ok {
		delete(rows, id)
		t.dirty = true
	}
	return nil
}

func (t *transaction) table(name string, id uint64) (*driver.Table, map[uint64]driver.DataObject, error) {
	if id > driver.MaxID {
		return nil, nil, driver.ErrIDOutOfRange
	}
	if err := t.check(); err != nil {
		return nil, nil, err
	}
	table := t.conn.schema.TableByName(name)
	if table == nil {
		return nil, nil, fmt.Errorf("mem: unknown table %q", name)
	}
	return table, t.state.Tables[name], nil
}

func readColumn(table string, col *driver.Column, value any) (any, error) {
	switch col.Type {
	case driver.TypeJSON:
		if text, ok := value.(string); ok && text == "" {
			return nil, nil
		}
	case driver.TypeBinary, driver.TypeFile:
		data, err := driver.FileBytes(value)
		if err != nil {
			return nil, fmt.Errorf("mem: %s.%s: %w", table, col.Name, err)
		}
		if len(data) == 0 {
			return nil, nil
		}
		if col.Type == driver.TypeFile {
			return driver.NewFile(data), nil
		}
		return data, nil
	default:
		if !canonicalValue(col.Type, value) {
			return driver.Cast(value, col.Type, false), nil
		}
	}
	return value, nil
}

func canonicalValue(typ driver.DataType, value any) bool {
	switch typ {
	case driver.TypeID:
		_, ok := value.(uint64)
		return ok
	case driver.TypeInteger:
		_, ok := value.(int64)
		return ok
	case driver.TypeBoolean:
		_, ok := value.(bool)
		return ok
	case driver.TypeDecimal, driver.TypeString:
		_, ok := value.(string)
		return ok
	case driver.TypeDatetime:
		v, ok := value.(time.Time)
		return ok && v.Location() == time.UTC
	default:
		return false
	}
}

func (t *transaction) check() error {
	if t.done {
		return errors.New("mem: transaction is closed")
	}
	return t.ctx.Err()
}

func (t *transaction) finish() { t.done = true; t.conn.gate <- struct{}{} }
