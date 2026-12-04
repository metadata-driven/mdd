// Package sqlquery renders driver query plans and reads SQL query results.
package sqlquery

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/query"
)

// Column qualifies a column with its generated source alias.
func Column(c query.Column, quote func(string) string) string {
	return sourceAlias(c.Source, quote) + "." + quote(c.Name)
}

func sourceAlias(source int, quote func(string) string) string {
	return quote("j" + strconv.Itoa(source))
}

// From builds the FROM clause and all left joins with generated aliases.
// SQL filters use j0 as the stable alias for the primary table.
func From(p *query.Plan, quote func(string) string) string {
	var sql strings.Builder
	sql.WriteString(quote(p.Sources[0].Table.Name) + " AS " + sourceAlias(0, quote))
	for i, source := range p.Sources[1:] {
		alias := sourceAlias(i+1, quote)
		parent := sourceAlias(source.Parent, quote)
		sql.WriteString(" LEFT JOIN " + quote(source.Table.Name) + " AS " + alias)
		sql.WriteString(" ON " + parent + "." + quote(source.Key) + "=" + alias + "." + quote("id"))
	}
	return sql.String()
}

// FileID selects the record ID for a non-empty file to support lazy reads.
func FileID(id, size string) string {
	return "CASE WHEN " + size + " > 0 THEN " + id + " END"
}

// SelectFields renders the selected columns in query order.
func SelectFields(p *query.Plan, quote, fileSize func(string) string) []string {
	columns := make([]string, len(p.Fields))
	for i, field := range p.Fields {
		expr := Column(field, quote)
		if field.Type == driver.TypeFile {
			expr = FileID(sourceAlias(field.Source, quote)+"."+quote("id"), fileSize(expr))
		}
		columns[i] = expr
	}
	return columns
}

// Result holds query rows with the underlying SQL rows closed.
type Result struct {
	plan *query.Plan
	ids  []uint64
	raw  [][]any
}

// ReadRows buffers the selected values so callbacks can use the transaction.
func ReadRows(rows *sql.Rows, p *query.Plan) (*Result, error) {
	defer rows.Close()
	result := &Result{plan: p}
	width := len(p.Fields)
	var id uint64
	values := make([]any, width)
	dest := make([]any, 1+width)
	dest[0] = &id
	for i := range values {
		dest[i+1] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if id == 0 {
			return nil, errors.New("SQL query returned a zero ID")
		}
		result.ids = append(result.ids, id)
		if width != 0 {
			result.raw = append(result.raw, slices.Clone(values))
		}
	}
	return result, rows.Err()
}

// Deliver decodes columns and returns the offset of the last delivered row.
func (r *Result) Deliver(offset uint64, decode func(string, *driver.Column, any) (any, error), fn func(uint64, []any) error) (string, error) {
	last := offset
	fields := r.plan.Fields
	for i, id := range r.ids {
		var data []any
		if len(fields) > 0 {
			data = r.raw[i]
			for j, field := range fields {
				value, err := decode(r.plan.Sources[field.Source].Table.Name, field.Column, data[j])
				if err != nil {
					return "", err
				}
				data[j] = value
			}
		}
		last = id
		if err := fn(id, data); err != nil {
			if driver.IsBreak(err) {
				break
			}
			return "", err
		}
	}
	return strconv.FormatUint(last, 10), nil
}

// AppendSQLFilters adds parenthesized predicates in SQL binding order.
func AppendSQLFilters(where []string, args []any, filters []driver.SQLExpression) ([]string, []any, error) {
	for _, filter := range filters {
		if strings.TrimSpace(filter.Text) == "" {
			return nil, nil, errors.New("empty SQL predicate")
		}
		where = append(where, "("+filter.Text+"\n)")
		args = append(args, filter.Args...)
	}
	return where, args, nil
}

// FetchRows buffers SQL rows and closes them before calling fn.
func FetchRows(rows *sql.Rows, decode func(*sql.ColumnType, any) (any, error), fn func([]any) error) error {
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	var result [][]any
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		result = append(result, slices.Clone(values))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range result {
		for i, value := range row {
			if value == nil {
				continue
			}
			decoded, err := decode(columns[i], value)
			if err != nil {
				return fmt.Errorf("SQL column %q: %w", columns[i].Name(), err)
			}
			row[i] = decoded
		}
		if err := fn(row); err != nil {
			if driver.IsBreak(err) {
				return nil
			}
			return err
		}
	}
	return nil
}

// ReadExecResult copies the requested result values after the reads succeed.
func ReadExecResult(result sql.Result, lastInsertID, affectedRows *int64) error {
	var id, count int64
	var err error
	if lastInsertID != nil {
		id, err = result.LastInsertId()
		if err != nil {
			return err
		}
	}
	if affectedRows != nil {
		count, err = result.RowsAffected()
		if err != nil {
			return err
		}
	}
	if lastInsertID != nil {
		*lastInsertID = id
	}
	if affectedRows != nil {
		*affectedRows = count
	}
	return nil
}
