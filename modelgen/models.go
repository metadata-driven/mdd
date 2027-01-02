package modelgen

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/metadata-driven/mdd/internal/binding"
	"github.com/metadata-driven/mdd/meta"
)

func (g *generator) plan(cfg meta.Config) error {
	models := cfg.AllModels()
	for _, model := range models {
		if err := g.bindModelName(model); err != nil {
			return err
		}
	}
	if err := g.packageSetup(cfg); err != nil {
		return err
	}
	for _, model := range models {
		if err := g.model(model); err != nil {
			return err
		}
	}
	return nil
}

func (g *generator) bindModelName(model meta.Model) error {
	name := binding.GoName(model.Path())
	for _, d := range g.pkg.calls[runtimeCall{name: "RegisterModel", path: model.Path()}] {
		name = d.target
	}
	if !token.IsIdentifier(name) || name == "_" {
		return fmt.Errorf("%s cannot be represented as a Go type name", model.Path())
	}
	g.names[model.Path()] = name
	return nil
}

func (g *generator) packageSetup(cfg meta.Config) error {
	if err := g.metadata(cfg); err != nil {
		return err
	}
	file, err := g.pkg.file("context.go")
	if err != nil {
		return err
	}
	if declarations := g.pkg.symbols[symbol{name: "Context"}]; len(declarations) == 1 && !declarations[0].file.constrained {
		file = declarations[0].file
	}
	if err := g.group(file, token.TYPE, nil, typeMember("Context", "the model context", "Context")); err != nil {
		return err
	}
	return g.application(file)
}

func (g *generator) application(contextFile *sourceFile) error {
	file, err := g.pkg.file("app.go")
	if err != nil {
		return err
	}
	if err := g.group(file, token.TYPE, nil, typeMember("App", "the model application", "Application[Context]")); err != nil {
		return err
	}
	constructor := member{
		key:    symbol{name: "NewApp"},
		origin: "the application constructor",
		code: func(f *sourceFile) string {
			return fmt.Sprintf("func NewApp() (*App, error) { return %s[App](Meta) }", f.qualify(runtimeImport, "NewApp"))
		},
	}
	if err := g.group(file, token.FUNC, nil, constructor); err != nil {
		return err
	}
	accessor := methodMember("Context", "App", "the context application accessor", func(f *sourceFile) string {
		app := f.qualify(runtimeImport, "App")
		ctx := f.localName("ctx")
		return fmt.Sprintf("func (%s *Context) App() *App { return %s[App](%s) }", ctx, app, ctx)
	})
	return g.group(contextFile, token.FUNC, nil, accessor)
}

func modelItemMethods(name, setMethod string, items []meta.PredefinedItem) []member {
	methods := make([]member, 0, len(items))
	for _, item := range items {
		method := name + binding.GoName(item.Name())
		methods = append(methods, methodMember("Context", method, item.Path(), func(f *sourceFile) string {
			ctx := f.localName("ctx")
			return fmt.Sprintf("func (%s *Context) %s() *%s { return %s.%s().Get(%d) }",
				ctx, method, name, ctx, setMethod, item.ID())
		}))
	}
	return methods
}

