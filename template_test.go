package mdd

import (
	"strings"
	"testing"
)

func TestDefaultTemplateDelimiters(t *testing.T) {
	data := map[string]any{"name": `Alice "A"`}
	for _, tc := range []struct {
		name   string
		parser TemplateParser
		source string
		want   string
	}{
		{
			name:   "presentation with literal braces",
			parser: TemplateEngine.Text,
			source: `{{ name }} ({name})`,
			want:   `Alice "A" ({name})`,
		},
		{
			name:   "query with literal JSON",
			parser: TemplateEngine.Query,
			source: `where(data={"nested":{"enabled":true}})`,
			want:   `where(data={"nested":{"enabled":true}})`,
		},
		{
			name:   "query interpolation inside JSON",
			parser: TemplateEngine.Query,
			source: `where(data={"nested":{"name":{{name}}}})`,
			want:   `where(data={"nested":{"name":"Alice \"A\""}})`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			template, err := tc.parser(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			var result strings.Builder
			if err := template.Execute(&result, data); err != nil {
				t.Fatal(err)
			}
			if got := result.String(); got != tc.want {
				t.Errorf("rendered %q, want %q", got, tc.want)
			}
		})
	}
}
