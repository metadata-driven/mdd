package mysql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	queryplan "github.com/metadata-driven/mdd/driver/internal/query"
	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

func (t *transaction) Fetch(query *driver.Query, fn func(id uint64, data []any) error) error {
	if query == nil || fn == nil {
		return fmt.Errorf("mysql: query and callback are required")
	}
	if query.Extra != nil {
		return fmt.Errorf("mysql: extended queries are not supported")
	}
	plan, err := queryplan.Resolve(t.conn.scheme, query)
	if err != nil {
		return fmt.Errorf("mysql: %w", err)
	}
	idx := plan.Index
	from := sqlquery.From(plan, escName)
	idField := driver.QueryField{Column: "id"}
	idColumn, _ := plan.Column(idField)
	idSQL := sqlquery.Column(idColumn, escName)
	var where []string
	var args []any
	for _, f := range query.Filters {
		col, err := plan.Column(f.QueryField)
		if err != nil {
			return fmt.Errorf("mysql: %w", err)
		}
		op := f.Op
		if op == "" {
			op = driver.OpEqual
		}
		if op == driver.OpContainsAll || op == driver.OpContainsAny {
			if col.Type != driver.TypeJSON {
				return fmt.Errorf("mysql: %s requires a JSON collection", op)
			}
			if len(f.Values) == 0 {
				return fmt.Errorf("mysql: operator %s requires at least one value", op)
			}
			groups := [][]any{f.Values}
			if op == driver.OpContainsAny {
				groups = make([][]any, 0, len(f.Values))
				for i := range f.Values {
					groups = append(groups, f.Values[i:i+1])
				}
			}
			check := "JSON_CONTAINS(COALESCE(NULLIF(" + sqlquery.Column(col, escName) + ", ''), '[]'), ?)"
			clauses := make([]string, 0, len(groups))
			for _, group := range groups {
				candidates, err := json.Marshal(group)
				if err != nil {
					return fmt.Errorf("mysql: invalid JSON candidates: %w", err)
				}
				clauses = append(clauses, check)
				args = append(args, string(candidates))
			}
			where = append(where, "("+strings.Join(clauses, " OR ")+")")
			continue
		}
		switch op {
		case driver.OpEqual, driver.OpNotEqual, driver.OpGT, driver.OpGTE, driver.OpLT, driver.OpLTE, driver.OpMatch:
		default:
			return fmt.Errorf("mysql: invalid operator %q", op)
		}
		if len(f.Values) == 0 {
			if op == driver.OpEqual {
				where = append(where, "1=0")
				continue
			}
			if op == driver.OpNotEqual {
				continue
			}
			return fmt.Errorf("mysql: filter requires a value")
		}
		if len(f.Values) != 1 && op != driver.OpEqual && op != driver.OpNotEqual {
			return fmt.Errorf("mysql: operator %q requires exactly one value", op)
		}
		var clauses []string
		for _, value := range f.Values {
			if col.Type == driver.TypeID || col.Type == driver.TypeFile {
				value, err = driver.NormalizeValue(col.Type, value)
				if err != nil {
					return err
				}
			}
			if value == nil {
				value = driver.DefaultValue(col.Type)
			}
			if op == driver.OpMatch {
				clauses = append(clauses, "LOCATE(?, "+sqlquery.Column(col, escName)+") > 0")
			} else {
				clauses = append(clauses, sqlquery.Column(col, escName)+op+"?")
			}
			args = append(args, value)
		}
		join := " OR "
		if op == driver.OpNotEqual {
			join = " AND "
		}
		where = append(where, "("+strings.Join(clauses, join)+")")
	}
	order := append([]driver.QueryOrder(nil), query.Order...)
	if len(order) == 0 && idx != nil {
		for _, name := range idx.Columns {
			order = append(order, driver.QueryOrder{QueryField: driver.QueryField{Column: name}})
		}
	}
	if len(order) == 0 || order[len(order)-1].QueryField != idField {
		desc := len(order) > 0 && order[len(order)-1].Desc
		order = append(order, driver.QueryOrder{QueryField: idField, Desc: desc})
	}
	orderSQL := make([]string, len(order))
	for i, item := range order {
		col, err := plan.Column(item.QueryField)
		if err != nil {
			return fmt.Errorf("mysql: %w", err)
		}
		orderSQL[i] = sqlquery.Column(col, escName)
	}
	where, args, err = sqlquery.AppendSQLFilters(where, args, query.SQLFilters)
	if err != nil {
		return fmt.Errorf("mysql: %w", err)
	}
	if query.Cursor != 0 {
		var alternatives []string
		for i, item := range order {
			var parts []string
			for j := range i {
				name := orderSQL[j]
				parts = append(parts, name+"<=>(SELECT "+name+" FROM "+from+" WHERE "+idSQL+"=?)")
				args = append(args, query.Cursor)
			}
			op := ">"
			if item.Desc {
				op = "<"
			}
			name := orderSQL[i]
			if name == idSQL {
				parts = append(parts, name+op+"?")
				args = append(args, query.Cursor)
				alternatives = append(alternatives, "("+strings.Join(parts, " AND ")+")")
				continue
			}
			cursor := "(SELECT " + name + " FROM " + from + " WHERE " + idSQL + "=?)"
			nullCondition := name + " IS NOT NULL AND " + cursor + " IS NULL"
			if item.Desc {
				nullCondition = name + " IS NULL AND " + cursor + " IS NOT NULL"
			}
			parts = append(parts, "("+name+op+cursor+" OR ("+nullCondition+"))")
			args = append(args, query.Cursor, query.Cursor)
			alternatives = append(alternatives, "("+strings.Join(parts, " AND ")+")")
		}
		where = append(where, "("+strings.Join(alternatives, " OR ")+")")
	}
	selectColumns := append([]string{idSQL}, sqlquery.SelectFields(plan, escName, fileSize)...)
	b := bytes.NewBufferString("SELECT " + strings.Join(selectColumns, ",") + " FROM ")
	b.WriteString(from)
	if len(where) != 0 {
		b.WriteString(" WHERE ")
		b.WriteString(strings.Join(where, " AND "))
	}
	b.WriteString(" ORDER BY ")
	for i, item := range order {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(orderSQL[i])
		if item.Desc {
			b.WriteString(" DESC")
		}
	}
	if query.Limit > 0 {
		b.WriteString(" LIMIT ?")
		args = append(args, query.Limit)
	}

	rows, err := t.dbTx.QueryContext(t.ctx, t.traceSQL(b.String()), args...)
	if err != nil {
		return err
	}
	result, err := sqlquery.ReadRows(rows, plan)
	if err != nil {
		return err
	}
	return result.Deliver(t.readColumn, fn)
}
