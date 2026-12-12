package meta

import (
	"fmt"
	"reflect"
	"strings"
	"unicode"
)

var (
	bindConfigType    = reflect.TypeFor[Config]()
	bindDomainType    = reflect.TypeFor[Domain]()
	bindSourceType    = reflect.TypeFor[Source]()
	bindModelType     = reflect.TypeFor[Model]()
	bindEnumType      = reflect.TypeFor[Enum]()
	bindEnumItemType  = reflect.TypeFor[EnumItem]()
	bindAttributeType = reflect.TypeFor[Attribute]()
	bindItemType      = reflect.TypeFor[Item]()
)

// Bind fills fields of type Config, Domain, Source, Model, Enum, EnumItem,
// Attribute, or Item with nodes from cfg. Named fields extend the enclosing path,
// and embedded metadata interfaces use it directly. Nested structs group fields
// under a path. They can embed any of the metadata interfaces for that path.
// EnumItem and Item fields under an embedded Attribute use its enum when the
// struct has no embedded Enum. Bind panics if T is not a struct or if any
// field cannot be bound.
//
// A named field such as LastSeen binds to last_seen by default. An mdd struct
// tag overrides its local name or gives a dotted path from the root.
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
	var hasEnum bool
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
		case bindAttributeType:
			attribute = node.(Attribute)
		case bindEnumType:
			hasEnum = true
		}
	}
	if hasEnum {
		attribute = nil
	}

	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		if field.Anonymous && field.Type.Kind() == reflect.Interface {
			continue
		}
		if err := bindField(value.Field(i), field, cfg, path, prefix+field.Name, attribute); err != nil {
			return err
		}
	}
	return nil
}

func bindField(value reflect.Value, field reflect.StructField, cfg Config, parentPath, fieldPath string, attribute Attribute) error {
	path, tagged := field.Tag.Lookup("mdd")
	if !tagged {
		path = bindingName(field.Name)
	} else if path == "" {
		return fmt.Errorf("meta: bind %s: empty mdd tag", fieldPath)
	}
	qualified := strings.Contains(path, ".")
	if attribute != nil && (field.Type == bindEnumItemType || field.Type == bindItemType) {
		enum := attribute.Enum()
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
	case bindItemType:
		if item, ok := cfg.Lookup(path).(Item); ok && item.Kind() == KindItem {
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

func bindingName(name string) string {
	letters := []rune(name)
	var result strings.Builder
	for i, letter := range letters {
		if i > 0 && unicode.IsUpper(letter) {
			previous := letters[i-1]
			endOfInitialism := unicode.IsUpper(previous) && i+1 < len(letters) && unicode.IsLower(letters[i+1])
			if endOfInitialism || unicode.IsLower(previous) || unicode.IsDigit(previous) {
				result.WriteByte('_')
			}
		}
		result.WriteRune(unicode.ToLower(letter))
	}
	return result.String()
}
