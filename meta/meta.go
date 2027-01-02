package meta

import (
	"reflect"

	"github.com/goldic/js"
)

// Config is the root of a metadata document and provides access to its declarations.
type Config interface {
	Node

	// Domains returns the declared domains in document order.
	Domains() []Domain
	// Sources returns the declared sources, with an in-memory source for enums when needed.
	Sources() []Source
	// DefaultSource returns the first declared source, or nil if none is declared.
	DefaultSource() Source

	// FormatVersion returns the effective MDD format version.
	FormatVersion() string
	// Revision returns the configuration revision, defaulting to 1.0.0.
	Revision() Revision
	// Vars returns application-defined variables, or nil if vars is omitted or null.
	Vars() js.Object

	// PrimitiveTypes returns the built-in primitive types.
	PrimitiveTypes() []Primitive
	// Types returns primitive types, models, and enums, in that order.
	Types() []Node
	// Type returns the type at an exact path or the first match by name
	// in Types order. It returns nil if there is no match.
	Type(name string) Node

	// Models returns the root models in declaration order.
	Models() []Model
	// AllModels visits every model in depth-first order, parent before children.
	AllModels() []Model
	// Model returns the model with the given metadata name or path,
	// or nil if it is absent.
	Model(name string) Model
	// ModelByType returns the model registered for the given Go type,
	// or nil if there is no unique match.
	ModelByType(typ reflect.Type) Model

	// Enums returns the root enums in declaration order.
	Enums() []Enum
	// AllEnums returns root enums followed by each model's enums in AllModels order.
	AllEnums() []Enum
	// Enum returns the enum at an exact path or the first match by name
	// in AllEnums order. It returns nil if there is no match.
	Enum(name string) Enum
	// EnumItem returns an enum value by path, or nil if it is absent.
	// The enum portion may be a full path or a short name accepted by Enum.
	EnumItem(name string) EnumItem

	// Attr returns the attribute at the given path, or nil if it is absent.
	// Paths may follow references using field names or target model names.
	Attr(name string) Attribute

	// Bind fills each destination using the field rules of [Bind] and returns
	// this configuration. It panics if a destination is not a non-nil pointer
	// to a struct or a field cannot be bound. All destinations are resolved
	// before any of them are updated.
	Bind(dst ...any) Config
}

// Node describes an entry in the metadata graph.
// The parser's nodes marshal to JSON strings containing their canonical paths.
// Use Kind to identify the node's role. A node can implement several interfaces.
type Node interface {
	// Kind returns the node's role as one of the Kind constants.
	Kind() int
	// Name returns the local name of the node.
	Name() string
	// Path returns the canonical metadata path.
	Path() string
	// String returns the display title.
	String() string
	// GoString returns the canonical metadata path for %#v formatting.
	GoString() string

	// Root returns the configuration that owns this node.
	Root() Config
	// Parent returns the enclosing node, or nil for the configuration root.
	Parent() Node
	// Children returns the immediate children of the node in metadata order.
	Children() []Node
	// Lookup resolves a path or model set name in the configuration.
	// It returns nil if there is no match.
	Lookup(path string) Node

	// Title returns the display title, defaulting to Name with its first letter capitalized.
	Title() string
	// Description returns the display description.
	Description() string
	// Icon returns the display icon.
	Icon() string

	// Raw returns the underlying metadata object.
	Raw() js.Object
	// Options returns arbitrary schema and driver settings.
	Options() js.Object
}

// Node kinds identify the roles of normalized metadata nodes.
const (
	// KindUnknown identifies an unrecognized node.
	KindUnknown = iota
	// KindConfig identifies the configuration root.
	KindConfig
	// KindDomain identifies a domain declaration.
	KindDomain
	// KindSource identifies a storage source.
	KindSource
	// KindType identifies a built-in primitive type.
	KindType
	// KindModel identifies a model declaration.
	KindModel
	// KindAttr identifies a scalar, reference, or materialized collection attribute.
	KindAttr
	// KindSet identifies an attribute with a queryable result.
	KindSet
	// KindEnum identifies an enumeration.
	KindEnum
	// KindEnumItem identifies a value declared by an enum.
	KindEnumItem
	// KindIndex identifies a model index.
	KindIndex
	// KindGroup identifies a group of model attributes.
	KindGroup
	// KindPredefinedItem identifies a predefined model record.
	KindPredefinedItem
)

// Domain classifies models and attributes by subject area.
type Domain interface {
	Node
}

// Source describes a named storage source.
type Source interface {
	Node

	// Conn returns the driver connection string.
	Conn() string
}

