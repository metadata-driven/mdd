package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/rename"
)

func (c *Connection) rebase() error {
	plan, err := rename.Build(c.schema, sqliteName, sqliteName)
	if err != nil {
		return fmt.Errorf("sqlite: %w", err)
	}
	ctx := context.Background()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return lockError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS "_mdd_sqlite_columns" (table_name TEXT NOT NULL, column_name TEXT NOT NULL, definition TEXT NOT NULL, PRIMARY KEY (table_name, column_name))`); err != nil {
		return lockError(err)
	}
	for _, table := range c.schema.Tables {
		if table.Name == "" || strings.EqualFold(table.Name, "_mdd_sqlite_columns") || strings.EqualFold(table.PreviousName, "_mdd_sqlite_columns") {
			return errors.New("sqlite: invalid table")
		}
		var oldIndexPrefix string
		if pair, ok := plan.Tables[table.Name]; ok {
			oldTable, err := renameTable(ctx, tx, pair)
			if err != nil {
				return err
			}
			if oldTable != "" {
				oldIndexPrefix = managedIndexPrefix(oldTable)
			}
		}
		_, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+quote(table.Name)+" ("+idColumnDefinition+")")
		if err != nil {
			return lockError(err)
		}
		rows, e := tx.QueryContext(ctx, "PRAGMA table_xinfo("+quote(table.Name)+")")
		if e != nil {
			return e
		}
		cols := map[string]string{}
		colNames := map[string]string{}
		nullable := false
		otherPrimaryKey := false
		for rows.Next() {
			var cid, nn, pk, hidden int
			var name, typ string
			var def any
			if e = rows.Scan(&cid, &name, &typ, &nn, &def, &pk, &hidden); e != nil {
				rows.Close()
				return e
			}
			key := sqliteName(name)
			cols[key] = strings.ToUpper(typ)
			colNames[key] = name
			if key != "id" && pk != 0 {
				otherPrimaryKey = true
			}
			if key != "id" && nn == 0 && hidden == 0 {
				nullable = true
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if _, ok := cols["id"]; !ok {
			return fmt.Errorf("sqlite: table %q: missing id column", table.Name)
		}
		for _, pair := range plan.Columns[table.Name] {
			oldKey, newKey := sqliteName(pair.From), sqliteName(pair.To)
			oldName, oldExists := colNames[oldKey]
			_, newExists := colNames[newKey]
			pending, err := pair.Pending(oldExists, newExists)
			if err != nil {
				return fmt.Errorf("sqlite: table %q: %w", table.Name, err)
			}
			if !pending {
				continue
			}
			if _, err = tx.ExecContext(ctx, "ALTER TABLE "+quote(table.Name)+" RENAME COLUMN "+quote(oldName)+" TO "+quote(pair.To)); err != nil {
				return lockError(err)
			}
			if _, err = tx.ExecContext(ctx, `UPDATE "_mdd_sqlite_columns" SET column_name=? WHERE table_name=? COLLATE NOCASE AND column_name=? COLLATE NOCASE`, pair.To, table.Name, oldName); err != nil {
				return lockError(err)
			}
			cols[newKey] = cols[oldKey]
			delete(cols, oldKey)
		}
		for _, col := range table.Columns {
			if col == nil || col.Name == "" || strings.EqualFold(col.Name, "id") {
				return fmt.Errorf("sqlite: invalid or reserved column")
			}
			def, e := columnType(col)
			if e != nil {
				return e
			}
			expected := strings.Fields(def)[0]
			description := fmt.Sprintf("%d:%d:%d", col.Type, col.Precision, col.Scale)
			var previous string
			e = tx.QueryRowContext(ctx, `SELECT definition FROM "_mdd_sqlite_columns" WHERE table_name=? AND column_name=?`, table.Name, col.Name).Scan(&previous)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return lockError(e)
			}
			if e == nil && previous != description {
				return fmt.Errorf("sqlite: incompatible schema change for %s.%s", table.Name, col.Name)
			}
			if errors.Is(e, sql.ErrNoRows) {
				if _, e = tx.ExecContext(ctx, `INSERT INTO "_mdd_sqlite_columns" (table_name,column_name,definition) VALUES (?,?,?)`, table.Name, col.Name, description); e != nil {
					return lockError(e)
				}
			}
			key := sqliteName(col.Name)
			if typ, ok := cols[key]; ok {
				if typ != expected {
					return fmt.Errorf("sqlite: column %s.%s has type %s, expected %s", table.Name, col.Name, typ, expected)
				}
				continue
			}
			if _, e = tx.ExecContext(ctx, "ALTER TABLE "+quote(table.Name)+" ADD COLUMN "+quote(col.Name)+" "+def); e != nil {
				return lockError(e)
			}
			cols[key] = expected
		}
		if nullable || cols["id"] != "INTEGER" {
			if otherPrimaryKey {
				return fmt.Errorf("sqlite: cannot replace a different primary key on %s", table.Name)
			}
			if err = rebuildTable(ctx, tx, table, cols); err != nil {
				return err
			}
		}
		for _, col := range table.Columns {
			if col.Type == driver.TypeJSON {
				if _, err = tx.ExecContext(ctx, "UPDATE "+quote(table.Name)+" SET "+quote(col.Name)+"='' WHERE "+quote(col.Name)+"='null'"); err != nil {
					return lockError(err)
				}
			}
		}
		indexPrefix := managedIndexPrefix(table.Name)
		expectedIndexes := make(map[string]bool, len(table.Indexes))
		for _, idx := range table.Indexes {
			if idx != nil {
				expectedIndexes[indexPrefix+idx.Name] = true
			}
		}
		indexList, e := tx.QueryContext(ctx, "SELECT name FROM pragma_index_list(?)", table.Name)
		if e != nil {
			return lockError(e)
		}
		var obsolete []string
		for indexList.Next() {
			var name string
			if e = indexList.Scan(&name); e != nil {
				indexList.Close()
				return e
			}
			if (strings.HasPrefix(name, indexPrefix) || oldIndexPrefix != "" && strings.HasPrefix(name, oldIndexPrefix)) && !expectedIndexes[name] {
				obsolete = append(obsolete, name)
			}
		}
		e = indexList.Err()
		indexList.Close()
		if e != nil {
			return e
		}
		for _, name := range obsolete {
			if _, e = tx.ExecContext(ctx, "DROP INDEX "+quote(name)); e != nil {
				return lockError(e)
			}
		}
		for _, idx := range table.Indexes {
			if idx == nil || idx.Name == "" || len(idx.Columns) == 0 {
				return errors.New("sqlite: invalid index")
			}
			if idx.Type != "" && idx.Type != driver.IndexTypeIndex && idx.Type != driver.IndexTypeUnique {
				return fmt.Errorf("sqlite: unsupported index type %q", idx.Type)
			}
			names := make([]string, len(idx.Columns))
			for i, name := range idx.Columns {
				if name != "id" && table.ColumnByName(name) == nil {
					return fmt.Errorf("sqlite: unknown index column %q", name)
				}
				names[i] = quote(name)
			}
			// SQLite index names are database-wide.
			indexName := indexPrefix + idx.Name
			var actualUnique int
			e = tx.QueryRowContext(ctx, `SELECT "unique" FROM pragma_index_list(?) WHERE name=?`, table.Name, indexName).Scan(&actualUnique)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return lockError(e)
			}
			indexRows, e := tx.QueryContext(ctx, "PRAGMA index_info("+quote(indexName)+")")
			if e != nil {
				return lockError(e)
			}
			var actual []string
			for indexRows.Next() {
				var seq, cid int
				var name string
				if e = indexRows.Scan(&seq, &cid, &name); e != nil {
					indexRows.Close()
					return e
				}
				actual = append(actual, name)
			}
			e = indexRows.Err()
			indexRows.Close()
			if e != nil {
				return e
			}
			if len(actual) > 0 && (!slices.Equal(actual, idx.Columns) || (actualUnique != 0) != (idx.Type == driver.IndexTypeUnique)) {
				if _, e = tx.ExecContext(ctx, "DROP INDEX "+quote(indexName)); e != nil {
					return lockError(e)
				}
			}
			unique := ""
			if idx.Type == driver.IndexTypeUnique {
				unique = "UNIQUE "
			}
			if _, err = tx.ExecContext(ctx, "CREATE "+unique+"INDEX IF NOT EXISTS "+quote(indexName)+" ON "+quote(table.Name)+" ("+strings.Join(names, ",")+")"); err != nil {
				return lockError(err)
			}
		}
	}
	return lockError(tx.Commit())
}

func renameTable(ctx context.Context, tx *sql.Tx, pair rename.Pair) (string, error) {
	var oldName sql.NullString
	var newExists bool
	const find = `SELECT name FROM sqlite_schema WHERE type IN ('table','view') AND name=? COLLATE NOCASE`
	if err := tx.QueryRowContext(ctx, `SELECT (`+find+`), EXISTS (`+find+`)`, pair.From, pair.To).Scan(&oldName, &newExists); err != nil {
		return "", lockError(err)
	}
	pending, err := pair.Pending(oldName.Valid, newExists)
	if err != nil || !pending {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "ALTER TABLE "+quote(oldName.String)+" RENAME TO "+quote(pair.To)); err != nil {
		return "", lockError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE "_mdd_sqlite_columns" SET table_name=? WHERE table_name=? COLLATE NOCASE`, pair.To, oldName.String); err != nil {
		return "", lockError(err)
	}
	return oldName.String, nil
}

