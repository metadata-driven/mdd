package sqlite

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

// FetchSQL delivers rows from a native read query.
func (t *transaction) FetchSQL(statement string, args []any, fn func([]any) error) error {
	if strings.TrimSpace(statement) == "" || fn == nil {
		return errors.New("sqlite: SQL statement and callback are required")
	}
	rows, err := t.tx.QueryContext(t.ctx, statement, args...)
	if err != nil {
		return lockError(err)
	}
	return lockError(sqlquery.FetchRows(rows, readSQLValue, fn))
}

// ExecSQL executes a native statement in the current transaction.
func (t *transaction) ExecSQL(statement string, args []any, lastInsertID, affectedRows *int64) error {
	if strings.TrimSpace(statement) == "" {
		return errors.New("sqlite: SQL statement is required")
	}
	result, err := t.tx.ExecContext(t.ctx, statement, args...)
	if err != nil {
		return lockError(err)
	}
	return lockError(sqlquery.ReadExecResult(result, lastInsertID, affectedRows))
}

func readSQLValue(column *sql.ColumnType, value any) (any, error) {
	switch column.DatabaseTypeName() {
	case "BOOL", "BOOLEAN":
		if number, ok := value.(int64); ok {
			return number != 0, nil
		}
	}
	return value, nil
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
