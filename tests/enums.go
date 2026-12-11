package tests

var (
	UserTypeAdmin = Meta.EnumItem("user.type.admin")
	UserTypeUser  = Meta.EnumItem("user.type.user")
	UserTypeGuest = Meta.EnumItem("user.type.guest")

	UserPermissionManageUsers      = Meta.EnumItem("user.permissions.manage_users")
	UserPermissionManageOrders     = Meta.EnumItem("user.permissions.manage_orders")
	UserPermissionImpersonateUsers = Meta.EnumItem("user.permissions.impersonate_users")

	OrderStatusDraft     = Meta.EnumItem("order.status.draft")
	OrderStatusPlaced    = Meta.EnumItem("order.status.placed")
	OrderStatusCancelled = Meta.EnumItem("order.status.cancelled")

	OrderCurrencyUSD = Meta.EnumItem("currency.usd")
	OrderCurrencyEUR = Meta.EnumItem("currency.eur")
	OrderCurrencyGBP = Meta.EnumItem("currency.gbp")
)
