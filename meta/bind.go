package meta

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/metadata-driven/mdd/internal/binding"
)

var (
	bindConfigType         = reflect.TypeFor[Config]()
	bindDomainType         = reflect.TypeFor[Domain]()
	bindSourceType         = reflect.TypeFor[Source]()
	bindModelType          = reflect.TypeFor[Model]()
	bindEnumType           = reflect.TypeFor[Enum]()
	bindEnumItemType       = reflect.TypeFor[EnumItem]()
	bindAttributeType      = reflect.TypeFor[Attribute]()
	bindPredefinedItemType = reflect.TypeFor[PredefinedItem]()
)

// Bind fills fields of type Config, Domain, Source, Model, Enum, EnumItem,
// Attribute, or PredefinedItem with nodes from cfg. Named fields extend the
// enclosing path, and embedded metadata interfaces use it directly. Nested
// structs group fields under a path and can embed its metadata interfaces.
// EnumItem fields under an embedded Attribute use its enum when the struct
// has no embedded Enum. Bind panics if T is not a struct or if any field
// cannot be bound.
//
// Bind matches fields using the same Go names as modelgen. For example,
// LastSeen matches last_seen, CapUSD matches capUSD, and a top-level
// OrderLine field of type Model binds to order.line. An mdd struct tag
// selects a local name or a dotted path from the root.
// A top-level Main field of type Domain binds to domains.main, while a Main
// field of type Source binds to sources.main.
func Bind[T any](cfg Config) T {
	var result T
	if err := bindConfig(cfg, &result); err != nil {
		panic(err)
	}
	return result
}

func (o *nodeRoot) Bind(dst ...any) Config {
	if err := bindConfig(o, dst...); err != nil {
		panic(err)
	}
	return o
}

func bindConfig(cfg Config, dst ...any) error {
	config := reflect.ValueOf(cfg)
	if !config.IsValid() || (config.Kind() == reflect.Pointer && config.IsNil()) {
		return fmt.Errorf("meta: bind: nil configuration")
	}
	results := make([]reflect.Value, len(dst))
	for i, target := range dst {
		ptr := reflect.ValueOf(target)
		if ptr.Kind() != reflect.Pointer || ptr.IsNil() || ptr.Elem().Kind() != reflect.Struct {
			return fmt.Errorf("meta: bind argument %d: expected a non-nil pointer to a struct, got %T", i+1, target)
		}
		results[i] = reflect.New(ptr.Elem().Type()).Elem()
		if err := bindFields(results[i], cfg, "", ""); err != nil {
			return err
		}
	}
	for i, target := range dst {
		reflect.ValueOf(target).Elem().Set(results[i])
	}
	return nil
}

func bindFields(value reflect.Value, cfg Config, path, prefix string) error {
	var attribute Attribute
	var embedded string
	// Resolve embedded nodes before children so enum item lookup is independent of field order.
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if !field.IsExported() {
			return fmt.Errorf("meta: bind %s%s: field must be exported", prefix, field.Name)
		}
		if !field.Anonymous || field.Type.Kind() != reflect.Interface {
			continue
		}
		node, err := bindingNode(cfg, field.Type, path)
		if err != nil {
			return fmt.Errorf("meta: bind %s%s: %w", prefix, field.Name, err)
		}
		value.Field(i).Set(reflect.ValueOf(node))
		switch field.Type {
		case bindModelType, bindEnumType:
			embedded = field.Type.Name()
		case bindAttributeType:
			attribute = node.(Attribute)
		}
	}
	if embedded == "Enum" {
		attribute = nil
	}

	names := bindingNames(cfg, path, embedded, attribute)
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if field.Anonymous && field.Type.Kind() == reflect.Interface {
			continue
		}
		if err := bindField(value.Field(i), field, cfg, path, prefix+field.Name, attribute, names); err != nil {
			return err
		}
	}
	return nil
}

type bindingKey struct {
	name string
	typ  reflect.Type
}

