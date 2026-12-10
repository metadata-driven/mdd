package meta

import (
	"reflect"

	"github.com/goldic/js"
)

// Node kinds describe normalized metadata roles; they are not YAML fields.
const (
	KindUnknown = iota
	KindConfig
	KindDomain
	KindSource
	KindType
	KindModel
	KindAttr
	KindSet
	KindEnum
	KindItem
	KindIndex
	KindGroup
)

// Node contains the properties shared by every metadata node.
type Node interface {
	String() string
	Kind() int
	Path() string
	Parent() Node
	Root() Config
	Raw() js.Object
	Lookup(path string) Node
	Children() []Node
	Name() string
	// Title returns the display title, defaulting to Name with its first letter capitalized.
	Title() string
	Description() string
	Icon() string
	// Options returns arbitrary schema and driver settings.
	Options() js.Object
}

type Config interface {
	Node

	// Version returns the document's format version or the parser's current version.
	Version() string

	Domains() []Domain
	Sources() []Source
	// DefaultSource returns the first declared source, or nil when none are declared.
	DefaultSource() Source

	Types() []Primitive
	AllTypes() []Node
	// LookupType resolves a base name used in a type expression.
	LookupType(name string) Node

	Enums() []Enum
	EnumByType(typ reflect.Type) Enum
	LookupEnum(path string) Enum

	Models() []Model
	// ModelByType returns the model for a uniquely registered Go type,
	// or nil if there is no unique match.
	ModelByType(typ reflect.Type) Model
	// LookupModel returns the model with the given canonical name, or nil.
	LookupModel(name string) Model

	// LookupAttr finds an attribute by its canonical metadata path.
	LookupAttr(path string) Attribute
}

type Domain interface {
	Node
}

type Model interface {
	Node

	ModelType() reflect.Type
	// Register binds a Go struct type during sequential configuration setup.
	Register(reflect.Type) struct{}

	// SetName returns the canonical set name, defaulting to Name when set is omitted.
	// An explicitly empty or null set disables the queryable set.
	SetName() string
	// SetTitle returns the set's display title, defaulting to SetName with its first letter capitalized.
	SetTitle() string

	// ToTitle, ToDescription, and ToIcon return the instance presentation expressions.
	ToTitle() string
	ToDescription() string
	ToIcon() string

	Domains() []Domain
	Attrs() []Attribute
	Groups() []Group
	Items() []Item
	Indexes() []Index
	Source() Source
}

type Enum interface {
	Node

	ModelType() reflect.Type
	// Register binds a Go struct type during sequential configuration setup.
	Register(reflect.Type) struct{}

	Items() []Item
}

type Source interface {
	Node
	Conn() string
}

type Attribute interface {
	Node
	Type() TypeInfo
	// Required reports whether the attribute requires a nonempty input value.
	// When omitted, the setting defaults to whether the attribute belongs to a unique index.
	Required() bool
	// Unit returns the declared unit text or template expression.
	Unit() string
	// Domains returns the attribute's effective domains in declaration order.
	Domains() []Domain
	// IndexType returns the declared shorthand index type, or an empty value.
	IndexType() IndexType
	Query() string
	LookupQuery() string
	Source() Source
	Model() string
	// Multiline reports whether the attribute requests a multiline text input.
	Multiline() bool
}

// Group describes a presentation and storage grouping of model attributes.
type Group interface {
	Node
	Attrs() []Attribute
	// Source returns the group's effective source, inherited from the model if omitted.
	Source() Source
}

type Set interface {
	Attribute
}

type Item interface {
	Node
	// ItemID returns the effective identifier, whether explicit or positional.
	ItemID() any
	// Data returns the item payload.
	Data() js.Object
	Source() Source
	Model() string
}

type Index interface {
	Node
	Attrs() []Attribute
	IndexType() IndexType
	Source() Source
}
