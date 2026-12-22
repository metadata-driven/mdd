package postgres

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

func (t *transaction) FetchSQL(statement string, args []any, fn func([]any) error) error {
	if strings.TrimSpace(statement) == "" || fn == nil {
		return errors.New("postgres: SQL statement and callback are required")
	}
	var values params
	statement, err := values.bind(statement, args)
	if err != nil {
		return err
	}
	rows, err := t.dbTx.QueryContext(t.ctx, traceSQL(statement), values...)
	if err != nil {
		return dbError(err)
	}
	return dbError(sqlquery.FetchRows(rows, readSQLValue, fn))
}

func (t *transaction) ExecSQL(statement string, args []any, lastInsertID, affectedRows *int64) error {
	statement = strings.TrimSpace(statement)
	if statement == "" {
		return errors.New("postgres: SQL statement is required")
	}
	var values params
	statement, err := values.bind(statement, args)
	if err != nil {
		return err
	}
	if lastInsertID == nil {
		result, err := t.dbTx.ExecContext(t.ctx, traceSQL(statement), values...)
		if err != nil {
			return dbError(err)
		}
		return sqlquery.ReadExecResult(result, nil, affectedRows)
	}

	// PostgreSQL reports generated keys through RETURNING, including when
	// multiple rows were inserted in one statement.
	statement, err = returningID(statement)
	if err != nil {
		return err
	}
	rows, err := t.dbTx.QueryContext(t.ctx, traceSQL(statement), values...)
	if err != nil {
		return dbError(err)
	}
	defer rows.Close()
	var id, count int64
	for rows.Next() {
		if err := rows.Scan(&id); err != nil {
			return err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return dbError(err)
	}
	*lastInsertID = id
	if affectedRows != nil {
		*affectedRows = count
	}
	return nil
}

// Ignore RETURNING inside common table expressions. Insert the clause before
// a trailing semicolon, even when comments follow the statement.
func returningID(statement string) (string, error) {
	depth, end := 0, len(statement)
	returning := false
	for pos, token := range sqlTokens(statement) {
		if end != len(statement) {
			return "", errors.New("postgres: requesting an ID requires a single SQL statement")
		}
		switch token {
		case "(":
			depth++
		case ")":
			depth--
		case ";":
			end = pos
		default:
			if depth == 0 && strings.EqualFold(token, "returning") {
				returning = true
			}
		}
	}
	if returning {
		return statement, nil
	}
	return statement[:end] + "\nRETURNING id", nil
}

func readSQLValue(col *sql.ColumnType, value any) (any, error) {
	// pgx returns JSON, JSONB and XML as bytes. Only BYTEA is binary in the MDD SQL API.
	if data, ok := value.([]byte); ok && col.DatabaseTypeName() != "BYTEA" {
		return string(data), nil
	}
	return value, nil
}
