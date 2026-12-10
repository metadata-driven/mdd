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

// Config is the root of a metadata document and provides access to its declarations.
type Config interface {
	Node

	// Version returns the metadata format version, defaulting to CurrentVersion.
	Version() string

	// Domains returns the declared domains in document order.
	Domains() []Domain
	// Sources returns the declared sources, with an in-memory source for enums when needed.
	Sources() []Source
	// DefaultSource returns the first declared source, or nil if none is declared.
	DefaultSource() Source

	// Types returns primitive types, models, and enums, in that order.
	Types() []Node
	// PrimitiveTypes returns the built-in primitive types.
	PrimitiveTypes() []Primitive
	// TypeByName returns the type at an exact path or the first match by name
	// in Types order. It returns nil if there is no match.
	TypeByName(name string) Node

	// Models returns the models in declaration order.
	Models() []Model
	// ModelByType returns the model registered for the given Go type,
	// or nil if there is no unique match.
	ModelByType(typ reflect.Type) Model
	// ModelByName returns the model with the given metadata name or path,
	// or nil if it is absent.
	ModelByName(name string) Model

	// Enums returns root enums followed by model-scoped enums in model declaration order.
	Enums() []Enum
	// EnumByType returns the enum registered for the given Go type,
	// or nil if none is registered.
	EnumByType(typ reflect.Type) Enum
	// EnumByName returns the enum at an exact path or the first match by name
	// in Enums order. It returns nil if there is no match.
	EnumByName(name string) Enum

	// AttrByName returns the attribute at the given path, or nil if it is absent.
	// Paths may follow references using field names or target model names.
	AttrByName(name string) Attribute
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

// IndexType describes how an index organizes its attributes.
type IndexType string

const (
	IndexTypeRegular  IndexType = "regular"
	IndexTypeUnique   IndexType = "unique"
	IndexTypeFulltext IndexType = "fulltext"
)