func (g *generator) model(model meta.Model) error {
	name := g.names[model.Path()]
	base := strings.ReplaceAll(model.Path(), ".", "_")
	filename := base + ".go"
	if constrainedFilename(filename) || strings.HasSuffix(filename, "_test.go") {
		filename = base + "_mdd.go"
	}
	file, err := g.pkg.file(filename)
	if err != nil {
		return err
	}
	key := symbol{name: name}
	declarations := g.pkg.symbols[key]
	if len(declarations) == 1 && !declarations[0].file.constrained {
		file = declarations[0].file
	}
	if err := g.group(file, token.TYPE, nil, typeMember(name, model.Path(), "Object")); err != nil {
		return err
	}
	modelType := func(d *declaration) bool { return d.kind == token.TYPE && d.key == key }
	if err := g.group(file, token.VAR, modelType, bindingMember("_", name, "RegisterModel", model.Path())); err != nil {
		return err
	}
	set := model.Set().Path()
	method := binding.GoName(set)
	if method == "Context" || method == "MDDApp" || method == "NewAttrSet" || method == "AttrByUID" {
		return fmt.Errorf("%s: set %q conflicts with the embedded mdd.Context API", model.Path(), set)
	}
	setMember := methodMember("Context", method, model.Path()+" set", func(f *sourceFile) string {
		ctx := f.localName("ctx")
		return fmt.Sprintf("func (%s *Context) %s() *%s[%s] { return %s[%s](%s) }", ctx, method, f.qualify(runtimeImport, "Set"), name, f.qualify(runtimeImport, "NewSet"), name, ctx)
	})
	items := modelItemMethods(name, method, model.Predefined())
	var matches func(*declaration) bool
	if ds := g.pkg.symbols[setMember.key]; len(ds) == 1 && ds[0].kind == token.FUNC {
		anchor := ds[0]
		isItem := accessorGroup("Context", items, false)
		matches = func(d *declaration) bool {
			return d == anchor || d.file == anchor.file && d.start() > anchor.start() && isItem(d)
		}
	}
	if err := g.group(file, token.FUNC, matches, append([]member{setMember}, items...)...); err != nil {
		return err
	}
	initial, _ := utf8.DecodeRuneInString(name)
	receiver := string(unicode.ToLower(initial))
	if err := g.accessors(file, model, name, receiver); err != nil {
		return err
	}
	if len(declarations) == 0 {
		g.addModelHooks(file, name, receiver)
	}
	return nil
}

func (g *generator) addModelHooks(file *sourceFile, name, receiver string) {
	var hooks strings.Builder
	receiver = file.localName(receiver)
	for _, hook := range []string{"OnNew", "OnDelete", "OnCommit", "OnAfterCommit"} {
		key := symbol{receiver: name, name: hook}
		if g.claimed[key] != "" || len(g.pkg.symbols[key]) != 0 || g.pkg.commented[key] {
			continue
		}
		fmt.Fprintf(&hooks, "// func (%s *%s) %s() {}\n", receiver, name, hook)
	}
	if hooks.Len() != 0 {
		pos := len(file.source)
		file.edits = append(file.edits, edit{pos, pos, "\n\n// Uncomment any model lifecycle hooks you want to implement.\n" + hooks.String()})
	}
}

