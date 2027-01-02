// Package binding shares metadata field naming rules between Bind and modelgen.
package binding

import (
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GoName converts a metadata identifier or qualified path to a Go identifier.
func GoName(name string) string {
	name = strings.ReplaceAll(name, ".", "_")
	var result strings.Builder
	for part := range strings.SplitSeq(name, "_") {
		if part == "" {
			continue
		}
		switch part {
		case "api", "btc", "css", "gbp", "eur", "html", "http", "https", "id", "ip", "json", "mdd", "sql", "ui", "uid", "url", "usd", "uuid", "xml":
			result.WriteString(strings.ToUpper(part))
		default:
			first, size := utf8.DecodeRuneInString(part)
			result.WriteRune(unicode.ToUpper(first))
			result.WriteString(part[size:])
		}
	}
	return result.String()
}

// FieldName returns the exported field name used in a metadata binding.
// The embedded interface occupies its own field name.
func FieldName(local, embedded string) string {
	name := GoName(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, local))
	if !token.IsExported(name) {
		name = "X" + name
	}
	if name == embedded {
		name += "_"
	}
	return name
}

// Name provides a fallback for manually declared fields such as Id for id.
func Name(name string) string {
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
