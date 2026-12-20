// Package mem implements a small, in-memory storage driver. Import this package
// to register the "mem" scheme with driver.NewConnection.
package mem

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/metadata-driven/mdd/driver"
)

// Connection stores database records in memory.
type Connection struct {
	schema *driver.Database
	unique map[*driver.Table][]uniqueIndex
	gate   chan struct{}
	state  *Snapshot
	save   SaveFunc
	closed bool
	mu     sync.Mutex
}

var _ = driver.Register(func(schema *driver.Database) (driver.Connection, error) {
	return NewConnection(schema, nil, nil)
}, "mem")

// NewConnection creates an in-memory database, optionally initialized from a
// snapshot. A persistent adapter can supply save to persist renamed snapshots
// and subsequent commits.
func NewConnection(schema *driver.Database, initial *Snapshot, save SaveFunc) (*Connection, error) {
	if schema == nil {
		schema = &driver.Database{}
	}
	if err := ValidateIndexes(schema); err != nil {
		return nil, fmt.Errorf("mem: %w", err)
	}
	c := &Connection{schema: schema, unique: make(map[*driver.Table][]uniqueIndex), gate: make(chan struct{}, 1), save: save}
	c.gate <- struct{}{}
	c.state = copySnapshot(initial)
	renamed, err := renameSnapshot(schema, c.state)
	if err != nil {
		return nil, fmt.Errorf("mem: %w", err)
	}
	for _, table := range schema.Tables {
		if table == nil || table.Name == "" {
			return nil, errors.New("mem: invalid table")
		}
		if c.state.Sequences[table.Name] > driver.MaxID {
			return nil, fmt.Errorf("mem: sequence for %s: %w", table.Name, driver.ErrIDOutOfRange)
		}
		if c.state.Tables[table.Name] == nil {
			c.state.Tables[table.Name] = map[uint64]driver.DataObject{}
		}
		for id, row := range c.state.Tables[table.Name] {
			if id == 0 || id > driver.MaxID {
				return nil, fmt.Errorf("mem: invalid record ID %d in %s", id, table.Name)
			}
			if row == nil {
				row = driver.DataObject{}
				c.state.Tables[table.Name][id] = row
			}
			for _, col := range table.Columns {
				value, err := driver.NormalizeColumnValue(col, row[col.Name])
				if err != nil {
					return nil, fmt.Errorf("mem: %s.%s: %w", table.Name, col.Name, err)
				}
				row[col.Name] = value
			}
			if id > c.state.Sequences[table.Name] {
				c.state.Sequences[table.Name] = id
			}
		}
		indexes, err := resolveUniqueIndexes(table)
		if err != nil {
			return nil, err
		}
		if len(indexes) != 0 {
			c.unique[table] = indexes
			rows := c.state.Tables[table.Name]
			for id, row := range rows {
				if err := checkUnique(table.Name, indexes, rows, id, row); err != nil {
					return nil, err
				}
			}
		}
	}
	if renamed && save != nil {
		if err := save(copySnapshot(c.state)); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// OpenTransaction starts an in-memory transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.gate:
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		c.gate <- struct{}{}
		return nil, errors.New("mem: connection is closed")
	}
	if err := ctx.Err(); err != nil {
		c.gate <- struct{}{}
		return nil, err
	}
	return &transaction{conn: c, ctx: ctx, state: copySnapshot(c.state)}, nil
}

// Close closes the in-memory connection.
func (c *Connection) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}
