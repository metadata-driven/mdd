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
	"github.com/metadata-driven/mdd/driver/internal/rename"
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

// String returns the connection string.
func (c *Connection) String() string {
	return c.scheme.Connection
}

// Params returns the parsed connection URL.
func (c *Connection) Params() *url.URL {
	return c.op
}

// Close closes the database connection pool.
func (c *Connection) Close() error {
	return c.db.Close()
}

// OpenTransaction starts a MySQL transaction controlled by ctx.
func (c *Connection) OpenTransaction(ctx context.Context) (driver.Transaction, error) {
	return newTransaction(c, ctx)
}

// Rebase updates the database schema to match the configured schema.
func (c *Connection) Rebase() (err error) {
	defer recoverError(&err)
	ctx := context.Background()
	conn := noErrVal(c.db.Conn(ctx))
	defer conn.Close()
	// DDL commits independently of transactions. Keep schema inspection and
	// changes under a database-scoped lock on the same session.
	const lockName = "SHA2(CONCAT('mdd:rebase:', IF(@@lower_case_table_names=0, DATABASE(), LOWER(DATABASE()))), 256)"
	var locked sql.NullInt64
	var tableCase int
	noErr(conn.QueryRowContext(ctx, "SELECT GET_LOCK("+lockName+", 30), @@lower_case_table_names").Scan(&locked, &tableCase))
	if locked.Int64 != 1 {
		return fmt.Errorf("mysql: schema lock: %w", driver.ErrLock)
	}
	defer conn.ExecContext(ctx, "DO RELEASE_LOCK("+lockName+")")
	tableKey := func(name string) string {
		name = replEscName.Replace(name)
		if tableCase != 0 {
			name = strings.ToLower(name)
		}
		return name
	}
	plan, err := rename.Build(c.scheme, tableKey, columnKey)
	if err != nil {
		return fmt.Errorf("mysql: %w", err)
	}

	for _, tab := range c.scheme.Tables {
		for _, idx := range tab.Indexes {
			for _, name := range idx.Columns {
				col := tab.ColumnByName(name)
				if col != nil && col.Type == driver.TypeString && dbColumnType(col) == "longtext" {
					return fmt.Errorf("mysql: index %s cannot index longtext column %s.%s", idx.Name, tab.Name, name)
				}
			}
		}
	}

	tx := &transaction{conn: c, ctx: ctx, db: conn}
	dbTabs := make(map[string]string)
	for _, name := range tx.Tables() {
		dbTabs[tableKey(name)] = name
	}
	// Check all rename conflicts before changing or removing any objects.
	var tableRenames []rename.Pair
	columnRenames := make(map[string][]rename.Pair)
	for _, tab := range c.scheme.Tables {
		storage := dbTabs[tableKey(tab.Name)]
		if pair, ok := plan.Tables[tab.Name]; ok {
			old := dbTabs[tableKey(pair.From)]
			pending, err := pair.Pending(old != "", storage != "")
			if err != nil {
				return fmt.Errorf("mysql: %w", err)
			}
			if pending {
				storage = old
				tableRenames = append(tableRenames, rename.Pair{From: old, To: tab.Name})
			}
		}
		if storage == "" || len(plan.Columns[tab.Name]) == 0 {
			continue
		}
		columns := tx.columnsByName(storage)
		for _, pair := range plan.Columns[tab.Name] {
			old := columns[columnKey(pair.From)]
			pending, err := pair.Pending(old != nil, columns[columnKey(pair.To)] != nil)
			if err != nil {
				return fmt.Errorf("mysql: table %q: %w", tab.Name, err)
			}
			if pending {
				columnRenames[tab.Name] = append(columnRenames[tab.Name], rename.Pair{From: old.Name, To: pair.To})
			}
		}
	}
	for _, pair := range tableRenames {
		tx.RenameTable(pair.From, pair.To)
		delete(dbTabs, tableKey(pair.From))
		dbTabs[tableKey(pair.To)] = pair.To
	}
	for _, tab := range c.scheme.Tables {
		if _, exists := dbTabs[tableKey(tab.Name)]; !exists {
			tx.CreateTable(tab.Name)
		}
		for _, pair := range columnRenames[tab.Name] {
			tx.RenameColumn(tab.Name, pair.From, pair.To)
		}
		dbCols := tx.columnsByName(tab.Name)
		for _, col := range tab.Columns {
			if col.Name == "" {
				slog.Warn("mysql: skipping column with empty name", "table", tab.Name, "column", col)
				continue
			}
			key := columnKey(col.Name)
			if dbCol := dbCols[key]; dbCol == nil {
				tx.AddTableColumn(tab.Name, col)
			} else {
				if col.Type == driver.TypeJSON && dbCol.Type == "json" {
					tx.exec(fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s LONGTEXT NULL", escName(tab.Name), escName(col.Name)))
					dbCol.Type = "longtext"
					dbCol.Nullable = true
				}
				if dbCol.Nullable || col.Type == driver.TypeJSON {
					tx.normalizeNullColumn(tab.Name, col, dbCol.Nullable)
				}
				if dbCol.Type != dbColumnType(col) || dbCol.Nullable {
					tx.AlterTableColumn(tab.Name, col, "")
				}
			}
			delete(dbCols, key)
		}
		//-- drop columns --
		delete(dbCols, "id")
		// todo: ?? delete by special comment ??
		for _, col := range dbCols {
			if !strings.HasPrefix(col.Name, "_") { // extended columns
				tx.DropTableColumn(tab.Name, col.Name)
			}
		}

		//---- add indexes
		dbIdxs := map[string]*dbIndexInfo{}
		for _, idx := range tx.TableIndexes(tab.Name) {
			dbIdxs[idx.Name] = idx
		}
		for _, idx := range tab.Indexes {
			idxType := idx.Type
			if idxType == "" {
				idxType = driver.IndexTypeIndex
			}
			if dbIdx := dbIdxs[idx.Name]; dbIdx == nil {
				tx.addTableIndex(tab, idx)
			} else if !dbIdx.Managed || dbIdx.Type != idxType || strings.Join(dbIdx.Columns, ",") != strings.Join(idx.Columns, ",") {
				tx.DropTableIndex(tab.Name, idx.Name)
				tx.addTableIndex(tab, idx)
			}
			delete(dbIdxs, idx.Name)
		}
		// delete old indexes with prefix idx_
		for _, idx := range dbIdxs {
			if idx.Managed || strings.HasPrefix(idx.Name, "idx_") {
				tx.DropTableIndex(tab.Name, idx.Name)
			}
		}
	}
	return
}

func noErr(err error) {
	if err != nil {
		panic(err)
	}
}

func noErrVal[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func recoverError(err *error) {
	if r := recover(); r != nil {
		if err != nil {
			*err = fmt.Errorf("%v", r)
		}
	}
}
