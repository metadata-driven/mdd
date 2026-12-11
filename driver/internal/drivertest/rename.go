package drivertest

import (
	"strings"
	"testing"

	"github.com/metadata-driven/mdd/driver"
)

// StorageRenames exercises the rename contract on a persistent connection.
func StorageRenames(t *testing.T, connection, oldTable, newTable string) {
	t.Helper()
	schema := func(table, previous, label, oldLabel, file, oldFile string) *driver.Database {
		return &driver.Database{Connection: connection, Tables: []*driver.Table{{
			Name: table, PreviousName: previous,
			Columns: []*driver.Column{
				{Name: label, PreviousName: oldLabel, Type: driver.TypeString, Length: 64},
				{Name: file, PreviousName: oldFile, Type: driver.TypeFile},
				{Name: "other_name", Type: driver.TypeString, Length: 64},
			},
			Indexes: []*driver.Index{{Name: "by_name", Type: driver.IndexTypeUnique, Columns: []string{label}}},
		}}}
	}
	open := func(schema *driver.Database) driver.Connection {
		t.Helper()
		conn, err := driver.NewConnection(schema)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	insert := func(conn driver.Connection, table string) uint64 {
		t.Helper()
		tx, err := conn.OpenTransaction(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		id, err := tx.Set(table, 0, driver.DataObject{"nickname": "Alice", "portrait": []byte("photo"), "other_name": "Al"})
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	checkConflict := func(schema *driver.Database) {
		t.Helper()
		conn, err := driver.NewConnection(schema)
		if err == nil {
			conn.Close()
			t.Fatal("rename with two existing names succeeded")
		}
		if !strings.Contains(err.Error(), "both names exist") {
			t.Fatalf("expected rename conflict, got %v", err)
		}
	}
	old := schema(oldTable, "", "nickname", "", "portrait", "")
	conn := open(old)
	id := insert(conn, oldTable)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conflict := schema(newTable, oldTable, "nickname", "other_name", "portrait", "")
	conflict.Tables[0].Columns = conflict.Tables[0].Columns[:2]
	checkConflict(conflict)

	migrated := schema(newTable, oldTable, "display_name", "nickname", "avatar", "portrait")
	migrated.Tables[0].Columns = append(migrated.Tables[0].Columns, &driver.Column{Name: "region", PreviousName: "old_region", Type: driver.TypeString, Length: 64})
	plain := schema(newTable, "", "display_name", "", "avatar", "")
	plain.Tables[0].Columns = append(plain.Tables[0].Columns, &driver.Column{Name: "region", Type: driver.TypeString, Length: 64})
	for _, s := range []*driver.Database{migrated, migrated, plain} {
		func() {
			conn := open(s)
			defer conn.Close()
			tx, err := conn.OpenTransaction(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			row, err := tx.Get(newTable, id)
			if err != nil || row["display_name"] != "Alice" || row["other_name"] != "Al" || row["region"] != "" {
				t.Fatalf("migrated record %d = %#v, %v", id, row, err)
			}
			if f, ok := row["avatar"].(driver.File); !ok || f.String() != "photo" {
				t.Fatalf("migrated file = %T %v", row["avatar"], row["avatar"])
			}
			for _, key := range []string{"nickname", "portrait"} {
				if _, exists := row[key]; exists {
					t.Fatalf("old column %q remains", key)
				}
			}
		}()
	}
	conn = open(old)
	insert(conn, oldTable)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	checkConflict(migrated)
}
