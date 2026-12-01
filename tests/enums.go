package tests

import "github.com/metadata-driven/mdd"

type UserType struct{ mdd.EnumItem }       // enum user.type
type UserPermission struct{ mdd.EnumItem } // enum user.permission
type OrderStatus struct{ mdd.EnumItem }    // enum order.status
type OrderCurrency struct{ mdd.EnumItem }  // enum currency

var (
	_ = mdd.RegisterEnum[UserType](Meta, "user.type")
	_ = mdd.RegisterEnum[UserPermission](Meta, "user.permissions")
	_ = mdd.RegisterEnum[OrderStatus](Meta, "order.status")
	_ = mdd.RegisterEnum[OrderCurrency](Meta, "currency")
)

func (ctx *Context) UserTypeAdmin() *UserType { return mdd.EnumValue[UserType](ctx, 1) }
func (ctx *Context) UserTypeUser() *UserType  { return mdd.EnumValue[UserType](ctx, 2) }
func (ctx *Context) UserTypeGuest() *UserType { return mdd.EnumValue[UserType](ctx, 3) }
func (ctx *Context) UserPermissionManageUsers() *UserPermission {
	return mdd.EnumValue[UserPermission](ctx, 1)
}
func (ctx *Context) UserPermissionManageOrders() *UserPermission {
	return mdd.EnumValue[UserPermission](ctx, 2)
}
func (ctx *Context) UserPermissionImpersonateUsers() *UserPermission {
	return mdd.EnumValue[UserPermission](ctx, 3)
}
func (ctx *Context) OrderStatusDraft() *OrderStatus     { return mdd.EnumValue[OrderStatus](ctx, 1) }
func (ctx *Context) OrderStatusPlaced() *OrderStatus    { return mdd.EnumValue[OrderStatus](ctx, 2) }
func (ctx *Context) OrderStatusCancelled() *OrderStatus { return mdd.EnumValue[OrderStatus](ctx, 3) }
func (ctx *Context) OrderCurrencyUSD() *OrderCurrency   { return mdd.EnumValue[OrderCurrency](ctx, 1) }
func (ctx *Context) OrderCurrencyEUR() *OrderCurrency   { return mdd.EnumValue[OrderCurrency](ctx, 2) }
func (ctx *Context) OrderCurrencyGBP() *OrderCurrency   { return mdd.EnumValue[OrderCurrency](ctx, 3) }
