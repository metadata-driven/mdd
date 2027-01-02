package meta

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/goldic/js"
)

type node struct {
	raw           js.Object
	section       string
	parent        *node
	group         *node
	root          *nodeRoot
	kind          int
	name          string
	previousName  string
	path          string
	title         string
	description   string
	icon          string
	options       js.Object
	id            int64
	itemData      js.Object
	itemsByID     map[int64]*node
	conn          string
	lookupQuery   string
	unit          string
	multiline     bool
	required      bool
	goType        reflect.Type
	set           *modelSet
	toTitle       string
	toDescription string
	toIcon        string
	parsedType    valueType
	indexType     IndexType
	groupAttrs    []Attribute
	cache         map[int]any
}

var (
	_ Node           = (*node)(nil)
	_ Domain         = (*node)(nil)
	_ Primitive      = (*node)(nil)
	_ Model          = (*node)(nil)
	_ Source         = (*node)(nil)
	_ Attribute      = (*node)(nil)
	_ Group          = (*node)(nil)
	_ Enum           = (*node)(nil)
	_ PredefinedItem = (*node)(nil)
	_ EnumItem       = (*node)(nil)
	_ Index          = (*node)(nil)
)

const (
	cacheChildren = iota
	cachePrimitiveTypes
	cacheTypes
	cacheEnums
	cacheAllEnums
	cacheDomains
	cacheModels
	cacheAllModels
	cacheDeclaredSources
	cacheSources
	cacheAttrs
	cacheItems
	cacheSource
	cacheType
	cacheQuery
	cacheIndexes
	cacheMemorySource
	cacheAttributeLayout
)

type attributeLayout struct {
	attrs  []Attribute
	groups []Group
	enums  []Enum
	models []Model
}

func (o *node) Raw() js.Object      { return o.raw }
func (o *node) Options() js.Object  { return o.options }
func (o *node) Root() Config        { return o.root }
func (o *node) String() string      { return o.Title() }
func (o *node) GoString() string    { return o.Path() }
func (o *node) Kind() int           { return o.kind }
func (o *node) Name() string        { return o.name }
func (o *node) Path() string        { return o.path }
func (o *node) Title() string       { return o.title }
func (o *node) Icon() string        { return o.icon }
func (o *node) Conn() string        { return o.conn }
func (o *node) LookupQuery() string { return o.lookupQuery }
func (o *node) Unit() string        { return o.unit }
func (o *node) Multiline() bool     { return o.multiline }
func (o *node) Required() bool      { return o.required }
func (o *node) DefaultValue() any   { return o.raw["default_value"] }
func (o *node) Data() js.Object     { return o.itemData }

func (o *node) ID() int64 {
	// ID-based conversions can receive any node through a Go interface.
	if o.kind != KindPredefinedItem && o.kind != KindEnumItem {
		panic(fmt.Errorf("meta: %q has no item ID", o.path))
	}
	return o.id
}

func (o *node) IndexType() IndexType { return o.indexType }

func (o *node) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Path())
}

func (o *node) Description() string {
	return o.description
}

func (o *node) ToTitle() string       { return o.toTitle }
func (o *node) ToDescription() string { return o.toDescription }
func (o *node) ToIcon() string        { return o.toIcon }

func (o *node) Parent() Node {
	if o.parent == nil {
		return nil
	}
	if o.parent.kind == KindConfig {
		return o.root
	}
	return o.parent
}

func (o *node) Lookup(path string) Node { return o.root.Lookup(path) }

func (o *node) newChild(raw js.Object, section string) *node {
	result := &node{raw: raw, section: section, parent: o, root: o.root}
	result.initialize(false)
	return result
}