func (g *generator) accessors(file *sourceFile, model meta.Model, name, receiver string) error {
	getters := []member{methodMember(name, "Context", model.Path()+" context", func(f *sourceFile) string {
		call := f.qualify(runtimeImport, "Ctx")
		obj := f.localName(receiver)
		return fmt.Sprintf("func (%s *%s) Context() *Context { return %s[Context](%s) }", obj, name, call, obj)
	})}
	getters = append(getters, methodMember(name, "ID", model.Path()+".id", func(f *sourceFile) string {
		call := f.qualify(runtimeImport, "ID")
		obj := f.localName(receiver)
		return fmt.Sprintf("func (%s *%s) ID() int64 { return %s(%s) }", obj, name, call, obj)
	}))
	// Reserve setters first so a getter like SetName never depends on attribute order.
	attrs := model.Attrs()
	setterNames := make(map[string]bool, len(attrs))
	for _, attr := range attrs {
		if attr.Name() != "id" && !attr.Type().Set {
			setterNames["Set"+binding.GoName(attr.Name())] = true
		}
	}
	var setters []member
	for _, attr := range attrs {
		if attr.Name() == "id" {
			continue
		}
		method := binding.GoName(attr.Name())
		switch method {
		case "Object", "MDDContext", "Attr", "Attrs", "NewAttrSet", "Set", "Changed", "IsPredefined":
			return fmt.Errorf("%s: accessor %s conflicts with the embedded mdd.Object API", attr.Path(), method)
		}
		setMethod := "Set" + method
		if setterNames[method] {
			method = "Get" + method
		}
		info := attr.Type()
		switch {
		case info.Set:
			if !info.IsModel() {
				return fmt.Errorf("%s: the Go runtime requires a model as the target of %s", attr.Path(), info)
			}
			getter := methodMember(name, method, attr.Path(), func(f *sourceFile) string {
				set := f.qualify(runtimeImport, "Set")
				call := f.qualify(runtimeImport, "AttrSet")
				obj := f.localName(receiver)
				typ := g.names[info.Model.Path()]
				return fmt.Sprintf("func (%s *%s) %s() *%s[%s] { return %s[%s](%s, %q) }", obj, name, method, set, typ, call, typ, obj, attr.Name())
			})
			getter.moveToGroup = true
			getters = append(getters, getter)
		default:
			getters = append(getters, methodMember(name, method, attr.Path(), func(f *sourceFile) string {
				call := f.qualify(runtimeImport, "Attr")
				typ := g.attrType(f, info)
				obj := f.localName(receiver)
				return fmt.Sprintf("func (%s *%s) %s() %s { return %s[%s](%s, %q) }", obj, name, method, typ, call, typ, obj, attr.Name())
			}))
			setters = append(setters, methodMember(name, setMethod, attr.Path(), func(f *sourceFile) string {
				call := f.qualify(runtimeImport, "SetAttr")
				typ := "any"
				if !info.IsFile() {
					typ = g.attrType(f, info)
				}
				obj, value := f.localName(receiver), f.localName("v")
				if value == obj {
					value = f.localName(value + "_")
				}
				return fmt.Sprintf("func (%s *%s) %s(%s %s) *%s { return %s(%s, %q, %s) }", obj, name, setMethod, value, typ, name, call, obj, attr.Name(), value)
			}))
		}
	}
	if err := g.group(file, token.FUNC, accessorGroup(name, getters, false), getters...); err != nil {
		return err
	}
	return g.group(file, token.FUNC, accessorGroup(name, setters, true), setters...)
}

func accessorGroup(receiver string, members []member, setter bool) func(*declaration) bool {
	names := make(map[symbol]bool, len(members))
	for _, m := range members {
		names[m.key] = true
	}
	return func(d *declaration) bool {
		fn, ok := d.node.(*ast.FuncDecl)
		if !ok || d.key.receiver != receiver {
			return false
		}
		params, results := fn.Type.Params.NumFields(), fn.Type.Results.NumFields()
		if !setter {
			return names[d.key] && params == 0 && results == 1
		}
		if params != 1 || !strings.HasPrefix(d.key.name, "Set") {
			return false
		}
		if results == 0 {
			return true
		}
		if results != 1 {
			return false
		}
		result, ok := ast.Unparen(fn.Type.Results.List[0].Type).(*ast.StarExpr)
		return ok && baseType(result.X) == receiver
	}
}

func (g *generator) attrType(file *sourceFile, info meta.TypeInfo) string {
	var typ string
	if info.IsEnum() {
		typ = file.qualify(runtimeImport, "EnumItem")
	} else if info.IsModel() {
		typ = "*" + g.names[info.Model.Path()]
	} else {
		switch info.PrimitiveTypeName() {
		case meta.TypeBool:
			typ = "bool"
		case meta.TypeID, meta.TypeInt:
			typ = "int64"
		case meta.TypeNumber:
			typ = "float64"
		case meta.TypeDatetime:
			typ = file.qualify("time", "Time")
		case meta.TypeString:
			typ = "string"
		case meta.TypeBinary:
			typ = "[]byte"
		case meta.TypeFile:
			typ = file.qualify(runtimeImport, "File")
		case meta.TypeJSON:
			typ = "any"
		}
	}
	if info.Collection {
		return "[]" + typ
	}
	return typ
}
