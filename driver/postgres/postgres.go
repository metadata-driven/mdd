// Package postgres registers the postgres and postgresql storage drivers for MDD.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"

	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/metadata-driven/mdd/driver"
)

var _ = driver.Register(open, "postgres", "postgresql")

// SQLTracer logs SQL statements without bound arguments at the debug level.
// Configure it before opening a connection.
var SQLTracer *slog.Logger

func traceSQL(statement string) string {
	if SQLTracer != nil {
		SQLTracer.Debug("postgres: SQL statement", "sql", statement)
	}
	return statement
}

// Connection provides access to a PostgreSQL database.
type Connection struct {
	scheme *driver.Database
	db     *sql.DB
}

func open(schema *driver.Database) (driver.Connection, error) {
	u := schema.ConnectionURL()
	if u == nil || u.Opaque != "" {
		return nil, errors.New("postgres: expected a PostgreSQL connection URL")
	}
	options, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("postgres: connection options: %w", err)
	}
	if options.Has("create") {
		create := true
		if value := options.Get("create"); value != "" {
			create, err = strconv.ParseBool(value)
			if err != nil {
				return nil, fmt.Errorf("postgres: invalid create option: %w", err)
			}
		}
		options.Del("create")
		u.RawQuery = options.Encode()
		if create {
			if err := createDatabase(u); err != nil {
				return nil, err
			}
		}
	}

	db, err := sql.Open("postgres", u.String())
	if err != nil {
		return nil, err
	}
	c := &Connection{scheme: schema, db: db}
	if err := c.Rebase(); err != nil {
		db.Close()
		return nil, err
	}
	// Initialize the schema's lazy lookup maps before transactions can run concurrently.
	schema.TableByName("")
	for _, tab := range schema.Tables {
		tab.ColumnByName("")
		tab.IndexByName("")
	}
	return c, nil
}

// CREATE DATABASE must run outside a transaction in a different database.
func createDatabase(u *url.URL) error {
	cfg, err := pq.NewConfig(u.String())
	if err != nil {
		return err
	}
	name := cfg.Database
	if !validName(name) {
		return errors.New("postgres: create requires a valid database name")
	}
	cfg.Database = "postgres"
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return err
	}
	admin := sql.OpenDB(connector)
	defer admin.Close()
	var exists bool
	const lookup = "SELECT EXISTS (SELECT FROM pg_database WHERE datname=$1)"
	if err := admin.QueryRow(lookup, name).Scan(&exists); err != nil || exists {
		return err
	}
	_, err = admin.Exec("CREATE DATABASE " + quote(name))
	var e *pq.Error
	if errors.As(err, &e) && (e.Code == pqerror.DuplicateDatabase || e.Code == pqerror.UniqueViolation) {
		// Concurrent CREATE DATABASE can race on pg_database_datname_index.
		if admin.QueryRow(lookup, name).Scan(&exists) == nil && exists {
			return nil
		}
	}
	return err
}

func quote(name string) string { return pq.QuoteIdentifier(name) }

// Close releases the connection pool.
func (c *Connection) Close() error { return c.db.Close() }

// OpenTransaction starts a transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	return &transaction{conn: c, dbTx: tx, ctx: ctx}, nil
}

func dbError(err error) error {
	var e *pq.Error
	if errors.As(err, &e) {
		switch e.Code {
		case pqerror.UniqueViolation:
			return fmt.Errorf("%w: %w", driver.ErrUniqueConflict, err)
		case pqerror.LockNotAvailable, pqerror.TRDeadlockDetected, pqerror.TRSerializationFailure:
			return fmt.Errorf("%w: %w", driver.ErrLock, err)
		}
	}
	return err
}
