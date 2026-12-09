package mdd

import (
	"bytes"
	"fmt"
	"math"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/mem"
	"github.com/metadata-driven/mdd/meta"
	"github.com/metadata-driven/mdd/xquery"
)

// LookupItem is a model record or enum item that can be selected for a reference.
type LookupItem interface {
	ID() uint64
	String() string
	Description() string
	Icon() string
}

// Lookup returns a page of reference candidates. The offset counts results
// after applying the configured lookup, including its order and limits.
// Query templates are evaluated against the owning object.
func (a *Attribute) Lookup(offset uint64, limit int) []LookupItem {
	if a == nil || limit <= 0 || offset > math.MaxInt64-uint64(limit) {
		return nil
	}
	info := a.meta.Type()
	if info.Set || !info.IsReference() {
		return nil
	}
	if info.Target.Kind() == meta.KindEnum {
		return a.lookupEnum(info.Target.(meta.Enum), offset, limit)
	}
	ctx := a.owner.ctx
	set := ctx.NewSet(info.Target.(meta.Model).SetName())
	if expression := a.meta.LookupQuery(); expression != "" {
		set.query = ctx.schema.parseQuery(expression, set.tab.Table.Name, a.owner.self)
	}
	if !limitLookup(set.query, offset, limit) {
		return nil
	}
	var result []LookupItem
	for id := range set.seqIDs() {
		if offset > 0 {
			offset--
			continue
		}
		result = append(result, set.objectByID(id).modelObject())
	}
	return result
}

func limitLookup(query *driver.Query, offset uint64, limit int) bool {
	if query.Limit > 0 && uint64(query.Limit) <= offset {
		return false
	}
	if end := int64(offset) + int64(limit); query.Limit == 0 || end < query.Limit {
		query.Limit = end
	}
	return true
}

func (a *Attribute) lookupEnum(enum meta.Enum, offset uint64, limit int) []LookupItem {
	ctx := a.owner.ctx
	items := enum.Items()
	expression := a.meta.LookupQuery()
	if expression == "" {
		if offset >= uint64(len(items)) {
			return nil
		}
		var result []LookupItem
		start := int(offset)
		end := start + min(len(items)-start, limit)
		for _, item := range items[start:end] {
			result = append(result, ctx.schema.enumItem(enum, ctx.schema.itemIDs[item.Path()]))
		}
		return result
	}

	template := must(ctx.schema.queryTemplates.parse(expression))
	var text bytes.Buffer
	check(template.Execute(&text, a.owner.self))
	parsed := must(xquery.Parse(text.String(), xquery.Args{"from": enum.Path()}))
	if parsed.From != enum.Path() || len(parsed.Select) != 0 {
		panic(fmt.Errorf("mdd: %s.lookup must return items of %s", a.meta.Path(), enum.Path()))
	}
	query := &driver.Query{Table: enum.Path(), Limit: parsed.Limit}
	if parsed.Offset != nil {
		query.Offset = fmt.Sprint(parsed.Offset)
	}
	if !limitLookup(query, offset, limit) {
		return nil
	}
	table := &driver.Table{Name: enum.Path(), Columns: []*driver.Column{
		{Name: "name", Type: driver.TypeString},
		{Name: "title", Type: driver.TypeString},
		{Name: "description", Type: driver.TypeString},
		{Name: "icon", Type: driver.TypeString},
	}}
	for _, filter := range parsed.Where {
		name := filter.Field.String()
		typ := driver.TypeID
		if name != "id" {
			column := table.ColumnByName(name)
			if column == nil {
				panic(fmt.Errorf("mdd: unknown enum lookup field %q", name))
			}
			typ = column.Type
		}
		values := make([]any, len(filter.Values))
		for i, value := range filter.Values {
			values[i] = driver.Cast(value, typ, false)
		}
		query.Filters = append(query.Filters, driver.QueryFilter{QueryField: driver.QueryField{Column: name}, Op: filter.Op, Values: values})
	}
	for _, order := range parsed.Order {
		query.Order = append(query.Order, driver.QueryOrder{QueryField: driver.QueryField{Column: order.Field.String()}, Desc: order.Desc})
	}
	rows := make(map[uint64]driver.DataObject, len(items))
	for _, item := range items {
		rows[ctx.schema.itemIDs[item.Path()]] = driver.DataObject{
			"name": item.Name(), "title": item.Title(), "description": item.Description(), "icon": item.Icon(),
		}
	}
	connection := must(mem.NewConnection(&driver.Database{Tables: []*driver.Table{table}}, &mem.Snapshot{
		Tables: map[string]map[uint64]driver.DataObject{table.Name: rows},
	}, nil))
	defer connection.Close()
	tx := must(connection.OpenTransaction(ctx))
	defer tx.Rollback()
	var result []LookupItem
	_, err := tx.Fetch(query, func(id uint64, _ []any) error {
		if offset > 0 {
			offset--
		} else {
			result = append(result, ctx.schema.enumItem(enum, id))
		}
		return nil
	})
	check(err)
	return result
}
