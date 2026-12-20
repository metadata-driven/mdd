package postgres

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/query"
	"github.com/metadata-driven/mdd/driver/internal/sqlquery"
)

func (t *transaction) Fetch(q *driver.Query, fn func(uint64, []any) error) error {
	if q == nil || fn == nil {
		return errors.New("postgres: query and callback are required")
	}
	if q.Extra != nil {
		return errors.New("postgres: extended queries are not supported")
	}
	plan, err := query.Resolve(t.conn.scheme, q)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	var args params
	var where []string
	for _, f := range q.Filters {
		col, err := plan.Column(f.QueryField)
		if err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		expr, err := filterSQL(col, f, &args)
		if err != nil {
			return fmt.Errorf("postgres: filter %q: %w", f.Column, err)
		}
		where = append(where, expr)
	}
	for _, f := range q.SQLFilters {
		if strings.TrimSpace(f.Text) == "" {
			return errors.New("postgres: empty SQL predicate")
		}
		expr, err := args.bind(f.Text, f.Args)
		if err != nil {
			return err
		}
		where = append(where, "("+expr+"\n)")
	}

	keys, err := sortKeys(plan, q.Order)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	from := sqlquery.From(plan, quote)
	if q.Cursor != 0 {
		cursor := args.add(q.Cursor)
		join, predicate := cursorSQL(keys, from, cursor)
		from += join
		where = append(where, predicate)
	}
	orderSQL := make([]string, len(keys))
	for i, key := range keys {
		orderSQL[i] = key.orderSQL()
	}
	idSQL := keys[len(keys)-1].expr
	fields := append([]string{idSQL}, sqlquery.SelectFields(plan, quote, fileSize)...)
	statement := "SELECT " + strings.Join(fields, ",") + " FROM " + from
	if len(where) != 0 {
		statement += " WHERE " + strings.Join(where, " AND ")
	}
	statement += " ORDER BY " + strings.Join(orderSQL, ",")
	if q.Limit > 0 {
		statement += " LIMIT " + args.add(q.Limit)
	}
	rows, err := t.dbTx.QueryContext(t.ctx, traceSQL(statement), args...)
	if err != nil {
		return dbError(err)
	}
	result, err := sqlquery.ReadRows(rows, plan)
	if err != nil {
		return dbError(err)
	}
	return result.Deliver(t.readColumn, fn)
}

func filterSQL(col query.Column, f driver.QueryFilter, args *params) (string, error) {
	name := sqlquery.Column(col, quote)
	op := f.Op
	switch op {
	case driver.OpContainsAll, driver.OpContainsAny:
		if col.Type != driver.TypeJSON || len(f.Values) == 0 {
			return "", fmt.Errorf("%s requires a JSON collection and at least one value", op)
		}
		for _, v := range f.Values {
			switch v.(type) {
			case nil, bool, string, json.Number, uint64, int64, int, float64:
			default:
				return "", fmt.Errorf("%s requires scalar candidates, got %T", op, v)
			}
		}
		candidates, err := json.Marshal(f.Values)
		if err != nil {
			return "", err
		}
		list := args.add(string(candidates)) + "::jsonb"
		if op == driver.OpContainsAll {
			return name + " @> " + list, nil
		}
		return "EXISTS (SELECT 1 FROM jsonb_array_elements(" + list + ") AS candidates(item) WHERE " +
			name + " @> jsonb_build_array(candidates.item))", nil
	case "", driver.OpEqual, driver.OpNotEqual:
		if op == "" {
			op = driver.OpEqual
		}
		if len(f.Values) == 0 {
			return strconv.FormatBool(op == driver.OpNotEqual), nil
		}
	case driver.OpGT, driver.OpGTE, driver.OpLT, driver.OpLTE, driver.OpMatch:
		if len(f.Values) != 1 {
			return "", fmt.Errorf("operator %q requires exactly one value", op)
		}
		if op == driver.OpMatch && col.Type != driver.TypeString {
			return "", errors.New("text match requires a string column")
		}
	default:
		return "", fmt.Errorf("invalid operator %q", op)
	}
	values := make([]string, len(f.Values))
	for i, value := range f.Values {
		v, err := encode(col.Column, value)
		if err != nil {
			return "", err
		}
		values[i] = args.add(v)
	}
	if op == driver.OpMatch {
		return "strpos(" + name + "," + values[0] + ") > 0", nil
	}
	if len(values) == 1 {
		return name + op + values[0], nil
	}
	if op == driver.OpNotEqual {
		name += " NOT"
	}
	return name + " IN (" + strings.Join(values, ",") + ")", nil
}

type sortKey struct {
	expr   string
	desc   bool
	joined bool
}

func sortKeys(plan *query.Plan, order []driver.QueryOrder) ([]sortKey, error) {
	if len(order) == 0 && plan.Index != nil {
		order = make([]driver.QueryOrder, len(plan.Index.Columns))
		for i, name := range plan.Index.Columns {
			order[i].Column = name
		}
	}
	keys := make([]sortKey, 0, len(order)+1)
	for _, item := range order {
		col, err := plan.Column(item.QueryField)
		if err != nil {
			return nil, err
		}
		keys = append(keys, sortKey{expr: sqlquery.Column(col, quote), desc: item.Desc, joined: col.Source != 0})
	}
	id, _ := plan.Column(driver.QueryField{Column: "id"})
	idSQL := sqlquery.Column(id, quote)
	if len(keys) == 0 || keys[len(keys)-1].expr != idSQL {
		desc := len(keys) > 0 && keys[len(keys)-1].desc
		keys = append(keys, sortKey{expr: idSQL, desc: desc})
	}
	return keys, nil
}

// Keep PostgreSQL's default index order for non-null columns in the main table.
func (key sortKey) orderSQL() string {
	switch {
	case key.joined && key.desc:
		return key.expr + " DESC NULLS LAST"
	case key.joined:
		return key.expr + " NULLS FIRST"
	case key.desc:
		return key.expr + " DESC"
	default:
		return key.expr
	}
}

// cursorSQL reads all cursor keys once, independently of the page filters.
// The final key is always the main ID and breaks ties in the preceding keys.
func cursorSQL(keys []sortKey, from, cursor string) (join, predicate string) {
	id := keys[len(keys)-1]
	predicate = id.expr + ">" + cursor
	if id.desc {
		predicate = id.expr + "<" + cursor
	}
	if len(keys) == 1 {
		return "", predicate
	}
	fields := make([]string, len(keys)-1)
	for i := len(fields) - 1; i >= 0; i-- {
		key := keys[i]
		alias := "k" + strconv.Itoa(i)
		fields[i] = key.expr + " AS " + alias
		left, right := key.expr, "mdd_cursor."+alias
		if key.desc {
			left, right = right, left
		}
		after := left + ">" + right
		equal := left + "=" + right
		if key.joined {
			// A missing joined field sorts first in ascending order.
			after += " OR (" + left + " IS NOT NULL AND " + right + " IS NULL)"
			equal = left + " IS NOT DISTINCT FROM " + right
		}
		predicate = "(" + after + " OR (" + equal + " AND " + predicate + "))"
	}
	join = " CROSS JOIN (SELECT " + strings.Join(fields, ",") + " FROM " + from + " WHERE " + id.expr + "=" + cursor + ") AS mdd_cursor"
	return join, predicate
}
