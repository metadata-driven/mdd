package mdd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"

	"github.com/goldic/xtpl"
	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

// Template is a compiled expression that can be evaluated against a value.
type Template interface {
	Execute(io.Writer, any) error
}

// TemplateParser compiles a template expression.
type TemplateParser func(string) (Template, error)

// TemplateEngine holds the parsers used when an application opens.
var TemplateEngine = struct {
	Text  TemplateParser
	Query TemplateParser
}{
	Text: func(expr string) (Template, error) {
		return xtpl.ParseTemplate(expr, "{{", "}}", nil)
	},
	Query: func(expr string) (Template, error) {
		return xtpl.ParseTemplate(expr, "{{", "}}", marshalQueryValue)
	},
}

func marshalQueryValue(value any) io.Reader {
	data := must(json.Marshal(queryValue(value, nil)))
	return bytes.NewReader(data)
}

// Bind references independently of their public JSON representation.
func queryValue(value any, parents []reflect.Value) any {
	if xtpl.IsNil(value) {
		return nil
	}
	if set, ok := value.(interface{ objectSet() *ObjectSet }); ok {
		value = set.objectSet()
	}
	switch v := value.(type) {
	case interface {
		objectValue
		ID() int64
	}:
		return v.ID()
	case EnumItem:
		if v.Kind() == meta.KindEnumItem {
			return v.Path()
		}
		return value
	case *ObjectSet:
		ids := v.IDs()
		if ids == nil {
			return []int64{}
		}
		return ids
	case json.Marshaler:
		return value
	}

	items := reflect.ValueOf(value)
	if items.Kind() != reflect.Array && items.Kind() != reflect.Slice {
		return value
	}
	elem := items.Type().Elem()
	switch elem.Kind() {
	case reflect.Interface, reflect.Array, reflect.Slice:
		// A nested list can refer back to itself before json.Marshal sees it.
		if items.Kind() == reflect.Slice {
			for _, parent := range parents {
				if parent.Pointer() == items.Pointer() && parent.Len() == items.Len() {
					panic(fmt.Errorf("mdd: cyclic query value of type %T", value))
				}
			}
			parents = append(parents, items)
		}
	default:
		if !elem.Implements(reflect.TypeFor[objectValue]()) && !elem.Implements(reflect.TypeFor[EnumItem]()) {
			return value
		}
	}
	values := make([]any, items.Len())
	for i := range values {
		values[i] = queryValue(items.Index(i).Interface(), parents)
	}
	return values
}

type templateCache struct {
	parser TemplateParser
	values sync.Map
}

func (c *templateCache) parse(expr string) (Template, error) {
	if value, ok := c.values.Load(expr); ok {
		return value.(Template), nil
	}
	template, err := parseTemplate(c.parser, expr)
	if err != nil {
		return nil, err
	}
	value, _ := c.values.LoadOrStore(expr, template)
	return value.(Template), nil
}

func parseTemplate(parser TemplateParser, expr string) (Template, error) {
	if parser == nil {
		return nil, fmt.Errorf("template parser is nil")
	}
	template, err := parser(expr)
	if err != nil {
		return nil, err
	}
	if template == nil {
		return nil, fmt.Errorf("template parser returned nil")
	}
	return template, nil
}

func (s *schema) warmTemplates() error {
	textParser := TemplateEngine.Text
	text := make(map[string]Template)
	compileText := func(expression string) (Template, error) {
		if template := text[expression]; template != nil {
			return template, nil
		}
		template, err := parseTemplate(textParser, expression)
		if err != nil {
			return nil, err
		}
		text[expression] = template
		return template, nil
	}
	query := &templateCache{parser: TemplateEngine.Query}
	for _, model := range s.config.AllModels() {
		table := s.tables[model.Path()]
		toTitleExpr := model.ToTitle()
		if toTitleExpr == "" {
			toTitleExpr = "{{UID}}"
			if table.hasAttr("title", driver.TypeString) {
				toTitleExpr = "{{title}}"
			} else if table.hasAttr("name", driver.TypeString) {
				toTitleExpr = "{{name}}"
			}
		}
		for _, field := range []struct {
			name  string
			value string
			dst   *Template
		}{
			{"to_title", toTitleExpr, &table.title},
			{"to_description", model.ToDescription(), &table.description},
			{"to_icon", model.ToIcon(), &table.icon},
		} {
			if field.value == "" {
				continue
			}
			template, err := compileText(field.value)
			if err != nil {
				return fmt.Errorf("%s.%s: parse template: %w", model.Path(), field.name, err)
			}
			*field.dst = template
		}
		for _, attr := range model.Attrs() {
			if expression := attr.Unit(); strings.TrimSpace(expression) != "" {
				template, err := compileText(expression)
				if err != nil {
					return fmt.Errorf("%s.unit: parse template: %w", attr.Path(), err)
				}
				table.Attrs[attr.Name()].unit = template
			}
			for _, field := range []struct{ name, value string }{
				{"query", attr.Query()},
				{"lookup", attr.LookupQuery()},
			} {
				if field.value == "" {
					continue
				}
				if _, err := query.parse(field.value); err != nil {
					return fmt.Errorf("%s.%s: parse template: %w", attr.Path(), field.name, err)
				}
			}
		}
	}
	s.queryTemplates = query
	return nil
}