var unsupportedTableConstraint = regexp.MustCompile(`(?i)\b(CHECK|COLLATE|UNIQUE|REFERENCES|GENERATED|WITHOUT|STRICT)\b`)

// rebuildTable converts the primary key and normalizes nullable columns in one transaction.
func rebuildTable(ctx context.Context, tx *sql.Tx, table *driver.Table, existing map[string]string) error {
	if len(existing) != len(table.Columns)+1 {
		return fmt.Errorf("sqlite: cannot migrate %s with unmanaged columns", table.Name)
	}
	var definition string
	if err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='table' AND name=? COLLATE NOCASE", table.Name).Scan(&definition); err != nil {
		return err
	}
	// Reference checks are recreated by columnType.
	for _, col := range table.Columns {
		if col.Type == driver.TypeID {
			definition = strings.ReplaceAll(definition, referenceCheck(col.Name), "")
		}
	}
	if unsupportedTableConstraint.MatchString(definition) ||
		(existing["id"] == "INTEGER" && !strings.Contains(strings.ToUpper(definition), "AUTOINCREMENT")) {
		return fmt.Errorf("sqlite: cannot safely migrate custom table %s", table.Name)
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, name := range tables {
		rows, err = tx.QueryContext(ctx, "PRAGMA foreign_key_list("+quote(name)+")")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, seq int
			var parent, from, to, onUpdate, onDelete, match string
			if err = rows.Scan(&id, &seq, &parent, &from, &to, &onUpdate, &onDelete, &match); err != nil {
				rows.Close()
				return err
			}
			if name == table.Name || strings.EqualFold(parent, table.Name) {
				rows.Close()
				return fmt.Errorf("sqlite: cannot automatically migrate foreign keys for %s", table.Name)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	// Non-INTEGER primary keys have an implicit index with no CREATE statement.
	rows, err = tx.QueryContext(ctx, `SELECT sql FROM sqlite_master
		WHERE tbl_name=? COLLATE NOCASE AND type IN ('index','trigger')
		AND name NOT IN (SELECT name FROM pragma_index_list(?) WHERE origin='pk')`, table.Name, table.Name)
	if err != nil {
		return err
	}
	var objects []string
	for rows.Next() {
		var sqlText sql.NullString
		if err = rows.Scan(&sqlText); err != nil {
			rows.Close()
			return err
		}
		if !sqlText.Valid {
			rows.Close()
			return fmt.Errorf("sqlite: cannot automatically migrate constraint on %s", table.Name)
		}
		objects = append(objects, sqlText.String)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	temp := fmt.Sprintf("_mdd_migrate_%d", memoryID.Add(1))
	defs := []string{idColumnDefinition}
	names := []string{"id"}
	// NULL would silently allocate a new ID. Make SQLite reject it instead.
	values := []string{"COALESCE(id, '')"}
	for _, col := range table.Columns {
		def, err := columnType(col)
		if err != nil {
			return err
		}
		name := quote(col.Name)
		defs = append(defs, name+" "+def)
		names = append(names, name)
		_, defaultSQL, _ := strings.Cut(def, " DEFAULT ")
		defaultSQL, _, _ = strings.Cut(defaultSQL, " CHECK (")
		value := "COALESCE(" + name + "," + defaultSQL + ")"
		if col.Type == driver.TypeJSON {
			value = "CASE WHEN " + name + " IS NULL OR " + name + "='null' THEN '' ELSE " + name + " END"
		}
		values = append(values, value)
	}
	// Creating the first AUTOINCREMENT table also creates sqlite_sequence.
	if _, err = tx.ExecContext(ctx, "CREATE TABLE "+quote(temp)+" ("+strings.Join(defs, ",")+")"); err != nil {
		return lockError(err)
	}
	var seq sql.NullInt64
	err = tx.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name=? COLLATE NOCASE", table.Name).Scan(&seq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, query := range []string{
		"INSERT INTO " + quote(temp) + " (" + strings.Join(names, ",") + ") SELECT " + strings.Join(values, ",") + " FROM " + quote(table.Name),
		"DROP TABLE " + quote(table.Name),
		"ALTER TABLE " + quote(temp) + " RENAME TO " + quote(table.Name),
	} {
		if _, err = tx.ExecContext(ctx, query); err != nil {
			return lockError(err)
		}
	}
	if seq.Valid {
		if _, err = tx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq=MAX(seq,?) WHERE name=?", seq.Int64, table.Name); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO sqlite_sequence(name,seq) SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name=?)", table.Name, seq.Int64, table.Name); err != nil {
			return err
		}
	}
	for _, query := range objects {
		if _, err = tx.ExecContext(ctx, query); err != nil {
			return lockError(err)
		}
	}
	return nil
}

const idColumnDefinition = "id INTEGER PRIMARY KEY AUTOINCREMENT"
const maxDecimalPrecision = 10

func columnType(c *driver.Column) (string, error) {
	switch c.Type {
	case driver.TypeID:
		return "INTEGER NOT NULL DEFAULT 0 " + referenceCheck(c.Name), nil
	case driver.TypeBoolean, driver.TypeInteger:
		return "INTEGER NOT NULL DEFAULT 0", nil
	case driver.TypeDecimal:
		precision := c.Precision
		if precision == 0 {
			precision = maxDecimalPrecision
		}
		if precision < 1 || precision > maxDecimalPrecision {
			return "", fmt.Errorf("sqlite: decimal precision for %s must be between 1 and %d", c.Name, maxDecimalPrecision)
		}
		if c.Scale < 0 || c.Scale > precision {
			return "", fmt.Errorf("sqlite: decimal scale for %s must be between 0 and %d", c.Name, precision)
		}
		return "REAL NOT NULL DEFAULT 0.0", nil
	case driver.TypeString:
		return "TEXT NOT NULL DEFAULT ''", nil
	case driver.TypeDatetime:
		return "TEXT NOT NULL DEFAULT '1970-01-01 00:00:00.000000'", nil
	case driver.TypeBinary, driver.TypeFile:
		return "BLOB NOT NULL DEFAULT X''", nil
	case driver.TypeJSON:
		return "TEXT NOT NULL DEFAULT ''", nil
	default:
		return "", fmt.Errorf("sqlite: unknown column type %d", c.Type)
	}
}

func referenceCheck(column string) string {
	name := quote(column)
	return "CHECK (typeof(" + name + ") = 'integer' AND " + name + " >= 0)"
}

func managedIndexPrefix(table string) string {
	return fmt.Sprintf("_mdd_%d_%s_", len(table), table)
}

func sqliteName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, name)
}
