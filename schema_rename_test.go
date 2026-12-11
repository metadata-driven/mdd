package mdd

import (
	"testing"

	"github.com/metadata-driven/mdd/meta"
)

func TestSchemaPreviousNames(t *testing.T) {
	cfg := meta.MustParseYAML([]byte(`
sources:
  - name: primary
    conn: 'mem:'
  - name: secondary
    conn: 'mem:'
models:
  - name: user
    previous_name: player
    set: users
    previous_set: players
    attrs:
      - name: display_name
        previous_name: nickname
      - name: active
        previous_name: enabled
        type: bool
        source: secondary
`))
	s := &schema{config: cfg}
	if err := s.convert(); err != nil {
		t.Fatal(err)
	}
	for source, column := range map[string][2]string{"primary": {"display_name", "nickname"}, "secondary": {"active", "enabled"}} {
		table := s.databaseByName[source].TableByName("users")
		if table == nil || table.PreviousName != "players" {
			t.Fatalf("%s table = %#v", source, table)
		}
		if col := table.ColumnByName(column[0]); col == nil || col.PreviousName != column[1] {
			t.Fatalf("%s column = %#v", source, col)
		}
	}
}
