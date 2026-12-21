package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/goldic/js"
	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/rename"
)

type schemaSession interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type dbColumnInfo struct {
	Name     string
	Type     string
	Nullable bool
}

type dbIndexInfo struct {
	Name    string
	Type    driver.IndexType
	Columns []string
	Managed bool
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
		id := dbCols["id"]
		if id == nil {
			return fmt.Errorf("mysql: table %q: missing id column", tab.Name)
		}
		if id.Type != "bigint" {
			tx.exec("ALTER TABLE " + escName(tab.Name) + " MODIFY COLUMN " + escName(id.Name) + " " + idColumnDefinition)
		}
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

// ------- get DDL-structure
func (t *transaction) Tables() (tables []string) {
	for _, vv := range t.queryAll("SHOW TABLES") {
		tables = append(tables, vv.Eq(0).String())
	}
	return
}

func (t *transaction) TableColumns(tableName string) (cols []*dbColumnInfo) {
	for _, vv := range t.queryAll(fmt.Sprintf("SHOW COLUMNS FROM %s", escName(tableName))) {
		cols = append(cols, &dbColumnInfo{
			Name:     vv.Eq(0).String(),
			Type:     integerDisplayWidth.ReplaceAllString(strings.ToLower(vv.Eq(1).String()), "${1}"),
			Nullable: strings.EqualFold(vv.Eq(2).String(), "YES"),
		})
	}
	return
}

func (t *transaction) TableIndexes(tableName string) (idxs []*dbIndexInfo) {
	//mysql> show indexes from _test;
	//+-------+------------+----------+--------------+-------------+-----------+-------------+----------+--------+------+------------+---------+---------------+---------+------------+
	//| Table | Non_unique | Key_name | Seq_in_index | Column_name | Collation | Cardinality | Sub_part | Packed | Null | Index_type | Comment | Index_comment | Visible | Expression |
	//+-------+------------+----------+--------------+-------------+-----------+-------------+----------+--------+------+------------+---------+---------------+---------+------------+
	//| _test |          0 | PRIMARY  |            1 | id          | A         |           0 |     NULL |   NULL |      | BTREE      |         |               | YES     | NULL       |
	//| _test |          0 | idx_uid  |            1 | uid         | A         |           0 |     NULL |   NULL |      | BTREE      |         |               | YES     | NULL       |
	//| _test |          1 | idx_ts   |            1 | ts          | A         |           0 |     NULL |   NULL |      | BTREE      |         |               | YES     | NULL       |
	//| _test |          1 | idx_title|            1 | title       | A         |           0 |     NULL |   NULL |      | BTREE      |         |               | YES     | NULL       |
	//| _test |          1 | idx_title|            2 | ts          | A         |           0 |     NULL |   NULL |      | BTREE      |         |               | YES     | NULL       |
	//| _test |          1 | idx_name |            1 | name        | NULL      |           0 |     NULL |   NULL |      | FULLTEXT   |         |               | YES     | NULL       |
	//+-------+------------+----------+--------------+-------------+-----------+-------------+----------+--------+------+------------+---------+---------------+---------+------------+
	//
	for _, vv := range t.queryAll(fmt.Sprintf("SHOW INDEXES FROM %s", escName(tableName))) {
		if vv.Eq(3).Int() > 1 { // Seq_in_index
			idx := idxs[len(idxs)-1]
			idx.Columns = append(idx.Columns, vv.Eq(4).String())
			continue
		}
		idx := &dbIndexInfo{
			Name:    vv.Eq(2).String(),
			Type:    driver.IndexType(strings.ToLower(vv.Eq(10).String())),
			Managed: vv.Eq(12).String() == "mdd managed",
			Columns: []string{vv.Eq(4).String()},
		}
		if vv.Eq(1).Int() == 0 && idx.Name != "PRIMARY" {
			idx.Type = driver.IndexTypeUnique
		} else if idx.Type == "btree" {
			idx.Type = driver.IndexTypeIndex // std index
		}
		idxs = append(idxs, idx)
	}
	return
}

func (t *transaction) CreateTable(tableName string) {
	t.exec(fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s(`id` %s PRIMARY KEY)",
		escName(tableName), idColumnDefinition,
	))
}

