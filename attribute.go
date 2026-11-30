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
	return owner.ctx != nil && !owner.ctx.constant && attr.column != nil && a.meta.Name() != "id"
}

// Value reads a stored attribute with the same representation as Object.Get.
func (a *Attribute) Value() any {
	return a.owner.modelObject().Get(a.meta.Name())
}

// SetValue updates a stored attribute with the same rules as Object.Set.
func (a *Attribute) SetValue(value any) {
	a.owner.modelObject().Set(a.meta.Name(), value)
}

// ObjectSet creates a query for a set attribute. Predefined objects use the
// current execution context from the same configuration.
func (a *Attribute) ObjectSet() *ObjectSet {
	return a.owner.modelObject().NewAttrSet(a.meta.Name())
}
