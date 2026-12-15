package mdd

import (
	"bytes"
	"math/big"
	"reflect"
	"slices"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

func (o *object) Changed(name string) (old any, changed bool) {
	value, changed := o.changedValue(name)
	if !changed {
		return nil, false
	}
	return resolveAttributeValue(value, o.tab.Attrs[name], o.ctx), true
}

// Snapshot each field once, before its first write or an earlier Changed call.
// Read at most one row per source without flushing the buffered changes.
func (o *object) rememberOriginals() {
	if len(o.changes) == 0 {
		return
	}
	if o.original == nil {
		o.original = make(driver.DataObject, len(o.changes))
	}
	if o.isNew {
		for name := range o.changes {
			o.original[name] = nil
		}
		return
	}
	// Open transactions in storage order, starting with the primary source.
	for _, tab := range o.tab.storage {
		var row driver.DataObject
		loaded := false
		for name := range o.changes {
			if _, tracked := o.original[name]; tracked || o.tab.Attrs[name].table != tab {
				continue
			}
			value, cached := o.data[name]
			// Maps and slices may have been edited in place, and a file
			// reader may have been partially consumed.
			switch value.(type) {
			case []byte, []any, map[string]any, driver.File:
				cached = false
			}
			if !cached {
				if !loaded {
					row = o.ctx.readRow(tab, o.id)
					loaded = true
				}
				value = row[name]
				if file, ok := value.(driver.File); ok {
					// Reopening the reader after the write would read the new file.
					value = file.Bytes()
				}
			}
			o.original[name] = value
		}
	}
}

func (o *object) changedValue(name string) (any, bool) {
	if o == nil {
		return nil, false
	}
	current, pending := o.changes[name]
	old, tracked := o.original[name]
	if !tracked {
		if !pending {
			return nil, false
		}
		o.rememberOriginals()
		old = o.original[name]
	}
	attr := o.tab.Attrs[name]
	if attr.Type().IsFile() {
		return o.changedFile(attr, old)
	}
	if !pending {
		current = o.data[name]
	}
	if equalAttributeValues(attr, old, current) {
		return nil, false
	}
	return cloneDataValue(old), true
}

func (o *object) changedFile(attr *metaAttribute, old any) (any, bool) {
	name := attr.Name()
	previous, _ := old.([]byte)
	var current []byte
	if value, pending := o.changes[name]; pending {
		// Make a one-shot input replayable if inspected before the write.
		if literal, ok := value.(string); ok {
			current = []byte(literal)
		} else if value != nil {
			current = driver.NewFile(value).Bytes()
			o.changes[name] = driver.NewFile(current)
		}
	} else if file := o.ctx.readRow(attr.table, o.id)[name]; file != nil {
		if previous == nil {
			return nil, true
		}
		current = file.(driver.File).Bytes()
	}
	if bytes.Equal(previous, current) {
		return nil, false
	}
	if previous == nil {
		return nil, true
	}
	return driver.NewFile(previous), true
}

func equalAttributeValues(attr *metaAttribute, old, current any) bool {
	// An unset reference is stored as ID zero.
	if old == nil && attr.Type().IsRef() && current == uint64(0) {
		return true
	}
	if reflect.DeepEqual(old, current) {
		return true
	}
	// SQL drivers can return the same number with a different scale.
	if old == nil || current == nil || attr.Type().StorageType() != meta.TypeNumber {
		return false
	}
	if attr.Type().Collection {
		return slices.EqualFunc(old.([]any), current.([]any), equalDecimal)
	}
	return equalDecimal(old, current)
}

func equalDecimal(a, b any) bool {
	if a == b {
		return true
	}
	x, ok := new(big.Rat).SetString(primitiveNumber(a))
	y, valid := new(big.Rat).SetString(primitiveNumber(b))
	return ok && valid && x.Cmp(y) == 0
}