func (t *transaction) DropTable(tableName string) {
	t.exec(fmt.Sprintf(
		"DROP TABLE IF EXISTS %s",
		escName(tableName),
	))
}

func (t *transaction) RenameTable(tableOldName, tableNewName string) {
	t.exec(fmt.Sprintf(
		"RENAME TABLE %s TO %s",
		escName(tableOldName),
		escName(tableNewName),
	))
}

func (t *transaction) RenameColumn(table, oldName, newName string) {
	t.exec(fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", escName(table), escName(oldName), escName(newName)))
}

func (t *transaction) AddTableColumn(tableName string, col *driver.Column) {
	t.exec(fmt.Sprintf(
		"ALTER TABLE %s ADD COLUMN %s",
		escName(tableName),
		dbColumnDefinition(col),
	))
	//.($primary?" AUTO_INCREMENT PRIMARY KEY":"")
	//.($after?" AFTER `$after` ":"")
}

func (t *transaction) AlterTableColumn(tableName string, col *driver.Column, oldname string) {
	if oldname == "" {
		oldname = col.Name
	}
	t.exec(fmt.Sprintf(
		"ALTER TABLE %s CHANGE COLUMN %s %s",
		escName(tableName),
		escName(oldname),
		dbColumnDefinition(col),
	))
	// todo: drop and create column on Error 1366: Incorrect integer value: '' for column 'brand' at row 1
}

func (t *transaction) DropTableColumn(tableName, columnName string) {
	t.exec(fmt.Sprintf(
		"ALTER TABLE %s DROP COLUMN %s",
		escName(tableName),
		escName(columnName),
	))
}

func (t *transaction) DropTableIndex(tableName, idxName string) {
	t.exec(fmt.Sprintf(
		"ALTER TABLE %s DROP INDEX %s",
		escName(tableName),
		escName(idxName),
	))
}

func (t *transaction) addTableIndex(table *driver.Table, idx *driver.Index) {
	var idxType string
	switch idx.Type {
	case driver.IndexTypeIndex, "":
		idxType = ""
	case driver.IndexTypeUnique:
		idxType = "UNIQUE"
		for _, name := range idx.Columns {
			col := table.ColumnByName(name)
			if col != nil && ((col.Type == driver.TypeBinary && dbColumnType(col) == "longblob") || col.Type == driver.TypeFile || col.Type == driver.TypeJSON) {
				panic(fmt.Errorf("mysql: unique index %s cannot index %s.%s in full", idx.Name, table.Name, name))
			}
		}
	case driver.IndexTypeFulltext:
		idxType = "FULLTEXT"
	default:
		panic(fmt.Errorf("mysql> unknown index type `%s`", idx.Type))
	}
	t.exec(fmt.Sprintf(
		"ALTER TABLE %s ADD %s INDEX %s(`%s`) COMMENT 'mdd managed'",
		escName(table.Name),
		idxType,
		escName(idx.Name),
		strings.Join(idx.Columns, "`,`"),
	))
}

func (t *transaction) columnsByName(table string) map[string]*dbColumnInfo {
	columns := map[string]*dbColumnInfo{}
	for _, col := range t.TableColumns(table) {
		columns[columnKey(col.Name)] = col
	}
	return columns
}

func (t *transaction) normalizeNullColumn(table string, col *driver.Column, nullable bool) {
	var fallback string
	switch col.Type {
	case driver.TypeID, driver.TypeBoolean, driver.TypeInteger, driver.TypeDecimal:
		fallback = "0"
	case driver.TypeDatetime:
		fallback = "'1970-01-01 00:00:00'"
	case driver.TypeBinary, driver.TypeFile, driver.TypeJSON, driver.TypeString:
		fallback = "''"
	default:
		panic(fmt.Errorf("mysql: unsupported column type %d", col.Type))
	}
	column := escName(col.Name)
	condition := column + " IS NULL"
	if col.Type == driver.TypeJSON {
		condition += " OR " + column + " = 'null'"
	} else if !nullable {
		return
	}
	t.exec("UPDATE " + escName(table) + " SET " + column + " = " + fallback + " WHERE " + condition)
}

const idColumnDefinition = "BIGINT NOT NULL AUTO_INCREMENT"

func dbColumnDefinition(col *driver.Column) string {
	switch col.Type {
	case driver.TypeID,
		driver.TypeBoolean,
		driver.TypeInteger,
		driver.TypeDecimal:
		return fmt.Sprintf("%s %s NOT NULL DEFAULT 0", escName(col.Name), dbColumnType(col))
	case driver.TypeString:
		if typ := dbColumnType(col); typ == "longtext" {
			return fmt.Sprintf("%s %s NOT NULL DEFAULT ('')", escName(col.Name), typ)
		} else {
			return fmt.Sprintf("%s %s NOT NULL DEFAULT ''", escName(col.Name), typ)
		}
	case driver.TypeDatetime:
		return fmt.Sprintf("%s %s NOT NULL DEFAULT '1970-01-01 00:00:00.000000'", escName(col.Name), dbColumnType(col))
	case driver.TypeBinary, driver.TypeFile, driver.TypeJSON:
		return fmt.Sprintf("%s %s NOT NULL DEFAULT ('')", escName(col.Name), dbColumnType(col))
	}
	panic(fmt.Errorf("mysql> unknown column type: %d", col.Type))
}

func dbColumnType(col *driver.Column) string {
	switch col.Type {
	case driver.TypeBoolean:
		return "tinyint"
	case driver.TypeID, driver.TypeInteger:
		return "bigint"
	case driver.TypeDecimal:
		return fmt.Sprintf("decimal(%d,%d)", col.Precision, col.Scale)
	case driver.TypeString:
		if col.Length > 0 && col.Length < 1024 {
			return fmt.Sprintf("varchar(%d)", col.Length)
		}
		return "longtext"
	case driver.TypeDatetime:
		return "datetime(6)"
	case driver.TypeBinary:
		if col.Length < 0 {
			panic(fmt.Errorf("mysql: invalid binary length %d", col.Length))
		}
		if col.Length > 0 && col.Length <= 3072 {
			return fmt.Sprintf("varbinary(%d)", col.Length)
		}
		return "longblob"
	case driver.TypeFile:
		return "longblob"
	case driver.TypeJSON:
		return "longtext"
	}
	panic(fmt.Errorf("mysql> unknown column type: %d", col.Type))
	// by default ID
}

func (t *transaction) exec(query string) {
	_, err := t.db.ExecContext(t.ctx, t.traceSQL(query))
	noErr(err)
	//rowsAffected, err = res.RowsAffected()
	//t.assertNoErr(err)
}

func (t *transaction) queryAll(query string, args ...any) (res []js.Array) {
	rows := noErrVal(t.db.QueryContext(t.ctx, t.traceSQL(query), args...))
	defer rows.Close()

	cols := noErrVal(rows.Columns())
	n := len(cols)
	ss := make([]any, n)
	ii := make([]any, n)
	for i := range ii {
		ii[i] = &ss[i]
	}
	for rows.Next() {
		noErr(rows.Scan(ii...))
		cc := make([]any, n)
		copy(cc, ss)
		res = append(res, cc)
	}
	noErr(rows.Err())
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

// Integer display widths do not change storage size or signedness.
var integerDisplayWidth = regexp.MustCompile(`^(tinyint|smallint|mediumint|int|bigint)\([0-9]+\)`)
