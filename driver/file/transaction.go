package file

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/metadata-driven/mdd/driver"
)

type transaction struct {
	conn    *Connection
	inner   driver.Transaction
	ctx     context.Context
	temp    string
	records map[recordKey]bool
	files   map[fileKey]fileChange
	done    bool
}

type recordKey struct {
	table string
	id    uint64
}

type fileKey struct {
	recordKey
	attr string
}

type fileChange struct {
	path   string
	remove bool
}

var _ driver.Transaction = (*transaction)(nil)

func (t *transaction) Commit() error {
	if err := t.check(); err != nil {
		t.Rollback()
		return err
	}
	fail := func(err error) error {
		_ = t.conn.Close()
		t.Rollback()
		return fmt.Errorf("file: commit failed; reopen the storage: %w", err)
	}
	keys := make([]recordKey, 0, len(t.records))
	for key := range t.records {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].table != keys[j].table {
			return keys[i].table < keys[j].table
		}
		return keys[i].id < keys[j].id
	})
	var table *driver.Table
	for _, key := range keys {
		dir := t.conn.recordDir(key.table, key.id)
		if !t.records[key] {
			if err := os.RemoveAll(dir); err != nil {
				return fail(err)
			}
			continue
		}
		row, err := t.inner.Get(key.table, key.id)
		if err != nil {
			return fail(err)
		}
		if table == nil || table.Name != key.table {
			table = t.conn.schema.TableByName(key.table)
		}
		for _, col := range table.Columns {
			if col.Type == driver.TypeFile {
				delete(row, col.Name)
			} else if row[col.Name] == nil {
				row[col.Name] = driver.DefaultValue(col.Type)
			}
		}
		data, err := json.MarshalIndent(row, "", "  ")
		if err != nil {
			return fail(fmt.Errorf("encode %s/%d: %w", key.table, key.id, err))
		}
		if err = os.MkdirAll(dir, 0700); err != nil {
			return fail(err)
		}
		for fileKey, change := range t.files {
			if fileKey.recordKey != key {
				continue
			}
			dest := filepath.Join(dir, fileKey.attr)
			if change.remove {
				if err = os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fail(err)
				}
			} else if err = os.Rename(change.path, dest); err != nil {
				return fail(err)
			}
		}
		if err = os.WriteFile(filepath.Join(dir, "_data.json"), append(data, '\n'), 0600); err != nil {
			return fail(err)
		}
	}
	if err := t.inner.Commit(); err != nil {
		return fail(err)
	}
	t.done = true
	if t.temp != "" {
		_ = os.RemoveAll(t.temp)
	}
	return nil
}

func (t *transaction) Rollback() {
	if t.done {
		return
	}
	t.done = true
	t.inner.Rollback()
	if t.temp != "" {
		_ = os.RemoveAll(t.temp)
	}
}

func (t *transaction) Get(table string, id uint64) (driver.DataObject, error) {
	if err := t.check(); err != nil {
		return nil, err
	}
	row, err := t.inner.Get(table, id)
	if err != nil || row == nil {
		return row, err
	}
	for _, col := range t.conn.schema.TableByName(table).Columns {
		if col.Type != driver.TypeFile {
			continue
		}
		value, err := t.getFile(table, id, col.Name)
		if err != nil {
			return nil, err
		}
		row[col.Name] = value
	}
	return row, nil
}

func (t *transaction) Set(table string, id uint64, values driver.DataObject) (uint64, error) {
	if err := t.check(); err != nil {
		return 0, err
	}
	tab := t.conn.schema.TableByName(table)
	if tab == nil {
		return 0, fmt.Errorf("file: unknown table %q", table)
	}
	plain := driver.DataObject{}
	pending := map[string]fileChange{}
	cleanup := func() {
		for _, v := range pending {
			if v.path != "" {
				_ = os.Remove(v.path)
			}
		}
	}
	for name, v := range values {
		col := tab.ColumnByName(name)
		if col == nil {
			cleanup()
			return 0, fmt.Errorf("file: unknown column %s.%s", table, name)
		}
		if col.Type != driver.TypeFile {
			plain[name] = v
			continue
		}
		if v == nil {
			pending[name] = fileChange{remove: true}
			continue
		}
		var r io.Reader
		switch x := v.(type) {
		case []byte:
			if x == nil {
				pending[name] = fileChange{remove: true}
				continue
			}
			r = bytes.NewReader(x)
		case string:
			r = strings.NewReader(x)
		case io.Reader:
			r = x
		default:
			cleanup()
			return 0, fmt.Errorf("file: invalid file value for %s.%s", table, name)
		}
		path, e := t.stage(r)
		if e != nil {
			cleanup()
			return 0, e
		}
		pending[name] = fileChange{path: path}
	}
	id, err := t.inner.Set(table, id, plain)
	if err != nil {
		cleanup()
		return 0, err
	}
	t.records[recordKey{table, id}] = true
	for name, change := range pending {
		t.replaceFile(fileKey{recordKey{table, id}, name}, change)
	}
	return id, nil
}

