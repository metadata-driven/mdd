package drivertest_test

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metadata-driven/mdd/driver/internal/drivertest"
)

func TestStorageRenames(t *testing.T) {
	for _, name := range []string{"file", "json", "yaml", "mysql"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			connection := map[string]string{
				"file": "file:" + filepath.Join(dir, "files"),
				"json": filepath.Join(dir, "data.json"),
				"yaml": filepath.Join(dir, "data.yaml"),
			}[name]
			oldTable, newTable := "players", "users"
			if name == "mysql" {
				connection = "mysql://root@/testdb"
				var suffix [8]byte
				if _, err := rand.Read(suffix[:]); err != nil {
					t.Fatal(err)
				}
				oldTable = fmt.Sprintf("mdd_players_%x", suffix)
				newTable = fmt.Sprintf("mdd_users_%x", suffix)
				db, err := sql.Open("mysql", strings.TrimPrefix(connection, "mysql://"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if _, err := db.Exec("DROP TABLE IF EXISTS `" + oldTable + "`, `" + newTable + "`"); err != nil {
						t.Error(err)
					}
					_ = db.Close()
				})
			}
			drivertest.StorageRenames(t, connection, oldTable, newTable)
		})
	}
}