func (o *node) initialize(inlineEnum bool) {
	o.name = optionalString(o.raw, "name", o.section+".name")
	if o.name == "" {
		switch o.section {
		case "root":
			o.name = "project"
		case "indexes":
			o.name = strings.Join(stringList(o.raw["attrs"], o.parent.path+".indexes.attrs"), "_")
			if o.name != "" && (o.raw["type"] == string(IndexTypeFulltext) || o.raw["type"] == string(IndexTypeUnique)) {
				o.name += "_" + o.raw["type"].(string)
			}
		}
	}

	switch o.section {
	case "root":
		o.path = "$"
	case "models", "enums":
		o.path = o.name
		if o.parent.kind == KindModel {
			o.path = o.parent.path + "." + o.name
		}
	case "attrs", "items":
		o.path = o.parent.path + "." + o.name
	case "types", "domains", "sources":
		o.path = o.section + "." + o.name
	default:
		o.path = o.parent.path + "." + o.section + "." + o.name
	}
	if !inlineEnum && o.section != "attrs" && o.raw.Has("default_value") {
		panic(fmt.Errorf("%s.default_value is only allowed on attributes", o.path))
	}
	if o.section == "attrs" {
		o.parsedType = valueType{name: TypeString, length: 255}
		if o.raw.Has("type") && !o.raw.Get("type").IsNull() {
			o.parsedType = parseValueType(optionalString(o.raw, "type", o.path+".type"))
		}
	}

	switch o.section {
	case "root":
		o.kind = KindConfig
	case "types":
		o.kind = KindType
	case "domains":
		o.kind = KindDomain
	case "sources":
		o.kind = KindSource
	case "models":
		o.kind = KindModel
	case "attrs":
		if o.parsedType.isSet {
			o.kind = KindSet
		} else {
			o.kind = KindAttr
		}
	case "enums":
		o.kind = KindEnum
	case "items":
		if o.parent.kind == KindEnum {
			o.kind = KindEnumItem
		} else {
			o.kind = KindPredefinedItem
		}
	case "indexes":
		o.kind = KindIndex
	case "groups":
		o.kind = KindGroup
	default:
		o.kind = KindUnknown
	}

	if o.section == "items" {
		data := optionalMap(o.raw, "data", o.path+".data")
		if data.Has("id") {
			panic(fmt.Errorf("%s.data.id is unsupported (move id next to name)", o.path))
		}
		o.itemData = data.Clone()
	}
	if !inlineEnum {
		o.options = optionalMap(o.raw, "options", o.path+".options")
		o.title = o.text("title")
		o.description = o.text("description")
		o.icon = o.text("icon")
	}
	if o.section == "groups" {
		label := o.text("group")
		if o.title == "" {
			o.title = label
		}
	}
	o.title = titleOrName(o.title, o.name)

	switch o.section {
	case "sources":
		o.conn = o.text("conn")
	case "models":
		o.previousName = o.optionalName("previous_name")
		o.toTitle = o.text("to_title")
		o.toDescription = o.text("to_description")
		o.toIcon = o.text("to_icon")
		o.set = newModelSet(o)
	case "attrs":
		o.previousName = o.optionalName("previous_name")
		o.lookupQuery = o.text("lookup")
		o.unit = o.text("unit")
		o.multiline = optionalBool(o.raw, "multiline", o.path+".multiline")
		o.required = optionalBool(o.raw, "required", o.path+".required")
		if o.raw.Has("indexed") {
			panic(fmt.Errorf("%s.indexed is unsupported (use index: regular or remove the field)", o.path))
		}
		if value := o.raw["index"]; value != nil {
			o.indexType = parseIndexType(value, o.path+".index")
		}
	case "indexes":
		o.indexType = IndexTypeRegular
		if value := o.raw["type"]; value != nil {
			o.indexType = parseIndexType(value, o.path+".type")
		}
	}
}

func (o *node) text(key string) string {
	return optionalString(o.raw, key, o.Path()+"."+key)
}

func (o *node) optionalName(key string) string {
	name := o.text(key)
	if name != "" {
		validateName(name, o.Path()+"."+key)
	}
	return name
}

func titleOrName(title, name string) string {
	if title != "" || name == "" {
		return title
	}
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}

func validateName(name, location string) {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, ".[]<> \t\r\n") {
		panic(fmt.Errorf("%s must be a nonempty local identifier", location))
	}
}

