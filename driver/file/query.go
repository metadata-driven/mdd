package file

import (
	"fmt"
	"slices"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/query"
)

func (t *transaction) Fetch(q *driver.Query, fn func(uint64, []any) error) error {
	if err := t.check(); err != nil {
		return err
	}
	if q != nil {
		if len(q.SQLFilters) != 0 {
			return driver.ErrSQLUnsupported
		}
		plan, err := query.Resolve(t.conn.schema, q)
		if err != nil {
			return fmt.Errorf("file: %w", err)
		}
		index := plan.Index
		columns := make([]driver.QueryField, 0, len(q.Order)+len(q.Filters))
		for _, order := range q.Order {
			columns = append(columns, order.QueryField)
		}
		for _, filter := range q.Filters {
			columns = append(columns, filter.QueryField)
		}
		if index != nil && len(q.Order) == 0 {
			for _, name := range index.Columns {
				columns = append(columns, driver.QueryField{Column: name})
			}
		}
		for _, field := range columns {
			col, err := plan.Column(field)
			if err != nil {
				return fmt.Errorf("file: %w", err)
			}
			if col.Type == driver.TypeFile {
				return fmt.Errorf("file: file field %q in source %q cannot be queried", field.Column, field.Source)
			}
		}
		// File contents live outside the in-memory rows. Select each file's
		// record ID so its lazy value can be constructed at delivery time.
		var fileFields []int
		for i, field := range plan.Fields {
			if field.Type == driver.TypeFile {
				fileFields = append(fileFields, i)
			}
		}
		if len(fileFields) > 0 && fn != nil {
			innerQuery := *q
			innerQuery.Fields = slices.Clone(q.Fields)
			for _, i := range fileFields {
				innerQuery.Fields[i].Column = "id"
			}
			return t.inner.Fetch(&innerQuery, func(id uint64, data []any) error {
				for _, i := range fileFields {
					if data[i] == nil {
						continue
					}
					field := plan.Fields[i]
					value, err := t.getFile(plan.Sources[field.Source].Table.Name, data[i].(uint64), field.Name)
					if err != nil {
						return err
					}
					data[i] = value
				}
				return fn(id, data)
			})
		}
	}
	return t.inner.Fetch(q, fn)
}
