// Package sqlite implements a SQLite storage driver without CGO.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/metadata-driven/mdd/driver"
	sqlite "modernc.org/sqlite"
)

// Connection provides access to a SQLite database.
type Connection struct {
	schema *driver.Database
	db     *sql.DB
}

var _ = driver.Register(open, "sqlite", "sqlite3", "db")

// OpenTransaction starts a SQLite transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, lockError(err)
	}
	return &transaction{c: c, tx: tx, ctx: ctx}, nil
}

// Close closes the database connection pool.
func (c *Connection) Close() error { return c.db.Close() }

var memoryID atomic.Uint64

func open(schema *driver.Database) (driver.Connection, error) {
	if schema == nil {
		return nil, errors.New("sqlite: schema required")
	}
	u, err := url.Parse(schema.Connection)
	if err != nil {
		return nil, err
	}
	if u.Host != "" {
		return nil, errors.New("sqlite: host is not supported")
	}
	path := u.Path
	if u.Opaque != "" {
		path = u.Opaque
	}
	if path == "" {
		return nil, errors.New("sqlite: path required")
	}
	dsn := (&url.URL{Scheme: "file", Path: path}).String()
	if path == ":memory:" {
		dsn = fmt.Sprintf("file:mdd_mem_%d?mode=memory&cache=shared", memoryID.Add(1))
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	dsn += separator + "_pragma=busy_timeout%285000%29"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	c := &Connection{schema: schema, db: db}
	if _, err = db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, lockError(err)
	}
	if err = c.rebase(); err != nil {
		db.Close()
		return nil, err
	}
	return c, nil
}

func lockError(err error) error {
	if err == nil {
		return nil
	}
	var e *sqlite.Error
	if errors.As(err, &e) && (e.Code()&255 == 5 || e.Code()&255 == 6) {
		return fmt.Errorf("%w: %v", driver.ErrLock, err)
	}
	return err
}
