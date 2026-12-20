package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/metadata-driven/mdd/driver"
)

type transaction struct {
	conn *Connection
	dbTx *sql.Tx
	ctx  context.Context
}

var _ driver.SQLTransaction = (*transaction)(nil)

func (t *transaction) Commit() error { return dbError(t.dbTx.Commit()) }
func (t *transaction) Rollback()     { _ = t.dbTx.Rollback() }

func (t *transaction) Get(table string, id uint64) (driver.DataObject, error) {
	tab, err := t.table(table, id)
	if err != nil {
		return nil, err
	}
	q := &driver.Query{
		Table:   table,
		Fields:  make([]driver.QueryField, len(tab.Columns)),
		Filters: []driver.QueryFilter{{QueryField: driver.QueryField{Column: "id"}, Values: []any{id}}},
	}
	for i, col := range tab.Columns {
		q.Fields[i].Column = col.Name
	}
	var row driver.DataObject
	err = t.Fetch(q, func(_ uint64, values []any) error {
		row = make(driver.DataObject, len(values))
		for i, value := range values {
			row[tab.Columns[i].Name] = value
		}
		return nil
	})
	if err == nil && row == nil {
		return nil, driver.ErrNotFound
	}
	return row, err
}

func (t *transaction) Set(table string, id uint64, data driver.DataObject) (uint64, error) {
	tab, err := t.table(table, id)
	if err != nil {
		return 0, err
	}
	var args params
	var columns, values, updates []string
	if id != 0 {
		columns = append(columns, "id")
		values = append(values, args.add(id))
	}
	for _, name := range slices.Sorted(maps.Keys(data)) {
		col := tab.ColumnByName(name)
		if col == nil {
			return 0, fmt.Errorf("postgres: unknown or reserved column %q", name)
		}
		value, err := encode(col, data[name])
		if err != nil {
			return 0, fmt.Errorf("postgres: %s.%s: %w", table, name, err)
		}
		column := quote(name)
		columns = append(columns, column)
		values = append(values, args.add(value))
		if id != 0 {
			updates = append(updates, column+"=EXCLUDED."+column)
		}
	}
	// An alias keeps EXCLUDED unambiguous even for a table named "excluded".
	statement := "INSERT INTO " + quote(table) + " AS target"
	if len(columns) == 0 {
		statement += " DEFAULT VALUES"
	} else {
		statement += " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(values, ",") + ")"
	}
	statement += " ON CONFLICT (id) "
	if len(updates) > 0 {
		statement += "DO UPDATE SET " + strings.Join(updates, ",")
	} else {
		statement += "DO NOTHING"
	}
	if id != 0 {
		_, err := t.dbTx.ExecContext(t.ctx, traceSQL(statement), args...)
		if err != nil {
			return 0, dbError(err)
		}
		return id, nil
	}
	// Explicit IDs can occupy sequence values. Skip only primary key conflicts,
	// leaving all other unique violations visible to the caller.
	statement += " RETURNING id"
	for {
		var generated uint64
		err := t.dbTx.QueryRowContext(t.ctx, traceSQL(statement), args...).Scan(&generated)
		if !errors.Is(err, sql.ErrNoRows) {
			return generated, dbError(err)
		}
	}
}

func (t *transaction) Increment(table string, id uint64, data driver.DataObject) error {
	tab, err := t.table(table, id)
	if err != nil || len(data) == 0 {
		return err
	}
	var args params
	var updates []string
	for _, name := range slices.Sorted(maps.Keys(data)) {
		col := tab.ColumnByName(name)
		if col == nil || (col.Type != driver.TypeID && col.Type != driver.TypeInteger && col.Type != driver.TypeDecimal) {
			return fmt.Errorf("postgres: cannot increment column %q", name)
		}
		column := quote(name)
		updates = append(updates, column+"="+column+"+"+args.add(data[name]))
	}
	statement := "UPDATE " + quote(table) + " SET " + strings.Join(updates, ",") + " WHERE id=" + args.add(id)
	_, err = t.dbTx.ExecContext(t.ctx, traceSQL(statement), args...)
	return dbError(err)
}

func (t *transaction) Delete(table string, id uint64) error {
	if _, err := t.table(table, id); err != nil {
		return err
	}
	statement := "DELETE FROM " + quote(table) + " WHERE id=$1"
	_, err := t.dbTx.ExecContext(t.ctx, traceSQL(statement), id)
	return dbError(err)
}

func (t *transaction) table(name string, id uint64) (*driver.Table, error) {
	if id > driver.MaxID {
		return nil, driver.ErrIDOutOfRange
	}
	table := t.conn.scheme.TableByName(name)
	if table == nil {
		return nil, fmt.Errorf("postgres: unknown table %q", name)
	}
	return table, nil
}

func (t *transaction) readColumn(table string, col *driver.Column, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch col.Type {
	case driver.TypeID, driver.TypeFile:
		var id sql.Null[uint64]
		if err := id.Scan(value); err != nil {
			return nil, err
		}
		if col.Type == driver.TypeID {
			return id.V, nil
		}
		return driver.NewFile(func() (io.ReadCloser, error) {
			return t.readFile(table, col.Name, id.V)
		}), nil
	case driver.TypeDecimal:
		var decimal sql.NullString
		err := decimal.Scan(value)
		return decimal.String, err
	case driver.TypeDatetime:
		var date sql.NullTime
		err := date.Scan(value)
		return date.Time.UTC(), err
	case driver.TypeBinary, driver.TypeJSON:
		data, ok := value.([]byte)
		if !ok {
			return nil, fmt.Errorf("postgres: unexpected value of type %T for %s.%s", value, table, col.Name)
		}
		if col.Type == driver.TypeJSON {
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.UseNumber()
			var decoded any
			err := decoder.Decode(&decoded)
			return decoded, err
		}
		if len(data) == 0 {
			return nil, nil
		}
	}
	return value, nil
}

func encode(col *driver.Column, value any) (any, error) {
	if col.Type == driver.TypeJSON {
		text, err := driver.JSONText(value)
		if text == "" {
			text = "null"
		}
		return text, err
	}
	value, err := driver.NormalizeColumnValue(col, value)
	if err != nil {
		return nil, err
	}
	if date, ok := value.(time.Time); ok && col.Type == driver.TypeDatetime {
		return date.UTC().Truncate(time.Microsecond), nil
	}
	return value, nil
}

func (t *transaction) readFile(table, field string, id uint64) (io.ReadCloser, error) {
	statement := "SELECT " + quote(field) + " FROM " + quote(table) + " WHERE id=$1"
	var data []byte
	err := t.dbTx.QueryRowContext(t.ctx, traceSQL(statement), id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || len(data) == 0 {
		return nil, dbError(err)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func fileSize(column string) string { return "octet_length(" + column + ")" }
