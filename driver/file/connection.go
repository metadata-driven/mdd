// Package file stores records in directories and file fields as separate files.
// Transactions are not atomic: a failed commit can leave some files changed.
// Access from multiple connections or processes to the same directory is unsupported.
package file

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/rename"
	"github.com/metadata-driven/mdd/driver/mem"
)

// Connection stores records and file attributes in a directory.
type Connection struct {
	root   string
	schema *driver.Database
	memory *mem.Connection
}

var _ = driver.Register(open, "file")

// OpenTransaction starts a transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	inner, err := c.memory.OpenTransaction(ctx)
	if err != nil {
		return nil, err
	}
	return &transaction{conn: c, inner: inner, ctx: ctx, records: map[recordKey]bool{}, files: map[fileKey]fileChange{}}, nil
}

// Close closes the connection.
func (c *Connection) Close() error { return c.memory.Close() }

func open(schema *driver.Database) (driver.Connection, error) {
	if schema == nil {
		return nil, errors.New("file: schema required")
	}
	if err := mem.ValidateIndexes(schema); err != nil {
		return nil, fmt.Errorf("file: %w", err)
	}
	u, err := url.Parse(schema.Connection)
	if err != nil {
		return nil, err
	}
	if u.Host != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("file: host, query and fragment are not supported")
	}
	root := u.Path
	if u.Opaque != "" {
		root = u.Opaque
	}
	if root == "" {
		return nil, errors.New("file: directory is required")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, table := range schema.Tables {
		if table == nil || !safeName(table.Name) || table.PreviousName != "" && !safeName(table.PreviousName) {
			return nil, errors.New("file: invalid table name")
		}
		for _, col := range table.Columns {
			if col == nil || !safeName(col.Name) || col.Name == "id" || col.PreviousName != "" && !safeName(col.PreviousName) {
				return nil, fmt.Errorf("file: invalid column in %s", table.Name)
			}
		}
	}
	plan, err := rename.Build(schema, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("file: %w", err)
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	c := &Connection{root: root, schema: schema}
	var changes migration
	snapshot, err := c.load(plan, &changes)
	if err != nil {
		return nil, err
	}
	c.memory, err = mem.NewConnection(schema, snapshot, nil)
	if err != nil {
		return nil, err
	}
	if err = changes.apply(); err != nil {
		c.memory.Close()
		return nil, fmt.Errorf("file: migrate: %w", err)
	}
	return c, nil
}

func (c *Connection) recordDir(table string, id uint64) string {
	return filepath.Join(c.root, table, strconv.FormatUint(id/1000000, 10), strconv.FormatUint(id/1000%1000, 10), strconv.FormatUint(id, 10))
}

func safeName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
