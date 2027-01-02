package mdd

import "github.com/metadata-driven/mdd/meta"

// Attribute binds a model attribute to an object. Obtain one from Object.Attr
// or Object.Attrs and use it within the object's lifetime.
type Attribute struct {
	owner *object
	meta  meta.Attribute
}

// Meta returns the model's attribute definition.
func (a *Attribute) Meta() meta.Attribute {
	return a.meta
}

// UID appends the attribute name to its owner's UID. As with Object.UID,
// this can assign an ID to a new object. It returns empty without an owner ID.
func (a *Attribute) UID() string {
	if uid := a.owner.UID(); uid != "" {
		return uid + "-" + a.meta.Name()
	}
	return ""
}

// Writable reports whether the attribute has a mutable storage field.
func (a *Attribute) Writable() bool {
	owner := a.owner
	attr := owner.tab.Attrs[a.meta.Name()]
	_, fixed := owner.tab.items[owner.id][a.meta.Name()]
	return owner.ctx != nil && attr.column != nil && a.meta.Name() != "id" && !fixed
}

// Value reads a stored attribute, returning the stored IDs for references.
func (a *Attribute) Value() any {
	value, _, _ := a.owner.getValue(a.meta.Name())
	return value
}

// Changed returns the original stored value if it differs from the current
// value in this transaction. Like Value, it returns IDs for references.
func (a *Attribute) Changed() (old any, changed bool) {
	if a == nil {
		return nil, false
	}
	return a.owner.changedValue(a.meta.Name())
}

// SetValue updates a stored attribute with the same rules as Object.Set.
func (a *Attribute) SetValue(value any) {
	a.owner.modelObject().Set(a.meta.Name(), value)
}

// ObjectSet creates a query for a set attribute in the owner's context.
func (a *Attribute) ObjectSet() *ObjectSet {
	return a.owner.modelObject().NewAttrSet(a.meta.Name())
}

// Unit evaluates the attribute's unit against its owner. It returns an empty
// string when no unit is configured.
func (a *Attribute) Unit() string {
	if a == nil {
		return ""
	}
	return a.owner.presentation(func(table *metaTable) Template {
		return table.Attrs[a.meta.Name()].unit
	})
}

// Lookup returns a query for the model candidates of a reference attribute.
// The lookup expression is evaluated against the owning object. For other
// attribute types it returns nil.
func (a *Attribute) Lookup() *ObjectSet {
	if a == nil {
		return nil
	}
	info := a.meta.Type()
	if info.Set || !info.IsModel() {
		return nil
	}
	ctx := a.owner.ctx
	set := ctx.NewSet(info.Model.Set().Path())
	if expression := a.meta.LookupQuery(); expression != "" {
		set.query = ctx.schema.parseQuery(expression, info.Model.Set().Path(), a.owner.self)
	}
	return set
}
