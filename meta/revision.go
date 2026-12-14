package meta

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Revision identifies a configuration within its application's history.
// The Next methods return a new revision and panic on counter overflow.
type Revision struct {
	major  uint64
	schema uint64
	minor  uint64
}

// ParseRevision parses three unsigned decimal integers in major.schema.minor form.
func ParseRevision(value string) (Revision, error) {
	major, rest, _ := strings.Cut(value, ".")
	schema, minor, _ := strings.Cut(rest, ".")
	var r Revision
	var majorErr, schemaErr, minorErr error
	r.major, majorErr = strconv.ParseUint(major, 10, 64)
	r.schema, schemaErr = strconv.ParseUint(schema, 10, 64)
	r.minor, minorErr = strconv.ParseUint(minor, 10, 64)
	if majorErr != nil || schemaErr != nil || minorErr != nil {
		return Revision{}, fmt.Errorf("invalid revision %q: expected major.schema.minor", value)
	}
	return r, nil
}

// Parts returns the numeric components in major.schema.minor order.
func (r Revision) Parts() (major, schema, minor uint64) {
	return r.major, r.schema, r.minor
}

// Major returns the author-controlled release number.
func (r Revision) Major() uint64 { return r.major }

// Schema returns the storage schema revision across all sources in major.schema form.
func (r Revision) Schema() string {
	return fmt.Sprintf("%d.%d", r.major, r.schema)
}

// String returns the full configuration revision in major.schema.minor form.
func (r Revision) String() string {
	return fmt.Sprintf("%d.%d.%d", r.major, r.schema, r.minor)
}

// NextMajor starts a new author-selected release at schema and minor zero.
func (r Revision) NextMajor() Revision {
	if r.major == math.MaxUint64 {
		panic("major revision overflow")
	}
	return Revision{major: r.major + 1}
}

// NextSchema advances the storage schema and resets the minor component.
func (r Revision) NextSchema() Revision {
	if r.schema == math.MaxUint64 {
		panic("schema revision overflow")
	}
	return Revision{major: r.major, schema: r.schema + 1}
}

// NextMinor advances the configuration without changing the storage schema.
func (r Revision) NextMinor() Revision {
	if r.minor == math.MaxUint64 {
		panic("minor revision overflow")
	}
	r.minor++
	return r
}
