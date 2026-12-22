package postgres

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/rename"
)

type storedColumn struct {
	typ                 string
	requiredWithDefault bool
	identity            string
	sequence            sql.NullString
}

// Rebase applies all schema changes in one transaction.
func (c *Connection) Rebase() error {
	plan, err := rename.Build(c.scheme, nil, nil)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	tx, err := c.db.Begin()
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()

	// Serialize inspection and DDL for connections targeting the same schema.
	if _, err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('mdd:rebase'), hashtext(current_schema()))"); err != nil {
		return dbError(err)
	}
	tables, err := readNames(tx, "SELECT tablename FROM pg_tables WHERE schemaname = current_schema()")
	if err != nil {
		return dbError(err)
	}
	for _, table := range c.scheme.Tables {
		if !validName(table.Name) || c.scheme.TableByName(table.Name) != table {
			return fmt.Errorf("postgres: invalid or duplicate table %q", table.Name)
		}
		if table.PreviousName != "" && !validName(table.PreviousName) {
			return fmt.Errorf("postgres: invalid previous table name %q", table.PreviousName)
		}
		name := quote(table.Name)
		if pair, ok := plan.Tables[table.Name]; ok {
			pending, err := rename.Move(tables, pair)
			if err != nil {
				return fmt.Errorf("postgres: %w", err)
			}
			if pending {
				if _, err := tx.Exec("ALTER TABLE " + quote(pair.From) + " RENAME TO " + name); err != nil {
					return dbError(err)
				}
			}
		}
		if !tables[table.Name] {
			if _, err := tx.Exec("CREATE TABLE " + name + " (id bigserial PRIMARY KEY CHECK (id > 0))"); err != nil {
				return dbError(err)
			}
		}
		if err := rebaseColumns(tx, table, plan.Columns[table.Name]); err != nil {
			return fmt.Errorf("postgres: table %q: %w", table.Name, dbError(err))
		}
		if err := rebaseIndexes(tx, table); err != nil {
			return fmt.Errorf("postgres: table %q: %w", table.Name, dbError(err))
		}
	}
	return dbError(tx.Commit())
}

func rebaseColumns(tx *sql.Tx, table *driver.Table, renames []rename.Pair) error {
	name := quote(table.Name)
	rows, err := tx.Query(`SELECT attname, format_type(atttypid, atttypmod),
		attnotnull AND atthasdef, attidentity,
		CASE WHEN attname = 'id' THEN pg_get_serial_sequence($1, 'id') END
		FROM pg_attribute WHERE attrelid = $1::text::regclass AND attnum > 0 AND NOT attisdropped
		AND (attname <> 'id' OR EXISTS (
			SELECT FROM pg_index WHERE indrelid = attrelid AND indisprimary AND indnkeyatts = 1 AND indkey[0] = attnum
		))`, name)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns := make(map[string]storedColumn)
	for rows.Next() {
		var column string
		var stored storedColumn
		if err := rows.Scan(&column, &stored.typ, &stored.requiredWithDefault, &stored.identity, &stored.sequence); err != nil {
			return err
		}
		columns[column] = stored
	}
	if err := rows.Err(); err != nil {
		return err
	}
	id, ok := columns["id"]
	if !ok {
		return fmt.Errorf("expected a primary key named id")
	}
	if id.typ != "bigint" {
		if err := migrateID(tx, name, id); err != nil {
			return err
		}
	} else if !id.sequence.Valid || (!id.requiredWithDefault && id.identity != "d") {
		return fmt.Errorf("expected a generated bigint primary key named id")
	}
	for _, pair := range renames {
		if !validName(pair.From) || !validName(pair.To) {
			return fmt.Errorf("invalid column rename from %q to %q", pair.From, pair.To)
		}
		pending, err := rename.Move(columns, pair)
		if err != nil {
			return err
		}
		if pending {
			if _, err := tx.Exec("ALTER TABLE " + name + " RENAME COLUMN " + quote(pair.From) + " TO " + quote(pair.To)); err != nil {
				return err
			}
		}
	}
	var additions []string
	for _, col := range table.Columns {
		if !validName(col.Name) || strings.EqualFold(col.Name, "id") || table.ColumnByName(col.Name) != col {
			return fmt.Errorf("invalid or duplicate column %q", col.Name)
		}
		typ, def, err := columnType(col)
		if err != nil {
			return fmt.Errorf("column %q: %w", col.Name, err)
		}
		if actual, exists := columns[col.Name]; exists {
			if actual.typ != typ || !actual.requiredWithDefault {
				return fmt.Errorf("column %q has type %s, expected %s NOT NULL with a default", col.Name, actual.typ, typ)
			}
			continue
		}
		additions = append(additions, "ADD COLUMN "+quote(col.Name)+" "+typ+" NOT NULL DEFAULT "+def)
	}
	if len(additions) > 0 {
		_, err = tx.Exec("ALTER TABLE " + name + " " + strings.Join(additions, ", "))
	}
	return err
}

