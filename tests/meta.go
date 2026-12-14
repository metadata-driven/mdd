// MDD (Metadata-Driven Development) bindings for meta.yaml.
// modelgen updates declarations marked with mdd:generated.
// https://github.com/metadata-driven/mdd

package tests

import (
	_ "embed"

	"github.com/metadata-driven/mdd/meta"
)

//go:embed meta.yaml
var metaYAML []byte // mdd:generated

var Meta = meta.MustParseYAML(metaYAML).Bind(&Models, &Enums, &Domains, &Sources) // mdd:generated

var Models struct {
	User struct {
		meta.Model
		Created         meta.Attribute
		Active          meta.Attribute
		Login           meta.Attribute
		Name            meta.Attribute
		Birthday        meta.Attribute
		Score           meta.Attribute
		Avatar          meta.Attribute
		Token           meta.Attribute
		Online          meta.Attribute
		LastSeen        meta.Attribute
		Latitude        meta.Attribute
		Longitude       meta.Attribute
		Manager         meta.Attribute
		Friends         meta.Attribute
		Tags            meta.Attribute
		Type            meta.Attribute
		PreviousType    meta.Attribute
		Permissions     meta.Attribute
		Orders          meta.Attribute
		RecentOrders    meta.Attribute
		PreferredOrders meta.Attribute
		AuthorizedUsers meta.Attribute
		ID              meta.Attribute
	}
	Order struct {
		meta.Model
		Ts       meta.Attribute
		User     meta.Attribute
		ValidFor meta.Attribute
		Status   meta.Attribute
		Currency meta.Attribute
		Amount   meta.Attribute
		Paid     meta.Attribute
		ID       meta.Attribute
	}
} // mdd:generated

var Enums struct {
	Currency struct {
		meta.Enum
		USD meta.EnumItem
		EUR meta.EnumItem
		GBP meta.EnumItem
	}
	User struct {
		Type struct {
			meta.Enum
			Admin meta.EnumItem
			User  meta.EnumItem
			Guest meta.EnumItem
		}
		Permissions struct {
			meta.Enum
			ManageUsers      meta.EnumItem
			ManageOrders     meta.EnumItem
			ImpersonateUsers meta.EnumItem
		}
	}
	Order struct {
		Status struct {
			meta.Enum
			Draft     meta.EnumItem
			Placed    meta.EnumItem
			Cancelled meta.EnumItem
		}
	}
} // mdd:generated

var Domains struct{} // mdd:generated

var Sources struct {
	Main  meta.Source
	Files meta.Source
} // mdd:generated
