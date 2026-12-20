package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
	sqlite "modernc.org/sqlite"
	sqliteLib "modernc.org/sqlite/lib"
)

type transaction struct {
	c   *Connection
	tx  *sql.Tx
	ctx context.Context
}

var _ driver.SQLTransaction = (*transaction)(nil)

func (t *transaction) Commit() error { return lockError(t.tx.Commit()) }
func (t *transaction) Rollback()     { _ = t.tx.Rollback() }

func (t *transaction) Get(table string, id uint64) (driver.DataObject, error) {
	tab, err := t.table(table, id)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(tab.Columns))
	for _, c := range tab.Columns {
		column := quote(c.Name)
		if c.Type == driver.TypeFile {
			column = sqlquery.FileID("id", fileSize(column))
		}
		names = append(names, column)
	}
	if len(names) == 0 {
		names = append(names, "id")
	}
	vals := make([]any, len(names))
	dest := make([]any, len(names))
	for i := range vals {
		dest[i] = &vals[i]
	}
	err = t.tx.QueryRowContext(t.ctx, "SELECT "+strings.Join(names, ",")+" FROM "+quote(table)+" WHERE id=?", id).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, driver.ErrNotFound
	}
	if err != nil {
		return nil, lockError(err)
	}
	out := driver.DataObject{}
	for i, c := range tab.Columns {
		v, err := t.readColumn(table, c, vals[i])
		if err != nil {
			return nil, err
		}
		out[c.Name] = v
	}
	return out, nil
}

func (t *transaction) Set(table string, id uint64, data driver.DataObject) (uint64, error) {
	tab, err := t.table(table, id)
	if err != nil {
		return 0, err
	}
	var columns, placeholders, updates []string
	var args, updateArgs []any
	if id != 0 {
		columns = append(columns, "id")
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	for _, name := range sortedKeys(data) {
		col := tab.ColumnByName(name)
		if col == nil || name == "id" {
			return 0, fmt.Errorf("sqlite: unknown or reserved column %q", name)
		}
		value, e := argument(data[name], col)
		if e != nil {
			return 0, e
		}
		columns = append(columns, quote(name))
		placeholders = append(placeholders, "?")
		args = append(args, value)
		updates = append(updates, quote(name)+"=?")
		updateArgs = append(updateArgs, value)
	}
	if id != 0 {
		if len(updates) == 0 {
			updates = append(updates, "id=id")
		}
		updateArgs = append(updateArgs, id)
		result, err := t.tx.ExecContext(t.ctx, "UPDATE "+quote(table)+" SET "+strings.Join(updates, ",")+" WHERE id=?", updateArgs...)
		if err != nil {
			return 0, writeError(err)
		}
		matched, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if matched != 0 {
			return id, nil
		}
	}
	query := "INSERT INTO " + quote(table)
	if len(columns) == 0 {
		query += " DEFAULT VALUES"
	} else {
		query += " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	}
	result, err := t.tx.ExecContext(t.ctx, query, args...)
	if err != nil {
		return 0, writeError(err)
	}
	if id == 0 {
		generated, err := result.LastInsertId()
		if err != nil {
			return 0, err
		}
		return uint64(generated), nil
	}
	return id, nil
}

func (t *transaction) Increment(table string, id uint64, data driver.DataObject) error {
	tab, err := t.table(table, id)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var set []string
	var args []any
	for _, name := range sortedKeys(data) {
		col := tab.ColumnByName(name)
		if col == nil || (col.Type != driver.TypeDecimal && col.Type != driver.TypeInteger && col.Type != driver.TypeID) {
			return fmt.Errorf("sqlite: cannot increment %q", name)
		}
		q := quote(name)
		if col.Type == driver.TypeDecimal {
			n, e := decimalArgument(data[name])
			if e != nil {
				return e
			}
			set = append(set, q+"=round(("+q+"+?)*1e14)/1e14")
			args = append(args, n)
		} else {
			set = append(set, q+"="+q+"+?")
			args = append(args, data[name])
		}
	}
	args = append(args, id)
	_, err = t.tx.ExecContext(t.ctx, "UPDATE "+quote(table)+" SET "+strings.Join(set, ",")+" WHERE id=?", args...)
	return lockError(err)
}

func (t *transaction) Delete(table string, id uint64) error {
	if _, err := t.table(table, id); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, "DELETE FROM "+quote(table)+" WHERE id=?", id)
	return lockError(err)
}

func (t *transaction) table(name string, id uint64) (*driver.Table, error) {
	if id > driver.MaxID {
		return nil, driver.ErrIDOutOfRange
	}
	tab := t.c.schema.TableByName(name)
	if tab == nil {
		return nil, fmt.Errorf("sqlite: unknown table %q", name)
	}
	return tab, nil
}

func (t *transaction) readColumn(table string, col *driver.Column, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch col.Type {
	case driver.TypeFile:
		id := uint64(value.(int64))
		return driver.NewFile(func() (io.ReadCloser, error) {
			return t.readFile(table, id, col.Name)
		}), nil
	case driver.TypeBinary:
		data, ok := value.([]byte)
		if !ok {
			return nil, fmt.Errorf("sqlite: invalid binary value in %s.%s: %T", table, col.Name, value)
		}
		if len(data) == 0 {
			return nil, nil
		}
	case driver.TypeID:
		return driver.NormalizeValue(driver.TypeID, value)
	case driver.TypeBoolean:
		return value.(int64) != 0, nil
	case driver.TypeDecimal:
		number, ok := value.(float64)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, fmt.Errorf("sqlite: invalid real value in %s.%s: %v", table, col.Name, value)
		}
		return strconv.FormatFloat(number, 'f', col.Scale, 64), nil
	case driver.TypeJSON:
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("sqlite: invalid text value in %s.%s: %T", table, col.Name, value)
		}
		return decodeJSON(text)
	case driver.TypeDatetime:
		return driver.Cast(value, driver.TypeDatetime, false), nil
	}
	return value, nil
}

func argument(v any, col *driver.Column) (any, error) {
	if col.Type == driver.TypeJSON {
		return driver.JSONText(v)
	}
	v, err := driver.NormalizeColumnValue(col, v)
	if err != nil {
		return nil, err
	}
	switch col.Type {
	case driver.TypeDecimal:
		return decimalArgument(v)
	case driver.TypeDatetime:
		if value, ok := v.(time.Time); ok {
			return value.Format("2006-01-02 15:04:05.000000"), nil
		}
	}
	return v, nil
}

func decimalArgument(v any) (float64, error) {
	n, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("sqlite: invalid decimal %v", v)
	}
	return n, nil
}

func (t *transaction) readFile(table string, id uint64, field string) (io.ReadCloser, error) {
	var data []byte
	var size sql.NullInt64
	column := quote(field)
	err := t.tx.QueryRowContext(t.ctx, "SELECT "+column+","+fileSize(column)+" FROM "+quote(table)+" WHERE id=?", id).Scan(&data, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, lockError(err)
	}
	if !size.Valid || size.Int64 == 0 {
		return nil, nil
	}
	if data == nil {
		data = []byte{}
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func fileSize(column string) string {
	return "LENGTH(CAST(" + column + " AS BLOB))"
}

func writeError(err error) error {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case sqliteLib.SQLITE_CONSTRAINT_UNIQUE, sqliteLib.SQLITE_CONSTRAINT_PRIMARYKEY, sqliteLib.SQLITE_CONSTRAINT_ROWID:
			return fmt.Errorf("%w: %w", driver.ErrUniqueConflict, err)
		}
	}
	return lockError(err)
}

func sortedKeys(data driver.DataObject) []string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