func rebaseIndexes(tx *sql.Tx, table *driver.Table) error {
	name := quote(table.Name)
	existing, err := readNames(tx, `SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE i.indrelid = $1::regclass AND NOT i.indisprimary AND obj_description(c.oid, 'pg_class') = 'mdd managed'`, name)
	if err != nil {
		return err
	}
	var additions []string
	for _, idx := range table.Indexes {
		if idx == nil || idx.Name == "" || len(idx.Columns) == 0 || table.IndexByName(idx.Name) != idx {
			return fmt.Errorf("invalid or duplicate index")
		}
		columns := make([]string, len(idx.Columns))
		for i, field := range idx.Columns {
			col := table.ColumnByName(field)
			if field != "id" && col == nil {
				return fmt.Errorf("index %q: unknown column %q", idx.Name, field)
			}
			if idx.Type == driver.IndexTypeFulltext && (col == nil || col.Type != driver.TypeString) {
				return fmt.Errorf("full-text index %q requires string columns", idx.Name)
			}
			columns[i] = quote(field)
		}
		unique := ""
		definition := " ON " + name + " (" + strings.Join(columns, ", ") + ")"
		switch idx.Type {
		case "", driver.IndexTypeIndex:
		case driver.IndexTypeUnique:
			unique = "UNIQUE "
		case driver.IndexTypeFulltext:
			text := strings.Join(columns, " || ' ' || ")
			definition = " ON " + name + " USING gin (to_tsvector('simple'::regconfig, " + text + "))"
		default:
			return fmt.Errorf("unsupported index type %q", idx.Type)
		}
		// Index names are schema-wide. Include the definition so a changed
		// tuple or uniqueness flag replaces only the affected managed index.
		hash := sha256.Sum256([]byte(idx.Name + "\x00" + unique + definition))
		index := fmt.Sprintf("mdd_%x", hash[:16])
		if existing[index] {
			delete(existing, index)
			continue
		}
		additions = append(additions, "CREATE "+unique+"INDEX "+index+definition, "COMMENT ON INDEX "+index+" IS 'mdd managed'")
	}
	for index := range existing {
		if _, err := tx.Exec("DROP INDEX " + quote(index)); err != nil {
			return err
		}
	}
	for _, statement := range additions {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func migrateID(tx *sql.Tx, table string, id storedColumn) error {
	alter := "ALTER TABLE " + table + " ALTER COLUMN id "
	convert := alter + "TYPE bigint USING id::bigint"
	if id.identity != "" {
		// PostgreSQL widens identity sequences with their column. Allow explicit IDs too.
		_, err := tx.Exec(convert + ", ALTER COLUMN id SET GENERATED BY DEFAULT")
		return err
	}
	if _, err := tx.Exec(alter + "DROP DEFAULT"); err != nil {
		return err
	}
	if _, err := tx.Exec(convert); err != nil {
		return err
	}
	if id.sequence.Valid {
		// Serial sequences keep their own type and current position.
		if _, err := tx.Exec("ALTER SEQUENCE " + id.sequence.String + " AS bigint"); err != nil {
			return err
		}
		// DDL cannot bind parameters. Let PostgreSQL quote the sequence name as a literal.
		var literal string
		if err := tx.QueryRow("SELECT quote_literal($1::text)", id.sequence.String).Scan(&literal); err != nil {
			return err
		}
		_, err := tx.Exec(alter + "SET DEFAULT nextval(" + literal + "::regclass)")
		return err
	}
	if _, err := tx.Exec(alter + "ADD GENERATED BY DEFAULT AS IDENTITY"); err != nil {
		return err
	}
	// Start the new sequence after the existing records.
	_, err := tx.Exec("SELECT setval(pg_get_serial_sequence($1, 'id'), max(id)) FROM "+table+" HAVING max(id) IS NOT NULL", table)
	return err
}

func columnType(col *driver.Column) (typ, def string, err error) {
	switch col.Type {
	case driver.TypeID:
		return "bigint", "0 CHECK (" + quote(col.Name) + " >= 0)", nil
	case driver.TypeBoolean:
		return "boolean", "false", nil
	case driver.TypeInteger:
		return "bigint", "0", nil
	case driver.TypeDecimal:
		if col.Precision == 0 && col.Scale == 0 {
			return "numeric", "0", nil
		}
		if col.Precision < 1 || col.Precision > 1000 || col.Scale < 0 || col.Scale > col.Precision {
			return "", "", fmt.Errorf("invalid decimal precision %d or scale %d", col.Precision, col.Scale)
		}
		return fmt.Sprintf("numeric(%d,%d)", col.Precision, col.Scale), "0", nil
	case driver.TypeDatetime:
		return "timestamp with time zone", "'1970-01-01 00:00:00+00'", nil
	case driver.TypeString:
		if col.Length < 0 {
			return "", "", fmt.Errorf("invalid string length %d", col.Length)
		}
		if col.Length > 0 {
			return fmt.Sprintf("character varying(%d)", col.Length), "''", nil
		}
		return "text", "''", nil
	case driver.TypeBinary, driver.TypeFile:
		if col.Type == driver.TypeBinary && col.Length < 0 {
			return "", "", fmt.Errorf("invalid binary length %d", col.Length)
		}
		return "bytea", "''", nil
	case driver.TypeJSON:
		return "jsonb", "'null'::jsonb", nil
	default:
		return "", "", fmt.Errorf("unsupported type %d", col.Type)
	}
}

func readNames(tx *sql.Tx, query string, args ...any) (map[string]bool, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}

// PostgreSQL silently truncates identifiers longer than 63 bytes.
func validName(name string) bool {
	return name != "" && len(name) <= 63 && !strings.ContainsRune(name, 0)
}
