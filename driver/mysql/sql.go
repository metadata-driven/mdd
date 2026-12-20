package mysql

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

// FetchSQL delivers rows from a native read query.
func (t *transaction) FetchSQL(statement string, args []any, fn func([]any) error) error {
	if strings.TrimSpace(statement) == "" || fn == nil {
		return errors.New("mysql: SQL statement and callback are required")
	}
	rows, err := t.dbTx.QueryContext(t.ctx, t.traceSQL(statement), args...)
	if err != nil {
		return err
	}
	return sqlquery.FetchRows(rows, readSQLValue, fn)
}

// ExecSQL executes a native statement in the current transaction.
func (t *transaction) ExecSQL(statement string, args []any, lastInsertID, affectedRows *int64) error {
	if strings.TrimSpace(statement) == "" {
		return errors.New("mysql: SQL statement is required")
	}
	result, err := t.dbTx.ExecContext(t.ctx, t.traceSQL(statement), args...)
	if err != nil {
		return err
	}
	return sqlquery.ReadExecResult(result, lastInsertID, affectedRows)
}

func readSQLValue(column *sql.ColumnType, value any) (any, error) {
	typeName := column.DatabaseTypeName()
	if strings.HasPrefix(typeName, "UNSIGNED ") {
		var unsigned sql.Null[uint64]
		err := unsigned.Scan(value)
		return unsigned.V, err
	}
	if number, ok := value.(float32); ok {
		return float64(number), nil
	}
	if data, ok := value.([]byte); ok {
		switch typeName {
		case "CHAR", "VARCHAR", "TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT", "ENUM", "SET", "JSON", "DECIMAL", "TIME":
			return string(data), nil
		}
	}
	return value, nil
}

func (t *transaction) traceSQL(q string) string {
	if tracer := SQLTracer; tracer != nil {
		tracer.DebugContext(t.ctx, "mysql: SQL statement", "sql", q)
	}
	return q
}

var (
	replEscName = strings.NewReplacer(".", "__", "`", "-")
	replEscVal  = strings.NewReplacer("\\", "\\\\", "'", `\'`, "\\0", "\\\\0", "\n", "\\n", "\r", "\\r", `"`, `\"`, "\x1a", "\\Z")
)

func escName(s string) string {
	return "`" + replEscName.Replace(s) + "`"
}

func columnKey(name string) string { return strings.ToLower(replEscName.Replace(name)) }

func escVal(v any) string {
	switch v := v.(type) {
	case bool:
		if v {
			return "1"
		}
		return "0"
	case int, int32, int64, uint, uint32, uint64, float32, float64:
		return fmt.Sprint(v)
	case string:
		return "'" + replEscVal.Replace(v) + "'"
	case []byte:
		return "'" + replEscVal.Replace(string(v)) + "'"
	case time.Time:
		return "'" + v.Format("2006-01-02 15:04:05") + "'"
	}
	panic(fmt.Errorf("mysql> unknown value-type: %t", v))
}
