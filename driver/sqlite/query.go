package sqlite

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/query"
	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

func (t *transaction) Fetch(q *driver.Query, fn func(uint64, []any) error) error {
	if q == nil || fn == nil {
		return errors.New("sqlite: query and callback are required")
	}
	if q.Extra != nil {
		return errors.New("sqlite: extended queries are not supported")
	}
	plan, err := query.Resolve(t.c.schema, q)
	if err != nil {
		return fmt.Errorf("sqlite: %w", err)
	}
	idx := plan.Index
	from := sqlquery.From(plan, quote)
	idField := driver.QueryField{Column: "id"}
	idColumn, _ := plan.Column(idField)
	idSQL := sqlquery.Column(idColumn, quote)
	var where []string
	var args []any
	for _, f := range q.Filters {
		col, e := plan.Column(f.QueryField)
		if e != nil {
			return fmt.Errorf("sqlite: %w", e)
		}
		if f.Op == driver.OpContainsAll || f.Op == driver.OpContainsAny {
			if col.Type != driver.TypeJSON {
				return fmt.Errorf("sqlite: %s requires a JSON collection", f.Op)
			}
			if len(f.Values) == 0 {
				return fmt.Errorf("sqlite: operator %s requires at least one value", f.Op)
			}
			candidates, err := json.Marshal(f.Values)
			if err != nil {
				return fmt.Errorf("sqlite: invalid JSON candidates: %w", err)
			}
			match := "mdd_json_contains_all"
			if f.Op == driver.OpContainsAny {
				match = "mdd_json_contains_any"
			}
			where = append(where, match+"("+sqlquery.Column(col, quote)+", ?) = 1")
			args = append(args, string(candidates))
			continue
		}
		if col.Type == driver.TypeJSON {
			return errors.New("sqlite: JSON filters are not supported")
		}
		op := f.Op
		if op == "" {
			op = driver.OpEqual
		}
		switch op {
		case driver.OpEqual, driver.OpNotEqual, driver.OpGT, driver.OpGTE, driver.OpLT, driver.OpLTE, driver.OpMatch:
		default:
			return fmt.Errorf("sqlite: invalid operator %q", op)
		}
		if len(f.Values) == 0 {
			if op == driver.OpEqual {
				where = append(where, "1=0")
				continue
			}
			if op == driver.OpNotEqual {
				continue
			}
			return errors.New("sqlite: filter requires a value")
		}
		if len(f.Values) != 1 && op != driver.OpEqual && op != driver.OpNotEqual {
			return fmt.Errorf("sqlite: operator %q requires exactly one value", op)
		}
		var clauses []string
		for _, v := range f.Values {

			val, e := argument(v, col.Column)
			if e != nil {
				return e
			}
			if op == driver.OpMatch {
				clauses = append(clauses, "instr("+sqlquery.Column(col, quote)+",?)>0")
			} else {
				clauses = append(clauses, sqlquery.Column(col, quote)+op+"?")
			}
			args = append(args, val)
		}
		join := " OR "
		if op == driver.OpNotEqual {
			join = " AND "
		}
		where = append(where, "("+strings.Join(clauses, join)+")")
	}
	order := q.Order
	if len(order) == 0 && idx != nil {
		for _, name := range idx.Columns {
			order = append(order, driver.QueryOrder{QueryField: driver.QueryField{Column: name}})
		}
	}
	type sortKey struct {
		expr string
		desc bool
	}
	var keys []sortKey
	for _, item := range order {
		col, e := plan.Column(item.QueryField)
		if e != nil {
			return fmt.Errorf("sqlite: %w", e)
		}
		if col.Type == driver.TypeJSON {
			return errors.New("sqlite: cannot order JSON")
		}
		keys = append(keys, sortKey{sqlquery.Column(col, quote), item.Desc})
	}
	if len(order) == 0 || order[len(order)-1].QueryField != idField {
		desc := len(order) > 0 && order[len(order)-1].Desc
		keys = append(keys, sortKey{idSQL, desc})
	}
	where, args, err = sqlquery.AppendSQLFilters(where, args, q.SQLFilters)
	if err != nil {
		return fmt.Errorf("sqlite: %w", err)
	}
	if q.Cursor != 0 {
		var alternatives []string
		for i, key := range keys {
			var parts []string
			for j := range i {
				parts = append(parts, keys[j].expr+" IS (SELECT "+keys[j].expr+" FROM "+from+" WHERE "+idSQL+"=?)")
				args = append(args, q.Cursor)
			}
			op := ">"
			if key.desc {
				op = "<"
			}
			if key.expr == idSQL {
				parts = append(parts, key.expr+op+"?")
				args = append(args, q.Cursor)
				alternatives = append(alternatives, "("+strings.Join(parts, " AND ")+")")
				continue
			}
			cursor := "(SELECT " + key.expr + " FROM " + from + " WHERE " + idSQL + "=?)"
			nullCondition := key.expr + " IS NOT NULL AND " + cursor + " IS NULL"
			if key.desc {
				nullCondition = key.expr + " IS NULL AND " + cursor + " IS NOT NULL"
			}
			parts = append(parts, "("+key.expr+op+cursor+" OR ("+nullCondition+"))")
			args = append(args, q.Cursor, q.Cursor)
			alternatives = append(alternatives, "("+strings.Join(parts, " AND ")+")")
		}
		where = append(where, "("+strings.Join(alternatives, " OR ")+")")
	}
	selectColumns := append([]string{idSQL}, sqlquery.SelectFields(plan, quote, fileSize)...)
	statement := "SELECT " + strings.Join(selectColumns, ",") + " FROM " + from
	if len(where) > 0 {
		statement += " WHERE " + strings.Join(where, " AND ")
	}
	statement += " ORDER BY "
	orderSQL := make([]string, len(keys))
	for i, key := range keys {
		orderSQL[i] = key.expr
		if key.desc {
			orderSQL[i] += " DESC"
		}
	}
	statement += strings.Join(orderSQL, ",")
	if q.Limit > 0 {
		statement += " LIMIT ?"
		args = append(args, q.Limit)
	}
	rows, err := t.tx.QueryContext(t.ctx, statement, args...)
	if err != nil {
		return lockError(err)
	}
	result, err := sqlquery.ReadRows(rows, plan)
	if err != nil {
		return lockError(err)
	}
	return result.Deliver(t.readColumn, fn)
}
