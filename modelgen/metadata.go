package modelgen

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"github.com/metadata-driven/mdd/internal/binding"
	"github.com/metadata-driven/mdd/meta"
)

const metaImport = runtimeImport + "/meta"

const metadataHeader = `// MDD (Metadata-Driven Development) bindings for meta.yaml.
// modelgen updates declarations marked with mdd:generated.
// https://github.com/metadata-driven/mdd

`

func (g *generator) metadata(cfg meta.Config) error {
	file, err := g.pkg.file("meta.go")
	if err != nil {
		return err
	}
	var parser string
	decls := g.pkg.symbols[symbol{name: "Meta"}]
	if len(decls) == 0 {
		yaml := "mddMetaYAML"
		for len(g.pkg.symbols[symbol{name: yaml}]) != 0 || file.hasImportName(yaml) {
			yaml += "_"
		}
		if file.imports["embed"] == nil {
			file.newImports["embed"] = "_"
		}
		pos := len(file.source)
		code := fmt.Sprintf("\n\n//go:embed meta.yaml\nvar %s []byte %s", yaml, marker)
		file.edits = append(file.edits, edit{pos, pos, code})
		parser = fmt.Sprintf("%s(%s)", file.qualify(metaImport, "MustParseYAML"), yaml)
	} else if len(decls) == 1 && decls[0].managed() {
		parser = metadataParser(decls[0])
		if parser == "" {
			return fmt.Errorf("%s: expected Meta to parse embedded YAML", decls[0].file.path)
		}
	}

	groups := metadataGroups(cfg)
	var args []string
	for _, group := range groups {
		args = append(args, "&"+group.name)
	}
	config := member{
		key: symbol{name: "Meta"}, origin: "the metadata configuration",
		code: func(*sourceFile) string {
			return fmt.Sprintf("var Meta = %s.Bind(%s)", parser, strings.Join(args, ", "))
		},
	}
	if err := g.group(file, token.VAR, nil, config); err != nil {
		return err
	}
	for _, group := range groups {
		m := member{
			key: symbol{name: group.name}, origin: "metadata bindings for " + group.name,
			code: func(f *sourceFile) string {
				var b strings.Builder
				fmt.Fprintf(&b, "var %s ", group.name)
				group.writeType(&b, f)
				return b.String()
			},
		}
		if err := g.group(file, token.VAR, nil, m); err != nil {
			return err
		}
	}
	if file.original == nil && len(file.edits) > 0 {
		file.edits = append(file.edits, edit{text: metadataHeader})
	}
	return nil
}

// Preserve the YAML parser expression and replace only the generated Bind chain.
func metadataParser(d *declaration) string {
	spec, ok := d.node.(*ast.ValueSpec)
	if !ok || len(spec.Values) != 1 {
		return ""
	}
	expr := spec.Values[0]
	for {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return ""
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Bind" {
			return d.file.source[d.file.offset(expr.Pos()):d.file.offset(expr.End())]
		}
		expr = sel.X
	}
}

type metadataField struct {
	name   string
	kind   string
	fields []*metadataField
}

func (f *metadataField) add(node meta.Node, kind string) *metadataField {
	name := node.Name()
	if node.Kind() == meta.KindModel {
		name = node.Path()
	}
	field := &metadataField{name: binding.FieldName(name, f.kind), kind: kind}
	f.fields = append(f.fields, field)
	return field
}

func metadataGroups(cfg meta.Config) []*metadataField {
	models := &metadataField{name: "Models"}
	enums := &metadataField{name: "Enums"}
	domains := &metadataField{name: "Domains"}
	sources := &metadataField{name: "Sources"}
	for _, model := range cfg.AllModels() {
		field := models.add(model, "Model")
		for _, attr := range model.Attrs() {
			field.add(attr, "Attribute")
		}
	}
	owners := make(map[string]*metadataField)
	for _, enum := range cfg.AllEnums() {
		parent := enums
		if owner := enum.Parent(); owner.Kind() == meta.KindModel {
			if owners[owner.Path()] == nil {
				owners[owner.Path()] = enums.add(owner, "")
			}
			parent = owners[owner.Path()]
		}
		field := parent.add(enum, "Enum")
		for _, item := range enum.Items() {
			field.add(item, "EnumItem")
		}
	}
	for _, domain := range cfg.Domains() {
		domains.add(domain, "Domain")
	}
	for _, source := range cfg.Sources() {
		sources.add(source, "Source")
	}
	return []*metadataField{models, enums, domains, sources}
}

func (f *metadataField) writeType(b *strings.Builder, file *sourceFile) {
	if len(f.fields) == 0 {
		if f.kind == "" {
			b.WriteString("struct{}")
		} else {
			b.WriteString(file.qualify(metaImport, f.kind))
		}
		return
	}
	b.WriteString("struct {\n")
	if f.kind != "" {
		fmt.Fprintln(b, file.qualify(metaImport, f.kind))
	}
	for _, child := range f.fields {
		fmt.Fprintf(b, "%s ", child.name)
		child.writeType(b, file)
		b.WriteByte('\n')
	}
	b.WriteString("}")
}