func (t *transaction) Increment(table string, id uint64, values driver.DataObject) error {
	if err := t.check(); err != nil {
		return err
	}
	row, err := t.inner.Get(table, id)
	if errors.Is(err, driver.ErrNotFound) {
		return nil
	}
	if err != nil || row == nil {
		return err
	}
	if err = t.inner.Increment(table, id, values); err == nil && len(values) > 0 {
		t.records[recordKey{table, id}] = true
	}
	return err
}

func (t *transaction) Delete(table string, id uint64) error {
	if err := t.check(); err != nil {
		return err
	}
	row, err := t.inner.Get(table, id)
	if errors.Is(err, driver.ErrNotFound) {
		return nil
	}
	if err != nil || row == nil {
		return err
	}
	if err = t.inner.Delete(table, id); err != nil {
		return err
	}
	key := recordKey{table, id}
	t.records[key] = false
	for b, v := range t.files {
		if b.recordKey == key {
			if v.path != "" {
				_ = os.Remove(v.path)
			}
			delete(t.files, b)
		}
	}
	return nil
}

func (t *transaction) getFile(table string, id uint64, attr string) (driver.File, error) {
	path := t.filePath(fileKey{recordKey{table, id}, attr})
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || info.Size() == 0 {
		return nil, err
	}
	return driver.NewFile(func() (io.ReadCloser, error) {
		return t.openFile(table, id, attr)
	}), nil
}

func (t *transaction) openFile(table string, id uint64, attr string) (io.ReadCloser, error) {
	if err := t.check(); err != nil {
		return nil, err
	}
	col, err := t.column(table, attr)
	if err != nil {
		return nil, err
	}
	if col.Type != driver.TypeFile {
		return nil, fmt.Errorf("file: %s.%s is not a file", table, attr)
	}
	row, err := t.inner.Get(table, id)
	if err != nil || row == nil {
		return nil, err
	}
	path := t.filePath(fileKey{recordKey{table, id}, attr})
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return f, err
}

func (t *transaction) stage(src io.Reader) (string, error) {
	if err := t.check(); err != nil {
		return "", err
	}
	if src == nil {
		return "", errors.New("file: nil reader")
	}
	if t.temp == "" {
		dir, err := os.MkdirTemp(t.conn.root, ".mdd-tx-")
		if err != nil {
			return "", err
		}
		t.temp = dir
	}
	f, err := os.CreateTemp(t.temp, "value-")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_, err = io.Copy(f, &contextReader{ctx: t.ctx, src: src})
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func (t *transaction) replaceFile(key fileKey, change fileChange) {
	if prev, ok := t.files[key]; ok && prev.path != "" {
		_ = os.Remove(prev.path)
	}
	t.files[key] = change
	t.records[key.recordKey] = true
}

func (t *transaction) filePath(key fileKey) string {
	if change, ok := t.files[key]; ok {
		if change.remove {
			return ""
		}
		return change.path
	}
	return filepath.Join(t.conn.recordDir(key.table, key.id), key.attr)
}

func (t *transaction) column(table, attr string) (*driver.Column, error) {
	tab := t.conn.schema.TableByName(table)
	if tab == nil {
		return nil, fmt.Errorf("file: unknown table %q", table)
	}
	col := tab.ColumnByName(attr)
	if col == nil {
		return nil, fmt.Errorf("file: unknown column %s.%s", table, attr)
	}
	return col, nil
}

func (t *transaction) check() error {
	if t.done {
		return errors.New("file: transaction is closed")
	}
	return t.ctx.Err()
}

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}