// Model describes a named entity and its attributes.
type Model interface {
	Node

	// Source returns the model's effective storage source, or nil if none is available.
	Source() Source
	// Domains returns the model's domains in declaration order.
	Domains() []Domain

	// GoType returns the registered Go struct type, or nil if none is registered.
	GoType() reflect.Type
	// Register binds a Go struct type during sequential configuration setup.
	Register(reflect.Type) struct{}

	// Set describes the model's queryable set.
	Set() ModelSet

	// Models returns direct child models, named declarations first, then inline.
	Models() []Model
	// Enums returns enums declared on this model, named declarations first, then inline.
	Enums() []Enum

	// ToTitle returns the expression for an instance's title.
	ToTitle() string
	// ToDescription returns the expression for an instance's description.
	ToDescription() string
	// ToIcon returns the expression for an instance's icon.
	ToIcon() string

	// Attrs returns declared attributes, generated sets, the owner of a nested model and the ID.
	Attrs() []Attribute
	// Groups returns the attribute groups in declaration order.
	Groups() []Group
	// Indexes returns declared indexes and indexes generated from attribute shorthands.
	Indexes() []Index
	// Predefined returns the model's predefined records in declaration order.
	Predefined() []PredefinedItem

	// PreviousName returns the model's former local name, or an empty string if unspecified.
	PreviousName() string
}

// ModelSet exposes set properties declared on a model.
type ModelSet interface {
	// Model returns the model whose records form this set.
	Model() Model
	// Name returns the local set name, defaulting to the model name.
	Name() string
	// Path returns the query root, qualified by the enclosing model's path.
	Path() string
	// PreviousName returns the local previous_set value, or an empty string.
	PreviousName() string
	// PreviousPath qualifies PreviousName like Path and is empty when unspecified.
	PreviousPath() string
	// Title defaults to the capitalized local set name.
	Title() string
	Description() string
	Icon() string
}

// Enum describes an enumeration and its allowed values.
type Enum interface {
	Node

	// Items returns the enum values in declaration order.
	Items() []EnumItem
	// Item looks up a local name or canonical item path within this enum.
	// It returns nil for missing items and items of other enums.
	Item(name string) EnumItem
	// ItemByID returns the value with the given ID, or nil if it is absent.
	ItemByID(id int64) EnumItem
}

// EnumItem describes a value declared in an enumeration.
type EnumItem interface {
	Node

	// ID returns the explicit or positional identifier.
	ID() int64
}

// Attribute describes a field declared on a model or exposed by an enumeration.
type Attribute interface {
	Node

	// Source returns the attribute's effective storage source, or nil if none is available.
	Source() Source
	// Domains returns the attribute's effective domains in declaration order.
	Domains() []Domain

	// Type returns the resolved value type and its cardinality.
	Type() TypeInfo

	// DefaultValue returns the declared literal, or nil when omitted or null.
	// The runtime resolves local item names against the attribute's target type.
	DefaultValue() any

	// IsCreated reports whether this is the scalar datetime field named created.
	IsCreated() bool
	// IsUpdated reports whether this is the scalar datetime field named updated.
	IsUpdated() bool

	// Required reports whether the attribute requires a nonempty input value.
	// When omitted, the setting defaults to whether the attribute belongs to a unique index.
	Required() bool
	// IndexType returns the declared shorthand index type, or an empty value.
	IndexType() IndexType

	// Unit returns the declared unit text or template expression.
	Unit() string
	// Multiline reports whether the attribute requests a multiline text input.
	Multiline() bool

	// Query returns the effective expression, including any implicit owner filter.
	Query() string
	// LookupQuery returns the declared query expression for reference candidates.
	LookupQuery() string

	// PreviousName returns the attribute's former local name, or an empty string if unspecified.
	PreviousName() string
}

// Group describes a presentation and storage grouping of model attributes.
type Group interface {
	Node

	// Source returns the group's effective source, inherited from the model if omitted.
	Source() Source

	// Attrs returns the attributes in the group in declaration order.
	Attrs() []Attribute
}

// PredefinedItem describes a record declared in a model's items list.
type PredefinedItem interface {
	Node

	// ID returns the explicit or positional identifier.
	ID() int64
	// Data returns the item's declared data.
	Data() js.Object
}

// Index describes the attributes and storage source of a model index.
type Index interface {
	Node

	// Source returns the index's effective storage source, or nil if none is available.
	Source() Source

	// Attrs returns the indexed attributes in index order.
	Attrs() []Attribute
	// IndexType returns the kind of index.
	IndexType() IndexType
}

// IndexType describes how an index organizes its attributes.
type IndexType string

const (
	// IndexTypeRegular declares an ordinary, non-unique index.
	IndexTypeRegular IndexType = "regular"
	// IndexTypeUnique declares an index that enforces unique combinations of indexed values.
	IndexTypeUnique IndexType = "unique"
	// IndexTypeFulltext declares an index for full-text search.
	IndexTypeFulltext IndexType = "fulltext"
)
