package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/metadata-driven/mdd/driver"
)

// Connection provides access to a MySQL database.
type Connection struct {
	scheme *driver.Database
	op     *url.URL
	db     *sql.DB
}

var _ = driver.Register(newConnection, "mysql")

// SQLTracer logs SQL statements at the Debug level when non-nil.
// Configure it before using the driver.
var SQLTracer *slog.Logger

// OpenTransaction starts a MySQL transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	return newTransaction(c, ctx)
}

// Close closes the database connection pool.
func (c *Connection) Close() error {
	return c.db.Close()
}

// String returns the connection string.
func (c *Connection) String() string {
	return c.scheme.Connection
}

// Params returns the parsed connection URL.
func (c *Connection) Params() *url.URL {
	return c.op
}

func newConnection(scheme *driver.Database) (driver.Connection, error) {
	c := &Connection{
		scheme: scheme,
		op:     scheme.ConnectionURL(),
	}
	var err error
	c.db, err = c.openDBConnection()
	if err != nil {
		return nil, err
	}
	if err = c.Rebase(); err != nil {
		c.db.Close()
		return nil, err
	}
	return c, nil
}

func (c *Connection) openDBConnection() (*sql.DB, error) {
	op := *c.Params()
	options := strings.Split(op.RawQuery, "&")
	params := options[:0]
	var create bool
	for _, option := range options {
		key, value, _ := strings.Cut(option, "=")
		if key, _ = url.QueryUnescape(key); key != "create" {
			params = append(params, option)
			continue
		}
		value, err := url.QueryUnescape(value)
		if err != nil {
			return nil, fmt.Errorf("mysql: invalid create option: %w", err)
		}
		create = true
		if value != "" {
			create, err = strconv.ParseBool(value)
			if err != nil {
				return nil, fmt.Errorf("mysql: invalid create option: %w", err)
			}
		}
	}
	// Keep the native DSN parameters in their original form.
	op.RawQuery = strings.Join(params, "&")
	config, err := mysqlDriver.ParseDSN(strings.TrimPrefix(op.String(), "mysql://"))
	if err != nil {
		return nil, err
	}
	config.ParseTime = true
	config.Loc = time.UTC
	config.ClientFoundRows = true
	if create {
		if err := createDatabase(config); err != nil {
			return nil, err
		}
	}
	return sql.Open("mysql", config.FormatDSN())
}

func createDatabase(config *mysqlDriver.Config) error {
	if config.DBName == "" {
		return fmt.Errorf("mysql: create requires a database name")
	}
	serverConfig := config.Clone()
	serverConfig.DBName = ""
	server, err := sql.Open("mysql", serverConfig.FormatDSN())
	if err != nil {
		return err
	}
	defer server.Close()

	name := "`" + strings.ReplaceAll(config.DBName, "`", "``") + "`"
	if _, err := server.Exec("CREATE DATABASE IF NOT EXISTS " + name + " DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		return fmt.Errorf("mysql: create database %q: %w", config.DBName, err)
	}
	return nil
}
