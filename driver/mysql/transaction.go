package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

type transaction struct {
	conn *Connection
	ctx  context.Context
	db   schemaSession
	dbTx *sql.Tx
}

var _ driver.SQLTransaction = (*transaction)(nil)

func (t *transaction) Commit() (err error) {
	return t.dbTx.Commit()
}

func (t *transaction) Rollback() {
	t.dbTx.Rollback()
}

func (t *transaction) Get(entity string, id uint64) (obj driver.DataObject, err error) {
	objects, err := t.MultiGet(entity, []uint64{id})
	if err != nil {
		return nil, err
	}
	if len(objects) > 0 {
		return objects[0], nil
	}
	return nil, driver.ErrNotFound
}

func (t *transaction) MultiGet(entity string, ids []uint64) (objs []driver.DataObject, err error) {
	if len(ids) == 0 {
		return []driver.DataObject{}, nil
	}
	table := t.conn.scheme.TableByName(entity)
	if table == nil {
		return nil, fmt.Errorf("mysql: unknown table %q", entity)
	}

	// "SELECT col,... FROM %s WHERE id IN(<id,...>)", escName(entity))
	// todo: cache q,cc by entity
	cc := table.Columns
	q := bytes.NewBufferString("SELECT id")
	values := make([]any, len(cc))
	var id uint64
	scanArgs := make([]any, 1+len(cc))
	scanArgs[0] = &id
	for i, col := range cc {
		q.WriteByte(',')
		column := escName(col.Name)
		if col.Type == driver.TypeFile {
			column = sqlquery.FileID("id", fileSize(column))
		}
		q.WriteString(column)
		scanArgs[i+1] = &values[i]
	}
	q.WriteString(" FROM ")
	q.WriteString(escName(entity))
	q.WriteString(" WHERE id IN(")
	for i, id := range ids {
		if id > driver.MaxID {
			return nil, driver.ErrIDOutOfRange
		}
		if i > 0 {
			q.WriteByte(',')
		}
		q.WriteString(strconv.FormatUint(id, 10))
	}
	q.WriteString(")")
	//
	rows, err := t.dbTx.QueryContext(t.ctx, t.traceSQL(q.String()))
	if err != nil {
		return
	}
	defer rows.Close()

	objs = make([]driver.DataObject, 0, len(ids))
	for rows.Next() {
		if err = rows.Scan(scanArgs...); err != nil {
			return
		}
		obj := make(driver.DataObject, len(cc))
		for i, col := range cc {
			value, err := t.readColumn(entity, col, values[i])
			if err != nil {
				return nil, err
			}
			obj[col.Name] = value
		}
		objs = append(objs, obj)
	}
	err = rows.Err()
	return
}

func (t *transaction) Set(entity string, id uint64, data driver.DataObject) (uint64, error) {
	if id > driver.MaxID {
		return 0, driver.ErrIDOutOfRange
	}
	tab := t.conn.scheme.TableByName(entity)
	if tab == nil {
		return 0, fmt.Errorf("mysql: unknown table %q", entity)
	}
	var columns, placeholders []string
	var args []any
	var updates []string
	var updateArgs []any
	if id != 0 {
		columns = append(columns, "id")
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	for name, value := range data {
		col := tab.ColumnByName(name)
		if col == nil || name == "id" {
			return 0, fmt.Errorf("mysql: unknown or reserved column %q", name)
		}
		var err error
		if col.Type == driver.TypeJSON {
			value, err = driver.JSONText(value)
		} else {
			value, err = driver.NormalizeColumnValue(col, value)
		}
		if err != nil {
			return 0, fmt.Errorf("mysql: %s.%s: %w", entity, name, err)
		}
		columns = append(columns, escName(name))
		placeholders = append(placeholders, "?")
		args = append(args, value)
		if id != 0 {
			updates = append(updates, escName(name)+"=?")
			updateArgs = append(updateArgs, value)
		}
	}
	if id != 0 {
		if len(updates) == 0 {
			updates = append(updates, "id=id")
		}
		updateArgs = append(updateArgs, id)
		result, err := t.dbTx.ExecContext(t.ctx, t.traceSQL("UPDATE "+escName(entity)+" SET "+strings.Join(updates, ",")+" WHERE id=?"), updateArgs...)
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
	query := "INSERT INTO " + escName(entity) + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	result, err := t.dbTx.ExecContext(t.ctx, t.traceSQL(query), args...)
	if err != nil {
		return 0, writeError(err)
	}
	if id == 0 {
		actual, err := result.LastInsertId()
		if err != nil {
			return 0, err
		}
		return uint64(actual), nil
	}
	return id, nil
}

func (t *transaction) Increment(entity string, id uint64, data driver.DataObject) (err error) {
	if id > driver.MaxID {
		return driver.ErrIDOutOfRange
	}
	// todo: prepare query; sort values for prepared-query
	tab := t.conn.scheme.TableByName(entity)
	if tab == nil {
		return fmt.Errorf("mysql: unknown table %q", entity)
	}
	if len(data) == 0 {
		return nil
	}

	expr := bytes.NewBuffer(nil)
	for name, v := range data {
		col := tab.ColumnByName(name)
		if col == nil || (col.Type != driver.TypeID && col.Type != driver.TypeInteger && col.Type != driver.TypeDecimal) {
			return fmt.Errorf("mysql: cannot increment column %q", name)
		}
		if expr.Len() > 0 {
			expr.WriteString(",")
		}
		name = escName(name)
		expr.WriteString(name)
		expr.WriteString("=")
		if col.Type == driver.TypeID {
			delta, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
			if err != nil {
				return fmt.Errorf("mysql: invalid ID increment for %s: %w", name, err)
			}
			// Unsigned addition rejects underflow. The signed column bounds the result.
			fmt.Fprintf(expr, "CAST(%s AS UNSIGNED)+%d", name, delta)
		} else {
			expr.WriteString(name)
			expr.WriteString("+")
			expr.WriteString(escVal(v))
		}
	}
	_, err = t.dbTx.ExecContext(t.ctx, t.traceSQL(fmt.Sprintf(
		"UPDATE %s SET %s WHERE id=%d",
		escName(entity),
		expr.String(),
		id,
	)))
	return
}

func (t *transaction) Delete(entity string, id uint64) (err error) {
	if id > driver.MaxID {
		return driver.ErrIDOutOfRange
	}
	if t.conn.scheme.TableByName(entity) == nil {
		return fmt.Errorf("mysql: unknown table %q", entity)
	}
	_, err = t.dbTx.ExecContext(t.ctx, t.traceSQL(fmt.Sprintf(
		"DELETE FROM %s WHERE id=%d",
		escName(entity),
		id,
	)))
	return
}

func newTransaction(c *Connection, ctx context.Context) (_ *transaction, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dbTx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	return &transaction{
		conn: c,
		ctx:  ctx,
		db:   c.db,
		dbTx: dbTx,
	}, nil
}

func (t *transaction) readColumn(table string, col *driver.Column, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch col.Type {
	case driver.TypeID, driver.TypeFile:
		var v sql.Null[uint64]
		if err := v.Scan(value); err != nil {
			return nil, err
		}
		if col.Type == driver.TypeFile {
			return t.getFile(table, v.V, col.Name), nil
		}
		return v.V, nil
	case driver.TypeBoolean:
		var v sql.NullBool
		err := v.Scan(value)
		return v.Bool, err
	case driver.TypeInteger:
		var v sql.NullInt64
		err := v.Scan(value)
		return v.Int64, err
	case driver.TypeDatetime:
		var v sql.NullTime
		err := v.Scan(value)
		return v.Time, err
	case driver.TypeBinary, driver.TypeJSON:
		data, ok := value.([]byte)
		if !ok {
			var v sql.Null[[]byte]
			if err := v.Scan(value); err != nil {
				return nil, err
			}
			data = v.V
		}
		if col.Type == driver.TypeJSON {
			decoded, err := decodeJSON(data)
			if err != nil {
				return nil, fmt.Errorf("mysql> invalid JSON in %s.%s: %w", table, col.Name, err)
			}
			return decoded, nil
		}
		if len(data) == 0 {
			return nil, nil
		}
		return data, nil
	default:
		var v sql.NullString
		err := v.Scan(value)
		return v.String, err
	}
}

func (t *transaction) getFile(table string, id uint64, field string) driver.File {
	return driver.NewFile(func() (io.ReadCloser, error) {
		return t.readFile(table, id, field)
	})
}

func (t *transaction) readFile(table string, id uint64, field string) (io.ReadCloser, error) {
	var data []byte
	var size sql.NullInt64
	column := escName(field)
	err := t.dbTx.QueryRowContext(t.ctx, t.traceSQL("SELECT "+column+",LENGTH("+column+") FROM "+escName(table)+" WHERE id=?"), id).Scan(&data, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || !size.Valid || size.Int64 == 0 {
		return nil, err
	}
	if data == nil {
		data = []byte{}
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func fileSize(column string) string {
	return "LENGTH(" + column + ")"
}

func decodeJSON(data []byte) (any, error) {
	if len(data) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("multiple JSON values")
		}
		return nil, err
	}
	return value, nil
}

func writeError(err error) error {
	const duplicateEntry = 1062
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == duplicateEntry {
		return fmt.Errorf("%w: %w", driver.ErrUniqueConflict, err)
	}
	return err
}
