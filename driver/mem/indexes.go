package mem

import (
	"errors"
	"fmt"

	"github.com/metadata-driven/mdd/driver"
)

type uniqueIndex struct {
	name    string
	columns []*driver.Column
}

// ValidateIndexes rejects indexes over unsupported column types.
func ValidateIndexes(schema *driver.Database) error {
	if schema == nil {
		return nil
	}
	for _, table := range schema.Tables {
		if table == nil {
			return errors.New("invalid table")
		}
		for _, index := range table.Indexes {
			if index == nil {
				continue
			}
			for _, name := range index.Columns {
				col := table.ColumnByName(name)
				if col != nil && col.Type == driver.TypeFile {
					return fmt.Errorf("index %s.%s cannot include file column %q", table.Name, index.Name, name)
				}
				if col != nil && col.Type == driver.TypeJSON {
					return fmt.Errorf("index %s.%s cannot include JSON column %q", table.Name, index.Name, name)
				}
			}
		}
	}
	return nil
}

func resolveUniqueIndexes(table *driver.Table) ([]uniqueIndex, error) {
	var indexes []uniqueIndex
	for _, idx := range table.Indexes {
		if idx == nil || idx.Type != driver.IndexTypeUnique {
			continue
		}
		if len(idx.Columns) == 0 {
			return nil, fmt.Errorf("mem: unique index %s.%s has no columns", table.Name, idx.Name)
		}
		cols := make([]*driver.Column, 0, len(idx.Columns))
		hasID := false
		for _, name := range idx.Columns {
			if name == "id" {
				hasID = true
				continue
			}
			col := table.ColumnByName(name)
			if col == nil || col.Type == driver.TypeJSON {
				return nil, fmt.Errorf("mem: invalid unique index column %s.%s", table.Name, name)
			}
			cols = append(cols, col)
		}
		if !hasID {
			indexes = append(indexes, uniqueIndex{name: idx.Name, columns: cols})
		}
	}
	return indexes, nil
}

func checkUnique(table string, indexes []uniqueIndex, rows map[uint64]driver.DataObject, id uint64, candidate driver.DataObject) error {
	for _, idx := range indexes {
		for otherID, row := range rows {
			if otherID == id {
				continue
			}
			equal := true
			for _, col := range idx.columns {
				comparison, err := compare(candidate[col.Name], row[col.Name], col.Type)
				if err != nil {
					return fmt.Errorf("mem: unique index %s.%s: %w", table, idx.name, err)
				}
				if comparison != 0 {
					equal = false
					break
				}
			}
			if equal {
				return fmt.Errorf("mem: unique index %s.%s conflicts with record %d: %w", table, idx.name, otherID, driver.ErrUniqueConflict)
			}
		}
	}
	return nil
}
