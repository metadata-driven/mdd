package meta

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/goldic/js"
	"gopkg.in/yaml.v2"
)

// CurrentFormatVersion is the MDD format used when the document omits mdd.
const CurrentFormatVersion = "1.0"

var currentMajorVersion = formatMajor(CurrentFormatVersion)

// ParseYAML validates the document, including Go field names in each binding
// scope, and warms all metadata accessors.
func ParseYAML(data []byte) (config Config, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", r)
			}
		}
	}()

	var value any
	if err = yaml.UnmarshalStrict(data, &value); err != nil {
		return nil, fmt.Errorf("parse metadata YAML: %w", err)
	}
	raw := stringMap(value, "root")
	if raw.Has("version") {
		return nil, fmt.Errorf("root.version is unsupported (rename it to mdd)")
	}
	revision, err := parseHeader(raw, data)
	if err != nil {
		return nil, fmt.Errorf("parse metadata YAML: %w", err)
	}
	if raw.Has("project") {
		return nil, fmt.Errorf("root.project is unsupported (move its fields to the document root)")
	}

	config = newRootNode(raw, revision)
	return
}

// MustParseYAML parses metadata or panics if it is invalid.
func MustParseYAML(data []byte) Config {
	config, err := ParseYAML(data)
	if err != nil {
		panic(err)
	}
	return config
}

// normalize only converts YAML containers; it never rewrites metadata values.
func normalize(value any) any {
	switch value := value.(type) {
	case map[any]any:
		result := make(js.Object, len(value))
		for key, item := range value {
			name, ok := key.(string)
			if !ok {
				panic(fmt.Errorf("metadata mapping keys must be strings"))
			}
			result[name] = normalize(item)
		}
		return result
	case []any:
		for i, item := range value {
			value[i] = normalize(item)
		}
	}
	return value
}

func stringMap(value any, location string) js.Object {
	result, ok := normalize(value).(js.Object)
	if !ok {
		panic(fmt.Errorf("%s must be an object", location))
	}
	return result
}

func optionalMap(parent js.Object, key, location string) js.Object {
	if parent[key] == nil {
		return nil
	}
	return stringMap(parent[key], location)
}

func objectList(parent js.Object, key, location string) []js.Object {
	if parent[key] == nil {
		return nil
	}
	list, ok := parent[key].([]any)
	if !ok {
		panic(fmt.Errorf("%s must be a list", location))
	}
	result := make([]js.Object, len(list))
	for i, item := range list {
		result[i] = stringMap(item, fmt.Sprintf("%s[%d]", location, i))
	}
	return result
}

func optionalString(parent js.Object, key, location string) string {
	if parent[key] == nil {
		return ""
	}
	return scalarString(parent[key], location)
}

func optionalBool(parent js.Object, key, location string) bool {
	value, exists := parent[key]
	if !exists {
		return false
	}
	result, ok := value.(bool)
	if !ok {
		panic(fmt.Errorf("%s must be a boolean", location))
	}
	return result
}

func scalarString(value any, location string) string {
	result, ok := value.(string)
	if !ok {
		panic(fmt.Errorf("%s must be a string", location))
	}
	return result
}

func parseIndexType(value any, location string) IndexType {
	indexType := IndexType(scalarString(value, location))
	switch indexType {
	case IndexTypeRegular, IndexTypeUnique, IndexTypeFulltext:
		return indexType
	default:
		panic(fmt.Errorf("%s has unknown index type %q", location, indexType))
	}
}

func stringList(value any, location string) []string {
	if value == nil {
		return nil
	}
	values, ok := value.([]any)
	if !ok {
		panic(fmt.Errorf("%s must be a list of strings", location))
	}
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = scalarString(value, fmt.Sprintf("%s[%d]", location, i))
		if result[i] == "" {
			panic(fmt.Errorf("%s[%d] must not be empty", location, i))
		}
	}
	return result
}

func parseHeader(raw js.Object, data []byte) (Revision, error) {
	if !raw.Has("mdd") {
		raw["mdd"] = CurrentFormatVersion
	} else if _, ok := raw["mdd"].(string); !ok {
		// Read numeric scalars as text so that 1.10 and 1.1 stay distinct.
		var header struct {
			MDD string `yaml:"mdd"`
		}
		if err := yaml.Unmarshal(data, &header); err != nil {
			return Revision{}, err
		}
		raw["mdd"] = header.MDD
	}
	version := raw.GetStr("mdd")
	if formatMajor(version) != currentMajorVersion {
		return Revision{}, fmt.Errorf("unsupported MDD format %s: this parser supports %d.x", version, currentMajorVersion)
	}

	if !raw.Has("revision") {
		raw["revision"] = "1.0.0"
	}
	revision, err := ParseRevision(scalarString(raw["revision"], "root.revision"))
	if err != nil {
		return Revision{}, fmt.Errorf("root.revision: %w", err)
	}
	return revision, nil
}

func formatMajor(value string) uint64 {
	left, right, _ := strings.Cut(value, ".")
	major, majorErr := strconv.ParseUint(left, 10, 64)
	_, minorErr := strconv.ParseUint(right, 10, 64)
	if majorErr != nil || minorErr != nil {
		panic(fmt.Errorf("root.mdd must be in major.minor format"))
	}
	return major
}
