package meta

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	datetimeLayouts = []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
	}
)

func validationAttributeValue(attr Attribute, value any, location string) {
	typeInfo := attr.Type()
	if typeInfo.Set {
		panic(fmt.Errorf("%s: a set attribute cannot have a predefined value", location))
	}
	if value == nil {
		return
	}
	if typeInfo.Collection {
		list := reflect.ValueOf(value)
		if list.Kind() != reflect.Slice && list.Kind() != reflect.Array {
			panic(fmt.Errorf("%s must be a list", location))
		}
		for i := range list.Len() {
			validationSingleValue(typeInfo, list.Index(i).Interface(), fmt.Sprintf("%s[%d]", location, i))
		}
		return
	}
	validationSingleValue(typeInfo, value, location)
}

func validationSingleValue(typeInfo TypeInfo, value any, location string) {
	if value == nil {
		return
	}
	if typeInfo.IsRef() {
		if _, err := typeInfo.ResolveItemID(value); err != nil {
			panic(fmt.Errorf("%s: %w", location, err))
		}
		return
	}
	validationScalarValue(typeInfo, value, location)
}

// ResolveItemID resolves one reference in default_value or predefined item data.
// Names are local to the attribute's target type. Model references also accept numeric IDs.
func (t TypeInfo) ResolveItemID(value any) (uint64, error) {
	name, named := value.(string)
	if named && strings.Contains(name, ".") {
		return 0, fmt.Errorf("expected a local item name without a type prefix, got %q", name)
	}
	switch {
	case t.IsEnum():
		if named {
			if item := t.Enum.Item(name); item != nil {
				return item.ID(), nil
			}
		}
		return 0, fmt.Errorf("%v is not an item of enum %q", value, t.Enum.Path())
	case t.IsModel():
		if named {
			item := t.Model.Lookup(t.Model.Path() + "." + name)
			if item != nil && item.Kind() == KindPredefinedItem {
				return item.(PredefinedItem).ID(), nil
			}
			return 0, fmt.Errorf("unknown predefined item %q in model %q", name, t.Model.Path())
		}
		if validationInteger(value, false) {
			return reflect.ValueOf(value).Convert(reflect.TypeFor[uint64]()).Uint(), nil
		}
		return 0, fmt.Errorf("expected a predefined item name or numeric ID for model %q, got %v", t.Model.Path(), value)
	default:
		return 0, fmt.Errorf("type %q does not reference items", t)
	}
}

func validationScalarValue(typeInfo TypeInfo, value any, location string) {
	target := typeInfo.Primitive
	if target == nil {
		panic(fmt.Errorf("%s: value has no scalar storage type", location))
	}
	valid := false
	switch target.Name() {
	case TypeBool:
		_, valid = value.(bool)
	case TypeID:
		valid = validationInteger(value, false)
	case TypeInt:
		valid = validationInteger(value, true)
	case TypeNumber:
		var number string
		number, valid = validationNumber(value)
		precision, scale := typeInfo.Precision, typeInfo.Scale
		if valid && precision > 0 {
			parts := strings.SplitN(strings.TrimPrefix(number, "-"), ".", 2)
			whole := strings.TrimLeft(parts[0], "0")
			fraction := ""
			if len(parts) == 2 {
				fraction = strings.TrimRight(parts[1], "0")
			}
			valid = len(whole) <= precision-scale && len(fraction) <= scale
		}
	case TypeString:
		var str string
		str, valid = value.(string)
		if valid && typeInfo.Length > 0 {
			valid = utf8.RuneCountInString(str) <= typeInfo.Length
		}
	case TypeBinary, TypeFile:
		switch v := value.(type) {
		case string:
			valid = target.Name() != TypeBinary || typeInfo.Length == 0 || len(v) <= typeInfo.Length
		case []byte:
			valid = target.Name() != TypeBinary || typeInfo.Length == 0 || len(v) <= typeInfo.Length
		}
	case TypeJSON:
		valid = validationJSON(value)
	case TypeDatetime:
		if _, valid = value.(time.Time); !valid {
			if str, ok := value.(string); ok {
				for _, layout := range datetimeLayouts {
					if _, err := time.Parse(layout, str); err == nil {
						valid = true
						break
					}
				}
			}
		}
	}
	if !valid {
		panic(fmt.Errorf("%s: value %v is incompatible with type %q", location, value, typeInfo))
	}
}

func validationJSON(value any) bool {
	if value == nil {
		return true
	}
	if _, valid := validationNumber(value); valid {
		return true
	}
	current := reflect.ValueOf(value)
	switch current.Kind() {
	case reflect.Bool, reflect.String:
		return true
	case reflect.Interface:
		return current.IsNil() || validationJSON(current.Elem().Interface())
	case reflect.Slice, reflect.Array:
		for i := range current.Len() {
			if !validationJSON(current.Index(i).Interface()) {
				return false
			}
		}
		return true
	case reflect.Map:
		if current.Type().Key().Kind() != reflect.String {
			return false
		}
		iterator := current.MapRange()
		for iterator.Next() {
			if !validationJSON(iterator.Value().Interface()) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func validationInteger(value any, signed bool) bool {
	number := reflect.ValueOf(value)
	switch number.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return signed || number.Int() >= 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if signed {
			return number.Uint() <= math.MaxInt64
		}
		return true
	default:
		return false
	}
}

func validationNumber(value any) (string, bool) {
	number := reflect.ValueOf(value)
	switch number.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(number.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(number.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		value := number.Float()
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return "", false
		}
		return strconv.FormatFloat(value, 'f', -1, number.Type().Bits()), true
	default:
		return "", false
	}
}
