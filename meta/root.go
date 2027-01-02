package meta

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/goldic/js"
	"github.com/metadata-driven/mdd/internal/binding"
)

// nodeRoot owns the configuration-wide indexes and the metadata tree.
type nodeRoot struct {
	node

	revision       Revision
	vars           js.Object
	nodesByPath    map[string]Node
	attrsByPath    map[string]Attribute
	typesByName    map[string]Node
	enumsByName    map[string]Enum
	referencePaths map[string]string
	modelByGoType  map[reflect.Type]*node
}

var _ Config = (*nodeRoot)(nil)

func newRootNode(raw js.Object, revision Revision) *nodeRoot {
	result := &nodeRoot{
		node:          node{raw: raw, section: "root"},
		revision:      revision,
		vars:          optionalMap(raw, "vars", "root.vars"),
		modelByGoType: make(map[reflect.Type]*node),
	}
	result.root = result
	result.initialize(false)
	result.warm()
	return result
}

func (o *nodeRoot) FormatVersion() string { return o.raw.GetStr("mdd") }
func (o *nodeRoot) Revision() Revision    { return o.revision }
func (o *nodeRoot) Vars() js.Object       { return o.vars }

func (o *nodeRoot) Children() []Node {
	return cached(&o.node, cacheChildren, func() []Node {
		var result []Node
		result = appendNodes(result, o.PrimitiveTypes())
		result = appendNodes(result, o.Domains())
		result = appendNodes(result, o.Models())
		result = appendNodes(result, o.Enums())
		return appendNodes(result, o.Sources())
	})
}

func (o *nodeRoot) Domains() []Domain {
	return cached(&o.node, cacheDomains, func() []Domain {
		return declarations[Domain](&o.node, "domains")
	})
}

func (o *nodeRoot) PrimitiveTypes() []Primitive {
	return cached(&o.node, cachePrimitiveTypes, func() []Primitive {
		result := make([]Primitive, len(predefinedTypeSpecs))
		for i, spec := range predefinedTypeSpecs {
			result[i] = o.newChild(spec.Clone(), "types")
		}
		return result
	})
}

func (o *nodeRoot) Types() []Node {
	return cached(&o.node, cacheTypes, func() []Node {
		result := make([]Node, 0, len(o.PrimitiveTypes())+len(o.AllModels()))
		result = appendNodes(result, o.PrimitiveTypes())
		result = appendNodes(result, o.AllModels())
		return appendNodes(result, o.AllEnums())
	})
}

func (o *nodeRoot) Type(name string) Node {
	return o.typesByName[name]
}

func (o *nodeRoot) typeByReference(name string) Node {
	typ := o.Type(name)
	if typ == nil {
		return nil
	}
	canonical := typ.Path()
	if typ.Kind() == KindType {
		canonical = typ.Name()
	}
	if canonical == name {
		return typ
	}
	return nil
}

func (o *nodeRoot) AllEnums() []Enum {
	return cached(&o.node, cacheAllEnums, func() []Enum {
		result := o.Enums()
		for _, model := range o.AllModels() {
			result = append(result, model.Enums()...)
		}
		return result
	})
}

func (o *nodeRoot) Enum(name string) Enum {
	return o.enumsByName[name]
}

func (o *nodeRoot) EnumItem(name string) EnumItem {
	if item, ok := o.nodesByPath[name].(*node); ok && item.kind == KindEnumItem {
		return item
	}
	// Only a short enum alias can resolve an item missing from the path index.
	separator := strings.LastIndexByte(name, '.')
	if separator < 0 {
		return nil
	}
	alias := name[:separator]
	enum := o.Enum(alias)
	if enum == nil || enum.Path() == alias {
		return nil
	}
	return enum.Item(name[separator+1:])
}

func (o *nodeRoot) AllModels() []Model {
	return cached(&o.node, cacheAllModels, func() []Model {
		var result []Model
		var visit func([]Model)
		visit = func(models []Model) {
			for _, model := range models {
				result = append(result, model)
				visit(model.Models())
			}
		}
		visit(o.Models())
		return result
	})
}

func (o *nodeRoot) ModelByType(typ reflect.Type) Model {
	if model := o.modelByGoType[typ]; model != nil {
		return model
	}
	return nil
}

func (o *nodeRoot) Model(name string) Model {
	if model := o.Type(name); model != nil && model.Kind() == KindModel {
		return model.(Model)
	}
	return nil
}

func (o *nodeRoot) Sources() []Source {
	return cached(&o.node, cacheSources, func() []Source {
		result := o.declaredSources()
		if len(o.AllEnums()) == 0 {
			return result
		}
		for _, source := range result {
			if source.Conn() == "mem:" {
				return result
			}
		}
		return append(result, o.memorySource())
	})
}

func (o *nodeRoot) DefaultSource() Source {
	sources := o.declaredSources()
	if len(sources) == 0 {
		return nil
	}
	return sources[0]
}

func (o *nodeRoot) declaredSources() []Source {
	return cached(&o.node, cacheDeclaredSources, func() []Source {
		return declarations[Source](&o.node, "sources")
	})
}

func (o *nodeRoot) memorySource() Source {
	return cached(&o.node, cacheMemorySource, func() Source {
		names := make(map[string]bool)
		for _, source := range o.declaredSources() {
			names[source.Name()] = true
		}
		name := "mem"
		for names[name] {
			name = "enum_" + name
		}
		return o.newChild(js.Object{"name": name, "conn": "mem:"}, "sources")
	})
}

func (o *nodeRoot) Lookup(path string) Node {
	if node := o.nodesByPath[path]; node != nil {
		return node
	}
	return o.attrsByPath[path]
}

func (o *nodeRoot) Attr(name string) Attribute {
	if attr := o.attrsByPath[name]; attr != nil {
		return attr
	}
	owner, fields, _ := strings.Cut(name, ".")
	for {
		field, rest, more := strings.Cut(fields, ".")
		if !more {
			return nil
		}
		path := owner + "." + field
		target := o.referencePaths[path]
		if model := o.nodesByPath[path]; model != nil && model.Kind() == KindModel {
			// Start a reference chain at any qualified model path or set alias.
			target = model.Path()
		}
		if target == "" {
			return nil
		}
		if attr := o.attrsByPath[target+"."+rest]; attr != nil {
			return attr
		}
		owner, fields = target, rest
	}
}

func (o *nodeRoot) buildLookup() {
	o.nodesByPath = make(map[string]Node)
	o.attrsByPath = make(map[string]Attribute)
	o.typesByName = indexTypesByName(o.Types())
	o.enumsByName = indexTypesByName(o.AllEnums())

	// Building model children can resolve index attributes and their types.
	for _, model := range o.AllModels() {
		for _, attr := range model.Attrs() {
			o.attrsByPath[attr.Path()] = attr
		}
	}

	var visit func(Node)
	visit = func(current Node) {
		path := current.Path()
		if current.Kind() == KindAttr && current.Parent().Kind() == KindEnum {
			// Items take precedence over built-in enum fields in generic lookup.
			o.attrsByPath[path] = current.(Attribute)
			return
		}
		// A type can share a path with an attribute. Typed lookups distinguish them.
		isType := current.Kind() == KindEnum || current.Kind() == KindModel
		if previous := o.nodesByPath[path]; previous != nil && !(isType && o.attrsByPath[path] == previous) {
			panic(fmt.Errorf("duplicate metadata path %q", path))
		}
		o.nodesByPath[path] = current
		for _, child := range current.Children() {
			visit(child)
		}
	}
	visit(o)
	for _, model := range o.AllModels() {
		name := model.Set().Path()
		if previous := o.nodesByPath[name]; previous != nil && previous != model {
			if previous.Kind() == KindModel && previous.(Model).Set().Path() == name {
				panic(fmt.Errorf("duplicate set name %q", name))
			}
			// A submodel's set alias also names the enclosing model's set attribute.
			if previous.Kind() != KindSet || previous.Parent() != model.Parent() || previous.(Attribute).Type().Model != model {
				panic(fmt.Errorf("set name %q conflicts with metadata path %q", name, previous.Path()))
			}
		}
		o.nodesByPath[name] = model
	}
}

func indexTypesByName[T Node](types []T) map[string]T {
	byName := make(map[string]T, len(types))
	for _, typ := range types {
		name := typ.Name()
		if _, exists := byName[name]; !exists {
			byName[name] = typ
		}
	}
	// Exact paths and primitive names take precedence over short aliases.
	for _, typ := range types {
		byName[typ.Path()] = typ
		if typ.Kind() == KindType {
			byName[typ.Name()] = typ
		}
	}
	return byName
}

func (o *nodeRoot) indexReferencePaths() {
	o.referencePaths = make(map[string]string)
	for path, attr := range o.attrsByPath {
		typ := attr.Type()
		if !typ.IsRef() {
			continue
		}
		o.referencePaths[path] = typ.Node.Path()
		if typ.IsModel() {
			alias := attr.Parent().Path() + "." + typ.Model.Name()
			if o.attrsByPath[alias] == nil {
				o.referencePaths[alias] = typ.Node.Path()
			}
		}
	}
}

// warm completes the graph before checking relationships. Forward and cyclic
// model references therefore share the same nodes without recursive parsing.
func (o *nodeRoot) warm() {
	o.buildLookup()
	o.validateStructure()
	o.warmCache()
	var visit func(*node)
	visit = func(current *node) {
		current.validateStructure()
		current.warmCache()
		current.validate()
		for _, child := range current.Children() {
			visit(child.(*node))
		}
	}
	for _, child := range o.Children() {
		visit(child.(*node))
	}
	o.indexReferencePaths()
}

func (o *nodeRoot) warmCache() {
	o.Children()
	o.Types()
}

func (o *nodeRoot) validateStructure() {
	for _, key := range []string{"types", "kind"} {
		if o.raw.Has(key) {
			panic(fmt.Errorf("root.%s is unsupported; use the models/sources format", key))
		}
	}
	validateBindingNames(o.Domains(), "")
	validateBindingNames(o.Sources(), "")
	validateBindingNames(o.AllModels(), "")

	// Root enums and models with local enums share the top level of Enums.
	enumFields := appendNodes(nil, o.Enums())
	for _, model := range o.AllModels() {
		validateBindingNames(model.Attrs(), "Model")
		validateBindingNames(model.Predefined(), "Model")
		local := model.Enums()
		if len(local) > 0 {
			enumFields = append(enumFields, model)
			validateBindingNames(local, "")
		}
	}
	validateBindingNames(enumFields, "")
	for _, enum := range o.AllEnums() {
		validateBindingNames(enum.Items(), "Enum")
	}
}

func validateBindingNames[T Node](nodes []T, embedded string) {
	if len(nodes) < 2 {
		return
	}
	seen := make(map[string]string, len(nodes))
	for _, node := range nodes {
		name := node.Name()
		if node.Kind() == KindModel {
			name = node.Path()
		}
		field := binding.FieldName(name, embedded)
		if previous, ok := seen[field]; ok {
			panic(fmt.Errorf("%q and %q both map to Go field %q", previous, node.Path(), field))
		}
		seen[field] = node.Path()
	}
}