// Index one struct at a time. A model attribute and an enum can share a path,
// and a source and a domain can have the same local name.
func bindingNames(cfg Config, path, embedded string, attribute Attribute) map[bindingKey]string {
	names := make(map[bindingKey]string)
	add := func(node Node, typ reflect.Type) {
		name := node.Name()
		if path == "" && node.Kind() == KindModel {
			name = node.Path()
		}
		key := bindingKey{binding.FieldName(name, embedded), typ}
		if prev, ok := names[key]; ok && prev != name {
			names[key] = ""
			return
		}
		names[key] = name
	}
	var parent Node = cfg
	if path != "" {
		parent = cfg.Lookup(path)
	}
	if attribute != nil {
		parent = attribute.Type().Enum
	}
	switch path {
	case "":
		// Generated model and enum groups use the full model path at the root.
		for _, model := range cfg.AllModels() {
			if model.Parent() != cfg {
				add(model, bindModelType)
				add(model, nil)
			}
		}
	case "sources":
		for _, source := range cfg.Sources() {
			add(source, bindSourceType)
		}
	case "domains":
		for _, domain := range cfg.Domains() {
			add(domain, bindDomainType)
		}
	}
	if parent == nil {
		return names
	}
	for _, node := range parent.Children() {
		switch node.Kind() {
		case KindModel:
			add(node, bindModelType)
		case KindEnum:
			add(node, bindEnumType)
		case KindDomain:
			add(node, bindDomainType)
		case KindSource:
			add(node, bindSourceType)
		case KindAttr, KindSet:
			add(node, bindAttributeType)
		case KindPredefinedItem:
			add(node, bindPredefinedItemType)
		case KindEnumItem:
			add(node, bindEnumItemType)
		default:
			continue
		}
		if node.Kind() != KindDomain && node.Kind() != KindSource {
			add(node, nil)
		}
	}
	return names
}

func bindingType(typ reflect.Type) reflect.Type {
	if typ.Kind() != reflect.Struct {
		return typ
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Anonymous && field.Type.Kind() == reflect.Interface {
			return field.Type
		}
	}
	return nil
}

func bindField(value reflect.Value, field reflect.StructField, cfg Config, parentPath, fieldPath string, attribute Attribute, names map[bindingKey]string) error {
	path, tagged := field.Tag.Lookup("mdd")
	if !tagged {
		var ok bool
		path, ok = names[bindingKey{field.Name, bindingType(field.Type)}]
		if !ok {
			path = binding.Name(field.Name)
		} else if path == "" {
			return fmt.Errorf("meta: bind %s: ambiguous field name, specify an mdd tag", fieldPath)
		}
	} else if path == "" {
		return fmt.Errorf("meta: bind %s: empty mdd tag", fieldPath)
	}
	qualified := strings.Contains(path, ".")
	if attribute != nil && field.Type == bindEnumItemType {
		enum := attribute.Type().Enum
		if enum == nil {
			return fmt.Errorf("meta: bind %s: attribute %q has no enum", fieldPath, attribute.Path())
		}
		if qualified && !strings.HasPrefix(path, enum.Path()+".") {
			return fmt.Errorf("meta: bind %s: item %q must belong to enum %q", fieldPath, path, enum.Path())
		}
		parentPath = enum.Path()
	}
	if parentPath != "" && !qualified {
		path = parentPath + "." + path
	}
	if field.Type.Kind() == reflect.Struct {
		return bindFields(value, cfg, path, fieldPath+".")
	}
	node, err := bindingNode(cfg, field.Type, path)
	if err != nil {
		return fmt.Errorf("meta: bind %s: %w", fieldPath, err)
	}
	value.Set(reflect.ValueOf(node))
	return nil
}

func bindingNode(cfg Config, typ reflect.Type, path string) (Node, error) {
	var node Node
	switch typ {
	case bindConfigType:
		if path == "" || path == cfg.Path() {
			return cfg, nil
		}
	case bindDomainType:
		if !strings.Contains(path, ".") {
			path = "domains." + path
		}
		if domain := cfg.Lookup(path); domain != nil && domain.Kind() == KindDomain {
			node = domain
		}
	case bindSourceType:
		if !strings.Contains(path, ".") {
			path = "sources." + path
		}
		if source, ok := cfg.Lookup(path).(Source); ok && source.Kind() == KindSource {
			node = source
		}
	case bindModelType:
		node = cfg.Model(path)
	case bindEnumType:
		node = cfg.Enum(path)
	case bindEnumItemType:
		node = cfg.EnumItem(path)
	case bindAttributeType:
		node = cfg.Attr(path)
	case bindPredefinedItemType:
		if item, ok := cfg.Lookup(path).(PredefinedItem); ok && item.Kind() == KindPredefinedItem {
			node = item
		}
	default:
		return nil, fmt.Errorf("unsupported field type %v", typ)
	}
	if node == nil || node.Path() != path {
		return nil, fmt.Errorf("%s %q not found", strings.ToLower(typ.Name()), path)
	}
	return node, nil
}