func declarations[T Node](o *node, section string) []T {
	list := objectList(o.raw, section, o.Path()+"."+section)
	result := make([]T, 0, len(list))
	names := make(map[string]bool, len(list))
	for i, raw := range list {
		child := o.newChild(raw, section)
		name := child.Name()
		validateName(name, fmt.Sprintf("%s.%s[%d].name", o.Path(), section, i))
		if names[name] {
			panic(fmt.Errorf("duplicate %s name %q in %s", section, name, o.Path()))
		}
		names[name] = true
		result = append(result, Node(child).(T))
	}
	return result
}

func appendNodes[T Node](result []Node, values []T) []Node {
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

func (o *node) Children() []Node {
	return cached(o, cacheChildren, func() []Node {
		var result []Node
		switch o.section {
		case "models":
			result = appendNodes(result, o.Attrs())
			result = appendNodes(result, o.Models())
			result = appendNodes(result, o.Enums())
			result = appendNodes(result, o.Groups())
			result = appendNodes(result, o.Indexes())
			result = appendNodes(result, o.Predefined())
		case "enums":
			result = appendNodes(result, o.Attrs())
			result = appendNodes(result, o.Items())
		}
		return result
	})
}

func (o *node) Enums() []Enum {
	return cached(o, cacheEnums, func() []Enum {
		enums := declarations[Enum](o, "enums")
		for _, enum := range enums {
			name := enum.Name()
			if !validTypePath(name) || o.kind == KindConfig && (isScalarType(name) || name == "enum") {
				panic(fmt.Errorf("%s: invalid or reserved enum name", enum.Path()))
			}
		}
		if o.kind == KindModel {
			enums = append(enums, o.attributeLayout().enums...)
		}
		return enums
	})
}

func (o *node) Domains() []Domain {
	return cached(o, cacheDomains, func() []Domain {
		switch o.section {
		case "attrs":
			if !o.raw.Has("domains") {
				return o.parent.Domains()
			}
		case "models":
		default:
			return nil
		}
		value := o.raw["domains"]
		if name, ok := value.(string); ok {
			value = []any{name}
		}
		if _, ok := value.([]any); !ok && (value != nil || o.section == "attrs") {
			panic(fmt.Errorf("%s.domains must be a string or a list of strings", o.Path()))
		}
		names := stringList(value, o.Path()+".domains")
		result := make([]Domain, 0, len(names))
		seen := make(map[string]bool, len(names))
		for _, name := range names {
			domain := findByName(o.root.Domains(), name)
			if domain == nil || seen[name] {
				panic(fmt.Errorf("%s references unknown or repeated domain %q", o.Path(), name))
			}
			seen[name] = true
			result = append(result, domain)
		}
		return result
	})
}

func (o *node) Attrs() []Attribute {
	if o.section == "models" {
		return cached(o, cacheAttrs, func() []Attribute { return o.attributeLayout().attrs })
	}
	if o.section == "groups" {
		return o.groupAttrs
	}
	return cached(o, cacheAttrs, func() []Attribute {
		switch o.section {
		case "enums":
			attrs := make([]Attribute, 0, 4)
			for _, name := range []string{"name", "title", "description", "icon"} {
				attrs = append(attrs, o.newChild(js.Object{"name": name, "type": TypeString}, "attrs"))
			}
			return attrs
		case "indexes":
			names := stringList(o.raw["attrs"], o.Path()+".attrs")
			if len(names) == 0 {
				panic(fmt.Errorf("%s.attrs must not be empty", o.Path()))
			}
			result := make([]Attribute, 0, len(names))
			seen := make(map[string]bool, len(names))
			for _, name := range names {
				attr := o.root.attrsByPath[o.parent.path+"."+name]
				if attr == nil || attr.Parent() != o.parent || attr.Type().Set || seen[name] {
					panic(fmt.Errorf("%s references unknown, repeated or queryable attribute %q", o.Path(), name))
				}
				seen[name] = true
				result = append(result, attr)
			}
			return result
		default:
			return nil
		}
	})
}

func (o *node) Groups() []Group {
	if o.section != "models" {
		return nil
	}
	return o.attributeLayout().groups
}

func (o *node) Models() []Model {
	switch o.kind {
	case KindConfig:
		return cached(o, cacheModels, func() []Model {
			return declarations[Model](o, "models")
		})
	case KindModel:
		return o.attributeLayout().models
	default:
		return nil
	}
}

func (o *node) attributeLayout() attributeLayout {
	return cached(o, cacheAttributeLayout, func() attributeLayout {
		result := attributeLayout{models: declarations[Model](o, "models")}
		attrs := make(map[string]*node)
		entries := objectList(o.raw, "attrs", o.Path()+".attrs")
		assignGroupNames(entries, o.Path())
		addAttr := func(raw js.Object, location string, group *node) Attribute {
			if raw.Has("model") {
				raw = result.inlineModel(o, raw, location)
			}
			attr := o.newChild(raw, "attrs")
			attr.group = group
			name := attr.Name()
			validateName(name, location+".name")
			if name == "id" {
				panic(fmt.Errorf("%s.name: id is reserved for the generated model identifier", location))
			}
			if name == "owner" && o.parent.kind == KindModel {
				panic(fmt.Errorf("%s.name: owner is reserved for the generated model reference", location))
			}
			if attr.parsedType.name == TypeID {
				panic(fmt.Errorf("%s.type: %q is reserved for the generated model identifier", location, attr.parsedType.expression()))
			}
			if attrs[name] != nil {
				panic(fmt.Errorf("duplicate attrs name %q in %s", name, o.Path()))
			}
			attrs[name] = attr
			result.attrs = append(result.attrs, attr)
			if attr.parsedType.isEnum {
				enum := &node{raw: raw, section: "enums", parent: o, root: o.root}
				enum.initialize(true)
				result.enums = append(result.enums, enum)
			}
			return attr
		}
		for i, raw := range entries {
			location := fmt.Sprintf("%s.attrs[%d]", o.Path(), i)
			if !raw.Has("group") {
				addAttr(raw, location, nil)
				continue
			}
			group := o.newChild(raw, "groups")
			for j, child := range objectList(raw, "attrs", location+".attrs") {
				attrLocation := fmt.Sprintf("%s.attrs[%d]", location, j)
				if child.Has("group") {
					panic(fmt.Errorf("%s: nested attribute groups are unsupported", attrLocation))
				}
				group.groupAttrs = append(group.groupAttrs, addAttr(child, attrLocation, group))
			}
			result.groups = append(result.groups, group)
		}
		for _, model := range result.models {
			set := model.Set()
			name := set.Name()
			if attr := attrs[name]; attr != nil {
				if !attr.parsedType.isSet || attr.parsedType.name != model.Path() {
					panic(fmt.Errorf("%s must have type set<%s>", attr.Path(), model.Path()))
				}
				continue
			}
			addAttr(js.Object{
				"name":        name,
				"type":        "set<" + model.Path() + ">",
				"title":       set.Title(),
				"description": set.Description(),
				"icon":        set.Icon(),
			}, set.Path(), nil)
		}
		if o.parent.kind == KindModel {
			owner := js.Object{"name": "owner", "type": o.parent.path, "index": string(IndexTypeRegular)}
			result.attrs = append(result.attrs, o.newChild(owner, "attrs"))
		}
		result.attrs = append(result.attrs, o.newChild(js.Object{"name": "id", "type": TypeID, "title": "ID"}, "attrs"))
		return result
	})
}

func (layout *attributeLayout) inlineModel(parent *node, raw js.Object, location string) js.Object {
	model := maps.Clone(stringMap(raw["model"], location+".model"))
	name := optionalString(raw, "name", location+".name")
	validateName(name, location+".name")
	if set := optionalString(model, "set", location+".model.set"); set != "" && set != name {
		panic(fmt.Errorf("%s.model.set must match attribute name %q", location, name))
	}
	model["set"] = name
	child := parent.newChild(model, "models")
	validateName(child.Name(), location+".model.name")
	layout.models = append(layout.models, child)

	typ := "set<" + child.Path() + ">"
	if raw["type"] != nil && parseValueType(optionalString(raw, "type", location+".type")).expression() != typ {
		panic(fmt.Errorf("%s.type must be %s", location, typ))
	}
	attr := maps.Clone(raw)
	attr["type"] = typ
	return attr
}

func (o *node) Predefined() []PredefinedItem {
	if o.kind != KindModel {
		return nil
	}
	return cached(o, cacheItems, func() []PredefinedItem { return declaredItems[PredefinedItem](o) })
}

func (o *node) Items() []EnumItem {
	if o.kind != KindEnum {
		return nil
	}
	return cached(o, cacheItems, func() []EnumItem { return declaredItems[EnumItem](o) })
}

func (o *node) Item(name string) EnumItem {
	if !strings.Contains(name, ".") {
		name = o.path + "." + name
	}
	if item, ok := o.root.nodesByPath[name].(*node); ok && item.kind == KindEnumItem && item.parent == o {
		return item
	}
	return nil
}

func (o *node) ItemByID(id int64) EnumItem {
	if item := o.itemsByID[id]; item != nil {
		return item
	}
	return nil
}

func declaredItems[T Node](o *node) []T {
	items := declarations[T](o, "items")
	byID := make(map[int64]*node, len(items))
	for i, item := range items {
		entry := Node(item).(*node)
		id := int64(i + 1)
		if raw, explicit := entry.raw["id"]; explicit {
			if raw == nil {
				panic(fmt.Errorf("%s.id must not be null", entry.Path()))
			}
			var ok bool
			id, ok = integerValue(raw)
			if !ok || id <= 0 {
				panic(fmt.Errorf("%s.id must be a positive integer", entry.Path()))
			}
		}
		if previous, ok := byID[id]; ok {
			panic(fmt.Errorf("%s and %s have duplicate item id %d", previous.Path(), entry.Path(), id))
		}
		entry.id = id
		byID[id] = entry
	}
	if o.kind == KindEnum {
		o.itemsByID = byID
	}
	return items
}

func (o *node) Indexes() []Index {
	return cached(o, cacheIndexes, func() []Index {
		if o.section != "models" {
			return nil
		}
		result := declarations[Index](o, "indexes")
		for _, attr := range o.Attrs() {
			indexType := attr.IndexType()
			if indexType == "" {
				continue
			}
			// A leading owner column also supports the generated set query.
			owner := attr.Name() == "owner" && o.parent.kind == KindModel
			var exists bool
			for _, index := range result {
				if index.IndexType() != indexType && !(owner && index.IndexType() == IndexTypeUnique) {
					continue
				}
				fields := index.Attrs()
				if (len(fields) == 1 || owner) && fields[0] == attr && index.Source() == attr.Source() {
					exists = true
					break
				}
			}
			if exists {
				continue
			}
			index := o.newChild(js.Object{"attrs": []any{attr.Name()}, "type": string(indexType)}, "indexes")
			if findByName(result, index.Name()) != nil {
				panic(fmt.Errorf("%s: generated index %q conflicts with a declared index", o.Path(), index.Name()))
			}
			result = append(result, index)
		}
		return result
	})
}

func (o *node) Source() Source {
	return cached(o, cacheSource, func() Source {
		if o.kind == KindEnum {
			return o.enumSource()
		}
		switch o.section {
		case "models", "attrs", "groups", "indexes":
		default:
			return nil
		}
		if name := o.text("source"); name != "" {
			return o.resolveSource(name)
		}
		switch o.section {
		case "indexes":
			var source Source
			for i, attr := range o.Attrs() {
				if i > 0 && source != attr.Source() {
					panic(fmt.Errorf("%s requires an explicit source for attributes in different sources", o.Path()))
				}
				source = attr.Source()
			}
			return source
		case "attrs", "groups":
			if o.group != nil {
				return o.group.Source()
			}
			return o.parent.Source()
		default:
			if o.parent.kind == KindModel {
				return o.parent.Source()
			}
			return o.root.DefaultSource()
		}
	})
}

func (o *node) enumSource() Source {
	for _, source := range o.root.Sources() {
		if source.Conn() == "mem:" {
			return source
		}
	}
	return nil
}

func (o *node) resolveSource(name string) Source {
	if result := findByName(o.root.Sources(), name); result != nil {
		return result
	}
	panic(fmt.Errorf("%s references unknown source %q", o.Path(), name))
}

func (o *node) Register(typ reflect.Type) struct{} {
	if o.kind != KindModel {
		panic(fmt.Errorf("meta: %q is not a model", o.path))
	}
	if typ == nil || typ.Kind() != reflect.Struct {
		panic(fmt.Errorf("meta: %q requires a Go struct type", o.path))
	}
	if o.goType == typ {
		return struct{}{}
	}
	if o.goType != nil {
		panic(fmt.Errorf("meta: %q already registered as %v", o.path, o.goType))
	}
	registry := o.root.modelByGoType
	if _, found := registry[typ]; found {
		// Models can share a Go type. Lookup by Go type is ambiguous.
		registry[typ] = nil
	} else {
		registry[typ] = o
	}
	o.goType = typ
	return struct{}{}
}

func (o *node) GoType() reflect.Type { return o.goType }

func (o *node) PreviousName() string { return o.previousName }
func (o *node) Set() ModelSet        { return o.set }

func (o *node) Type() TypeInfo {
	return cached(o, cacheType, func() TypeInfo {
		if o.section != "attrs" {
			return TypeInfo{}
		}
		parsed := o.parsedType
		if parsed.isEnum {
			parsed.name = o.path
		}
		result := TypeInfo{
			expr:       parsed.expression(),
			Node:       o.root.typeByReference(parsed.name),
			Collection: parsed.collection,
			Set:        parsed.isSet,
			Length:     parsed.length,
			Precision:  parsed.precision,
			Scale:      parsed.scale,
		}
		if result.Node == nil {
			panic(fmt.Errorf("%s references unknown type %q", o.Path(), parsed.name))
		}
		switch result.Node.Kind() {
		case KindType:
			result.Primitive = result.Node
		case KindModel:
			result.Model = result.Node.(Model)
		case KindEnum:
			result.Enum = result.Node.(Enum)
		}
		return result
	})
}

func (o *node) IsCreated() bool { return o.name == "created" && o.isScalarDatetime() }
func (o *node) IsUpdated() bool { return o.name == "updated" && o.isScalarDatetime() }

func (o *node) isScalarDatetime() bool {
	info := o.Type()
	return !info.Collection && !info.Set && info.PrimitiveTypeName() == TypeDatetime
}

func (o *node) Query() string {
	return cached(o, cacheQuery, func() string {
		if o.Kind() != KindSet {
			return ""
		}
		query := o.text("query")
		if model := o.Type().Model; model != nil && model.Parent() == o.parent {
			return strings.TrimSpace(query + " where(owner={{id}})")
		}
		return query
	})
}

func (o *node) warmCache() {
	o.Children()
	switch o.kind {
	case KindModel:
		o.Domains()
		o.Attrs()
		o.Groups()
		o.Predefined()
		o.Indexes()
		o.Source()
	case KindAttr, KindSet:
		o.Type()
		o.Domains()
		o.Source()
		o.Query()
	case KindEnum:
		o.Source()
	case KindIndex, KindGroup:
		o.Attrs()
		o.Source()
	}
}

func (o *node) validateStructure() {
	if o.section == "items" {
		return
	}
	if o.raw.Has("kind") {
		panic(fmt.Errorf("%s.kind is inferred and must not be declared", o.Path()))
	}
	if o.section != "models" && o.raw.Has("models") {
		panic(fmt.Errorf("%s.models: models may only be declared at the document root or on a model", o.Path()))
	}
	if o.section != "models" && o.raw.Has("enums") {
		panic(fmt.Errorf("%s.enums: enums may only be declared at the document root or on a model", o.Path()))
	}
	if o.section == "models" {
		if isScalarType(o.Name()) || o.Name() == "enum" || !validTypePath(o.Name()) || strings.Contains(o.Name(), ".") {
			panic(fmt.Errorf("%s: invalid or reserved model name", o.Path()))
		}
		for _, key := range []string{"model", "domain"} {
			if o.raw.Has(key) {
				panic(fmt.Errorf("%s.%s is unsupported in the models/sources format", o.Path(), key))
			}
		}
	}
	if o.section == "attrs" {
		for _, key := range []string{"domain", "len", "precision", "scale"} {
			if o.raw.Has(key) {
				panic(fmt.Errorf("%s.%s is unsupported; use the canonical type/source fields", o.Path(), key))
			}
		}
	}
}

// validate checks relationships after accessors have resolved and cached them.
func (o *node) validate() {
	switch o.section {
	case "models":
		o.validateItems()
	case "attrs":
		o.validateAttribute()
	case "indexes":
		if o.IndexType() == IndexTypeUnique {
			for _, attr := range o.Attrs() {
				field := attr.(*node)
				if !field.raw.Has("required") {
					field.required = true
				}
			}
		}
	}
}

func (o *node) validateAttribute() {
	for _, key := range []string{"multiple", "type_kind", "is_collection"} {
		if o.raw.Has(key) {
			panic(fmt.Errorf("%s.%s: cardinality must be expressed in type", o.Path(), key))
		}
	}
	if o.raw.Has("items") && !o.parsedType.isEnum {
		panic(fmt.Errorf("%s.items is allowed only on enum or enum[] declarations", o.Path()))
	}
	typeInfo := o.Type()
	if o.raw.Has("default_value") {
		if typeInfo.Set || o.IsCreated() || o.IsUpdated() {
			panic(fmt.Errorf("%s.default_value is not allowed on sets or automatic timestamps", o.Path()))
		}
		validationAttributeValue(o, o.DefaultValue(), o.Path()+".default_value")
	}
	if typeInfo.Collection && typeInfo.IsPrimitive() {
		switch typeInfo.Primitive.Name() {
		case TypeBool, TypeJSON, TypeFile:
			panic(fmt.Errorf("%s: %s attributes cannot be collections", o.Path(), typeInfo.Primitive.Name()))
		}
	}
	if o.raw.Has("query") && o.raw["query"] != nil && !typeInfo.Set {
		panic(fmt.Errorf("%s.query requires a set<T> attribute", o.Path()))
	}
	if o.raw.Has("lookup") && o.raw["lookup"] != nil {
		if !typeInfo.IsRef() || typeInfo.Set {
			panic(fmt.Errorf("%s.lookup requires a model or enum reference", o.Path()))
		}
	}
}

func (o *node) validateItems() {
	attrs := make(map[string]Attribute, len(o.Attrs()))
	for _, attr := range o.Attrs() {
		attrs[attr.Name()] = attr
	}
	for _, item := range o.Predefined() {
		data := item.Data()
		for _, key := range data.Keys() {
			attr := attrs[key]
			if attr == nil {
				panic(fmt.Errorf("%s.data.%s: unknown attribute of model %q", item.Path(), key, o.Path()))
			}
			validationAttributeValue(attr, data[key], item.Path()+".data."+key)
		}
	}
}

func findByName[T interface{ Name() string }](objects []T, name string) (zero T) {
	for _, value := range objects {
		if value.Name() == name {
			return value
		}
	}
	return zero
}

func cached[T any](o *node, key int, fn func() T) (zero T) {
	value, ok := o.cache[key]
	if ok {
		if value == nil {
			return zero
		}
		return value.(T)
	}
	result := fn()
	if o.cache == nil {
		o.cache = make(map[int]any)
	}
	o.cache[key] = result
	return result
}

// Reserve explicit names first so a later declaration cannot collide with a generated name.
func assignGroupNames(entries []js.Object, modelPath string) {
	named := make(map[string]bool)
	var unnamed []int
	for i, raw := range entries {
		if !raw.Has("group") {
			continue
		}
		if !raw.Has("name") {
			unnamed = append(unnamed, i)
			continue
		}
		location := fmt.Sprintf("%s.attrs[%d].name", modelPath, i)
		name := optionalString(raw, "name", location)
		validateName(name, location)
		if named[name] {
			panic(fmt.Errorf("duplicate group name %q in %s", name, modelPath))
		}
		named[name] = true
	}
	next := 1
	for _, i := range unnamed {
		for {
			name := fmt.Sprintf("group_%d", next)
			next++
			if named[name] {
				continue
			}
			entries[i] = maps.Clone(entries[i])
			entries[i]["name"] = name
			break
		}
	}
}
