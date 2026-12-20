package postgres

import (
	"fmt"
	"iter"
	"strconv"
	"strings"
)

type params []any

func (p *params) add(value any) string {
	// database/sql rejects unsigned integers with the high bit set.
	if id, ok := value.(uint64); ok {
		value = strconv.FormatUint(id, 10)
	}
	*p = append(*p, value)
	return "$" + strconv.Itoa(len(*p))
}

// bind numbers placeholders within each native expression independently.
// PostgreSQL's numbered parameters take precedence over question marks, which
// can also be JSONB operators.
func (p *params) bind(text string, args []any) (string, error) {
	type marker struct{ start, end, n int }
	var numbered, questions []marker
	for pos, token := range sqlTokens(text) {
		switch token[0] {
		case '$':
			n, err := strconv.Atoi(token[1:])
			if err != nil || n < 1 || n > len(args) {
				return "", fmt.Errorf("postgres: invalid parameter %s", token)
			}
			numbered = append(numbered, marker{pos, pos + len(token), n})
		case '?':
			if len(args) > 0 {
				questions = append(questions, marker{pos, pos + 1, len(questions) + 1})
			}
		}
	}
	markers := numbered
	if len(markers) == 0 {
		markers = questions
	}
	var b strings.Builder
	start, count := 0, 0
	for _, m := range markers {
		b.WriteString(text[start:m.start])
		b.WriteString("$" + strconv.Itoa(len(*p)+m.n))
		start = m.end
		count = max(count, m.n)
	}
	if count != len(args) {
		return "", fmt.Errorf("postgres: expected %d SQL arguments, got %d", count, len(args))
	}
	for _, arg := range args {
		p.add(arg)
	}
	if start == 0 {
		return text, nil
	}
	b.WriteString(text[start:])
	return b.String(), nil
}

// sqlTokens yields words, parameter markers and statement delimiters outside
// quoted strings, quoted identifiers and comments.
func sqlTokens(s string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		for i := 0; i < len(s); {
			start := i
			c := s[i]
			i++
			switch {
			case c == '\'' || c == '"':
				escape := c == '\'' && start > 0 && (s[start-1] == 'E' || s[start-1] == 'e')
				for i < len(s) {
					ch := s[i]
					i++
					if escape && ch == '\\' && i < len(s) {
						i++
					} else if ch == c {
						if i == len(s) || s[i] != c {
							break
						}
						i++
					}
				}
				continue
			case strings.HasPrefix(s[start:], "--"):
				for i < len(s) && s[i] != '\n' && s[i] != '\r' {
					i++
				}
				continue
			case strings.HasPrefix(s[start:], "/*"):
				i++
				for depth := 1; depth > 0 && i < len(s); {
					switch {
					case strings.HasPrefix(s[i:], "/*"):
						depth++
						i += 2
					case strings.HasPrefix(s[i:], "*/"):
						depth--
						i += 2
					default:
						i++
					}
				}
				continue
			case c == '$' && i < len(s) && digit(s[i]):
				for i < len(s) && digit(s[i]) {
					i++
				}
			case c == '$':
				for i < len(s) && (letter(s[i]) || digit(s[i])) {
					i++
				}
				if i < len(s) && s[i] == '$' {
					i++
					tag := s[start:i]
					end := strings.Index(s[i:], tag)
					if end < 0 {
						return
					}
					i += end + len(tag)
				}
				continue
			case letter(c):
				for i < len(s) && (letter(s[i]) || digit(s[i]) || s[i] == '$') {
					i++
				}
			case c == '?':
				if start > 0 && s[start-1] == '@' || i < len(s) && (s[i] == '|' || s[i] == '&') {
					continue
				}
			case c == '(' || c == ')' || c == ';':
			default:
				continue
			}
			if !yield(start, s[start:i]) {
				return
			}
		}
	}
}

func letter(c byte) bool { return c == '_' || c >= 128 || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
func digit(c byte) bool  { return '0' <= c && c <= '9' }
