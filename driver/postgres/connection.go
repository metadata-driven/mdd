// Package postgres registers the postgres and postgresql storage drivers for MDD.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/metadata-driven/mdd/driver"
)

// Connection provides access to a PostgreSQL database.
type Connection struct {
	scheme *driver.Database
	db     *sql.DB
}

var _ = driver.Register(open, "postgres", "postgresql")

// SQLTracer logs SQL statements without bound arguments at the debug level.
// Configure it before opening a connection.
var SQLTracer *slog.Logger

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

// Close releases the connection pool.
func (c *Connection) Close() error { return c.db.Close() }

func open(schema *driver.Database) (driver.Connection, error) {
	u := schema.ConnectionURL()
	if u == nil || u.Opaque != "" {
		return nil, errors.New("postgres: expected a PostgreSQL connection URL")
	}
	cfg, create, err := connectionConfig(u)
	if err != nil {
		return nil, err
	}
	if create {
		if err := createDatabase(*cfg); err != nil {
			return nil, err
		}
	}
	db := stdlib.OpenDB(*cfg)
	c := &Connection{scheme: schema, db: db}
	if err := c.Rebase(); err != nil {
		db.Close()
		return nil, err
	}
	return c, nil
}

func connectionConfig(u *url.URL) (*pgx.ConnConfig, bool, error) {
	// PostgreSQL URLs use %20 for spaces and treat '+' literally.
	options, err := url.ParseQuery(strings.ReplaceAll(u.RawQuery, "+", "%2B"))
	if err != nil {
		return nil, false, fmt.Errorf("postgres: connection options: %w", err)
	}
	create := options.Has("create")
	if value := options.Get("create"); value != "" {
		create, err = strconv.ParseBool(value)
		if err != nil {
			return nil, false, fmt.Errorf("postgres: invalid create option: %w", err)
		}
	}
	options.Del("create")

	// Keep TLS required for TCP unless the caller supplies a mode or service.
	if !options.Has("sslmode") && !options.Has("service") && os.Getenv("PGSSLMODE") == "" && os.Getenv("PGSERVICE") == "" {
		options.Set("sslmode", "require")
	}
	u.RawQuery = strings.ReplaceAll(options.Encode(), "+", "%20")
	cfg, err := pgx.ParseConfig(u.String())
	return cfg, create, err
}

// CREATE DATABASE must run outside a transaction in a different database.
func createDatabase(cfg pgx.ConnConfig) error {
	name := cfg.Database
	if !validName(name) {
		return errors.New("postgres: create requires a valid database name")
	}
	cfg.Database = "postgres"
	admin := stdlib.OpenDB(cfg)
	defer admin.Close()
	var exists bool
	const lookup = "SELECT EXISTS (SELECT FROM pg_database WHERE datname=$1)"
	if err := admin.QueryRow(lookup, name).Scan(&exists); err != nil || exists {
		return err
	}
	_, err := admin.Exec("CREATE DATABASE " + quote(name))
	var e *pgconn.PgError
	if errors.As(err, &e) && (e.Code == pgerrcode.DuplicateDatabase || e.Code == pgerrcode.UniqueViolation) {
		// Concurrent CREATE DATABASE can race on pg_database_datname_index.
		if admin.QueryRow(lookup, name).Scan(&exists) == nil && exists {
			return nil
		}
	}
	return err
}

func dbError(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		switch e.Code {
		case pgerrcode.UniqueViolation:
			return fmt.Errorf("%w: %w", driver.ErrUniqueConflict, err)
		case pgerrcode.LockNotAvailable, pgerrcode.DeadlockDetected, pgerrcode.SerializationFailure:
			return fmt.Errorf("%w: %w", driver.ErrLock, err)
		}
	}
	return err
}

func traceSQL(statement string) string {
	if SQLTracer != nil {
		SQLTracer.Debug("postgres: SQL statement", "sql", statement)
	}
	return statement
}

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }
