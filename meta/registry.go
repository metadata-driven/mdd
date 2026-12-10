package meta

import (
	"fmt"
	"reflect"
)

func (o *nodeRoot) TypeByName(name string) Node {
	return o.typesByName[name]
}

func (o *nodeRoot) ModelByName(name string) Model {
	if model := o.TypeByName(name); model != nil && model.Kind() == KindModel {
		return model.(Model)
	}
	return nil
}

func (o *nodeRoot) EnumByName(name string) Enum {
	return o.enumsByName[name]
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
		if !typ.IsReference() {
			continue
		}
		o.referencePaths[path] = typ.Target.Path()
		if typ.Target.Kind() == KindModel {
			alias := attr.Parent().Path() + "." + typ.Target.Name()
			if o.attrsByPath[alias] == nil {
				o.referencePaths[alias] = typ.Target.Path()
			}
		}
	}
}

func (o *nodeRoot) typeByReference(name string) Node {
	typ := o.TypeByName(name)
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

func (o *node) Register(typ reflect.Type) struct{} {
	if o.kind != KindModel && o.kind != KindEnum {
		panic(fmt.Errorf("meta: %q is not a model or enum", o.path))
	}
	if typ == nil || typ.Kind() != reflect.Struct {
		panic(fmt.Errorf("meta: %q requires a Go struct type", o.path))
	}
	if o.modelType == typ {
		return struct{}{}
	}
	if o.modelType != nil {
		panic(fmt.Errorf("meta: %q already registered as %v", o.path, o.modelType))
	}
	registry := o.root.modelByGoType
	if previous, found := registry[typ]; found {
		if o.kind == KindEnum || previous != nil && previous.kind == KindEnum {
			if previous == nil {
				panic(fmt.Errorf("meta: Go type %v is already registered by multiple models", typ))
			}
			panic(fmt.Errorf("meta: Go type %v already registered as %s", typ, previous.path))
		}
		// Regular models can share a Go type. Lookup by Go type is ambiguous.
		registry[typ] = nil
	} else {
		registry[typ] = o
	}
	o.modelType = typ
	return struct{}{}
}

func (o *node) ModelType() reflect.Type { return o.modelType }

func (o *nodeRoot) ModelByType(typ reflect.Type) Model {
	if model := o.modelByGoType[typ]; model != nil && model.kind == KindModel {
		return model
	}
	return nil
}

func (o *nodeRoot) EnumByType(typ reflect.Type) Enum {
	if enum := o.modelByGoType[typ]; enum != nil && enum.kind == KindEnum {
		return enum
	}
	return nil
}
