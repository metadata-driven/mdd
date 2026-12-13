package meta

import "github.com/goldic/js"

type Primitive interface {
	Node
}

// TypeInfo describes an attribute's value or element type.
// For a resolved type, exactly one of Primitive, Model, or Enum is set
// and refers to the same metadata node as Node.
type TypeInfo struct {
	expr       string
	Node       Node
	Primitive  Primitive
	Model      Model
	Enum       Enum
	Collection bool
	Set        bool
	Length     int
	Precision  int
	Scale      int
}

const (
	TypeID       = "id"
	TypeBool     = "bool"
	TypeInt      = "int"
	TypeNumber   = "number"
	TypeDatetime = "datetime"
	TypeString   = "string"
	TypeBinary   = "binary"
	TypeJSON     = "json"
	TypeFile     = "file"
)

var predefinedTypeSpecs = []js.Object{
	{"name": TypeID, "title": "ID"},
	{"name": TypeBool, "title": "Boolean"},
	{"name": TypeInt, "title": "Integer"},
	{"name": TypeNumber, "title": "Number"},
	{"name": TypeDatetime, "title": "Datetime"},
	{"name": TypeString, "title": "String"},
	{"name": TypeBinary, "title": "Binary"},
	{"name": TypeJSON, "title": "JSON"},
	{"name": TypeFile, "title": "File"},
}

// String returns the normalized type expression.
func (t TypeInfo) String() string { return t.expr }

// IsPrimitive reports whether the scalar or collection element type is a built-in primitive.
func (t TypeInfo) IsPrimitive() bool {
	return t.Primitive != nil
}

// IsModel reports whether the value or element type is a model.
func (t TypeInfo) IsModel() bool {
	return t.Model != nil
}

// IsEnum reports whether the value or element type is an enumeration.
func (t TypeInfo) IsEnum() bool {
	return t.Enum != nil
}

// IsRef reports whether the type refers to a model or an enumeration.
func (t TypeInfo) IsRef() bool {
	return t.IsModel() || t.IsEnum()
}

// IsFile reports whether the logical type is file.
func (t TypeInfo) IsFile() bool {
	return t.PrimitiveTypeName() == TypeFile
}

// PrimitiveTypeName returns the primitive type name, or an empty string if absent.
func (t TypeInfo) PrimitiveTypeName() string {
	if t.Primitive == nil {
		return ""
	}
	return t.Primitive.Name()
}

// StorageType returns the primitive name for a stored value or collection element.
// References use TypeID. Queryable sets have no stored value and return "".
func (t TypeInfo) StorageType() string {
	if t.Set {
		return ""
	}
	if t.IsRef() {
		return TypeID
	}
	return t.PrimitiveTypeName()
}
