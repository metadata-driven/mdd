package file

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/driver/internal/atomicfile"
	"github.com/metadata-driven/mdd/driver/internal/rename"
	"github.com/metadata-driven/mdd/driver/mem"
)

type migration struct {
	files   []rename.Pair
	records []migrationRecord
	tables  []rename.Pair
}

type migrationRecord struct {
	path string
	data []byte
}

func (c *Connection) load(plan rename.Plan, changes *migration) (*mem.Snapshot, error) {
	snapshot := &mem.Snapshot{Tables: map[string]map[uint64]driver.DataObject{}}
	for _, table := range c.schema.Tables {
		rows := map[uint64]driver.DataObject{}
		snapshot.Tables[table.Name] = rows
		storageName := table.Name
		if pair, ok := plan.Tables[table.Name]; ok {
			move, pending, err := pathRename(c.root, pair)
			if err != nil {
				return nil, fmt.Errorf("file: %w", err)
			}
			if pending {
				storageName = pair.From
				changes.tables = append(changes.tables, move)
			}
		}
		base := filepath.Join(c.root, storageName)
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) && path == base {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || entry.Name() != "_data.json" {
				return nil
			}
			dir := filepath.Dir(path)
			id, e := strconv.ParseUint(filepath.Base(dir), 10, 63)
			if e != nil || id == 0 || dir != c.recordDir(storageName, id) {
				return fmt.Errorf("file: invalid record path %q", path)
			}
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			defer f.Close()
			dec := json.NewDecoder(f)
			dec.UseNumber()
			var obj driver.DataObject
			if e = dec.Decode(&obj); e != nil {
				return fmt.Errorf("file: decode %s: %w", path, e)
			}
			var extra any
			if e = dec.Decode(&extra); e != io.EOF {
				if e == nil {
					return fmt.Errorf("file: multiple JSON values in %s", path)
				}
				return fmt.Errorf("file: decode %s: %w", path, e)
			}
			if obj == nil {
				return fmt.Errorf("file: invalid record %s", path)
			}
			e = nil
			changed := false
			for _, pair := range plan.Columns[table.Name] {
				moved, err := rename.Move(obj, pair)
				if err != nil {
					return fmt.Errorf("file: %s: %w", path, err)
				}
				changed = changed || moved
				move, pending, err := pathRename(dir, pair)
				if err != nil {
					return fmt.Errorf("file: %s: %w", dir, err)
				}
				if pending {
					if table.ColumnByName(pair.To).Type != driver.TypeFile {
						return fmt.Errorf("file: cannot migrate file %s to a non-file column", move.From)
					}
					changes.files = append(changes.files, move)
				}
			}
			for _, col := range table.Columns {
				if col.Type == driver.TypeFile {
					if v, exists := obj[col.Name]; exists {
						if v != nil {
							return fmt.Errorf("file: file column in %s", path)
						}
						delete(obj, col.Name)
						changed = true
					}
					continue
				}
				if obj[col.Name] == nil {
					obj[col.Name] = driver.DefaultValue(col.Type)
					changed = true
				}
			}
			for _, col := range table.Columns {
				v, ok := obj[col.Name]
				if !ok || v == nil {
					continue
				}
				switch col.Type {
				case driver.TypeFile:
					return fmt.Errorf("file: file column in %s", path)
				case driver.TypeBinary:
					switch value := v.(type) {
					case string:
						obj[col.Name], e = base64.StdEncoding.DecodeString(value)
					case []byte:
						obj[col.Name] = value
					default:
						e = fmt.Errorf("expected base64 string, got %T", v)
					}
				case driver.TypeID:
					obj[col.Name], e = driver.NormalizeValue(driver.TypeID, v)
				case driver.TypeInteger:
					obj[col.Name], e = strconv.ParseInt(fmt.Sprint(v), 10, 64)
				case driver.TypeDecimal:
					if _, ok := v.(string); !ok {
						obj[col.Name] = fmt.Sprint(v)
					}
				case driver.TypeDatetime:
					switch value := v.(type) {
					case string:
						obj[col.Name], e = driver.ParseTime(value)
					case time.Time:
						obj[col.Name] = value.UTC()
					default:
						e = fmt.Errorf("timestamp expected, got %T", v)
					}
				}
				if e != nil {
					return fmt.Errorf("file: %s.%s: %w", table.Name, col.Name, e)
				}
			}
			if changed {
				plain := make(driver.DataObject, len(obj))
				for name, value := range obj {
					col := table.ColumnByName(name)
					if col == nil || col.Type != driver.TypeFile {
						plain[name] = value
					}
				}
				data, err := json.MarshalIndent(plain, "", "  ")
				if err != nil {
					return err
				}
				changes.records = append(changes.records, migrationRecord{path: path, data: append(data, '\n')})
			}
			rows[id] = obj
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return snapshot, nil
}

func (m *migration) apply() error {
	for _, pair := range m.files {
		if err := os.Rename(pair.From, pair.To); err != nil {
			return err
		}
	}
	for _, record := range m.records {
		if err := atomicfile.Write(record.path, record.data); err != nil {
			return err
		}
	}
	// Keep the old table directory in place until all of its records are ready.
	for _, pair := range m.tables {
		if err := os.Rename(pair.From, pair.To); err != nil {
			return err
		}
	}
	return nil
}

func pathRename(dir string, names rename.Pair) (rename.Pair, bool, error) {
	paths := rename.Pair{From: filepath.Join(dir, names.From), To: filepath.Join(dir, names.To)}
	_, oldErr := os.Lstat(paths.From)
	_, newErr := os.Lstat(paths.To)
	for _, err := range []error{oldErr, newErr} {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return paths, false, err
		}
	}
	pending, err := names.Pending(oldErr == nil, newErr == nil)
	return paths, pending, err
}
