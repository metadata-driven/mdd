# MDD for Go — Metadata-Driven Development Framework

[![Go Reference](https://pkg.go.dev/badge/github.com/metadata-driven/mdd.svg)](https://pkg.go.dev/github.com/metadata-driven/mdd)

Define application models, relationships, and storage sources in YAML and implement business logic in Go. MDD for Go provides a runtime for transactions, queries, storage access, and templates. The metadata follows the [MDD specification](https://github.com/metadata-driven/spec).

## What is MDD?

Metadata-Driven Development (MDD) is an architectural approach to designing information systems based on metadata. The metadata describes a shared model of the system that serves as the basis for its subsystems and applications.

MDD metadata is typically written in YAML. The shared model gives business teams, developers, administrators, DevOps engineers, and AI agents a common language for discussing entities, attributes, relationships, and operations.

The description goes beyond a physical database schema. It captures logical models and their relationships, presentation details, enumerations, queries, and storage choices. It can serve as the basis for database schemas, application code, editors, forms, and templates. These are uses of the metadata, not a claim that this repository already generates all of them.

The Go framework lets developers express business logic in terms of models and sets while it manages transaction contexts and storage access. The same logical model and application logic can be used with different storage drivers, subject to each driver's and database's capabilities. The [MDD specification](https://github.com/metadata-driven/spec/blob/main/specification.md) defines the metadata format independently of Go and of any particular implementation.

- [What is MDD?](#what-is-mdd)
- [Get started](#get-started)
- [Models and metadata](#models-and-metadata)
- [Queries and relationships](#queries-and-relationships)
- [Events and validation](#events-and-validation)
- [Templates](#templates)
- [Scheduled work](#scheduled-work)
- [Storage](#storage)
- [Further reading](#further-reading)
- [License](#license)

## Get started

The main module requires Go 1.25 or newer. Create a module for the example:

```sh
mkdir shop && cd shop
go mod init example.com/shop
go get github.com/metadata-driven/mdd
mkdir models
```

The example needs a running MySQL server. In `models/meta.yaml`, set the
connection string for your MySQL account. The `?create` option tells MDD to
create the `shop` database if it is missing, so the account needs permission
to create it and manage its tables. Avatar files are stored in `./uploads`.

Create the following files under `shop`.

```text
shop/
├── go.mod
├── main.go                 # Application entry point
└── models/
    ├── meta.yaml           # Models, relationships, presentation, and storage
    ├── meta.go             # Embedded metadata and bindings
    ├── app.go              # Application
    ├── context.go          # Transaction context and model sets
    ├── user.go             # User model and its business logic
    └── order.go            # Order model
```

The files in `models/` use `package models`; `main.go` imports that package. The model wrappers shown below correspond to the metadata and can be written by hand or generated.

### Metadata

**`models/meta.yaml`** — declare the application model:

```yaml
# MDD (Metadata-Driven Development) configuration
# Application models, data structures, storage and presentation.
# https://github.com/metadata-driven/spec
mdd: 1.0
revision: 1.1.1

name: shop

sources:
  - name: maindb
    conn: 'mysql://shop@127.0.0.1/shop?create'

  - name: filedb
    conn: 'file:./uploads'

models:
  - name: user
    set: users
    title: User
    source: maindb

    to_title: '@{{login}} ({{name}})'
    to_icon: '{{type.icon}}'

    attrs:
      - name: created
        type: datetime
        index: regular

      - name: login
        type: string(32)
        index: unique

      - name: name
        type: string(50)

      - name: type
        title: User type
        type: enum
        default_value: customer
        items:
          - name: admin
            title: Administrator
            icon: 😎

          - name: customer
            title: Customer
            icon: 👤

      - name: ava
        title: Avatar
        type: file
        source: filedb

      - name: orders
        title: User orders
        type: set<order>
        query: 'where(user={{id}}) order(created desc)'

  - name: order
    set: orders
    source: maindb

    attrs:
      - name: created
        type: datetime

      - name: user
        type: user

      - name: amount
        type: number(12,2)

    indexes:
      - attrs: [user, created]
```

MySQL stores users and orders and enforces unique logins. The user's `ava`
attribute uses the file source. New users start with the `customer` type.
`Add()` applies `default_value` immediately, so the user's icon is available
before the first write. The computed `orders` set lists the user's orders
with the newest first.

### Embed the metadata

**`models/meta.go`** — load the YAML once, before model registration:

```go
// MDD (Metadata-Driven Development) bindings for meta.yaml.
// modelgen updates declarations marked with mdd:generated.
// https://github.com/metadata-driven/mdd

package models

import (
	_ "embed"

	"github.com/metadata-driven/mdd/meta"
)

//go:embed meta.yaml
var mddMetaYAML []byte // mdd:generated

var Meta = meta.MustParseYAML(mddMetaYAML).Bind(&Models, &Enums, &Domains, &Sources) // mdd:generated

var Models struct {
	User struct {
		meta.Model
		Created meta.Attribute
		Login   meta.Attribute
		Name    meta.Attribute
		Type    meta.Attribute
		Ava     meta.Attribute
		Orders  meta.Attribute
		ID      meta.Attribute
	}
	Order struct {
		meta.Model
		Created meta.Attribute
		User    meta.Attribute
		Amount  meta.Attribute
		ID      meta.Attribute
	}
} // mdd:generated

var Enums struct {
	User struct {
		Type struct {
			meta.Enum
			Admin    meta.EnumItem
			Customer meta.EnumItem
		}
	}
} // mdd:generated

var Domains struct{} // mdd:generated

var Sources struct {
	Maindb meta.Source
	Filedb meta.Source
	Mem    meta.Source
} // mdd:generated
```

### Define the application and context

**`models/app.go`** — bind the application to its context type:

```go
package models

import "github.com/metadata-driven/mdd"

type App struct{ mdd.Application[Context] }
```

**`models/context.go`** — expose typed sets and access to the application:

```go
package models

import "github.com/metadata-driven/mdd"

type Context struct{ mdd.Context }

func (ctx *Context) App() *App               { return mdd.App[App](ctx) }
func (ctx *Context) Users() *mdd.Set[User]   { return mdd.NewSet[User](ctx) }
func (ctx *Context) Orders() *mdd.Set[Order] { return mdd.NewSet[Order](ctx) }
```

### Define the models and enum

These Go declarations are the model API corresponding to the metadata. Register each model before opening the application. The framework uses the registration to create the correct Go type when reading a set or a reference.

**`models/user.go`** — accessors, the computed `orders` set, and a validation hook:

```go
package models

import "github.com/metadata-driven/mdd"

type User struct{ mdd.Object }

var _ = mdd.RegisterModel[User](Meta, "user")

func (u *User) Context() *Context       { return mdd.Ctx[Context](u) }
func (u *User) ID() int64               { return mdd.ID(u) }
func (u *User) Login() string           { return mdd.Attr[string](u, "login") }
func (u *User) Name() string            { return mdd.Attr[string](u, "name") }
func (u *User) Avatar() mdd.File        { return mdd.Attr[mdd.File](u, "ava") }
func (u *User) Type() mdd.EnumItem         { return mdd.Attr[mdd.EnumItem](u, "type") }
func (u *User) Orders() *mdd.Set[Order] { return mdd.AttrSet[Order](u, "orders") }

func (u *User) SetLogin(v string) *User   { return mdd.SetAttr(u, "login", v) }
func (u *User) SetName(v string) *User    { return mdd.SetAttr(u, "name", v) }
func (u *User) SetAvatar(v any) *User     { return mdd.SetAttr(u, "ava", v) }
func (u *User) SetType(v mdd.EnumItem) *User { return mdd.SetAttr(u, "type", v) }

// OnCommit runs before a changed user is committed.
func (u *User) OnCommit() {
	if u.Login() == "" {
		panic("login is required")
	}
}
```

`Enums.User.Type.Admin` and `Enums.User.Type.Customer` are the shared metadata
nodes for the two values. Enum values support comparison with `==` within
the same configuration and expose metadata through `Title()` and `Icon()`.

**`models/order.go`** — an order refers to a user:

```go
package models

import "github.com/metadata-driven/mdd"

type Order struct{ mdd.Object }

var _ = mdd.RegisterModel[Order](Meta, "order")

func (o *Order) User() *User                { return mdd.Attr[*User](o, "user") }
func (o *Order) Amount() float64            { return mdd.Attr[float64](o, "amount") }
func (o *Order) SetUser(v *User) *Order     { return mdd.SetAttr(o, "user", v) }
func (o *Order) SetAmount(v float64) *Order { return mdd.SetAttr(o, "amount", v) }
```

### Open the application and use the models

**`main.go`** opens the application and creates a sample user and order on the
first run.

```go
package main

import (
	"fmt"
	"log/slog"
	"os"

	"example.com/shop/models"

	"github.com/metadata-driven/mdd"
	_ "github.com/metadata-driven/mdd/driver/mysql"
)

func main() {
	app, err := mdd.NewApp[models.App](models.Meta)
	if err != nil {
		slog.Error("open application", "err", err)
		os.Exit(1)
	}
	defer app.Close()

	err = app.Execute(nil, func(ctx *models.Context) {
		alice := ctx.Users().FindBy("login", "alice")
		if alice == nil {
			alice = ctx.Users().Add().
				SetLogin("alice").SetName("Alice").SetType(models.Enums.User.Type.Admin)
			ctx.Orders().Add().SetUser(alice).SetAmount(42.50)
		}

		fmt.Println(alice.String())         // @alice (Alice)
		fmt.Println(alice.Icon())           // ⭐
		fmt.Println(alice.Type().Title())   // Administrator
		fmt.Println(alice.Orders().Count()) // 1
	})
	if err != nil {
		slog.Error("run transaction", "err", err)
		os.Exit(1)
	}
}
```

Run the example from the `shop` directory:

```sh
go mod tidy
go run .
```

Output:

```text
@alice (Alice)
⭐
Administrator
1
```

`Execute` creates a context and commits when the callback returns normally.
It turns panics into errors and rolls back any transactions still open. A nil
first argument uses `context.Background()`. See
[Transactions](docs/runtime.md#transactions) for the order of writes, commits,
and rollbacks.

## Models and metadata

Embed `mdd.Object` in model types and use `mdd.Attr[T]` and `mdd.SetAttr` to implement accessors. `mdd.Ctx[Context]` gives a model its typed application context, and `mdd.ID` returns an `int64` and accepts a nil model pointer. Stored IDs are positive. Zero represents a new record or an unset reference. Setters return the model, allowing calls to be chained.

Enum attributes use `mdd.EnumItem` and `[]mdd.EnumItem`. The generator exposes
root enums under `Enums` and model-scoped enums under their model name,
for example `Enums.User.Type.Admin`. Use `Models.User.Type` for the attribute.
The generator adds a method on `Context` for each predefined model item.
The method looks up the record by ID in its set. Fields declared in the
item's `data` are read directly from metadata. The other fields can be read
and updated through storage.
`object.IsPredefined()` checks whether the object's ID appears in the
model's `items`.

Objects belong to their transaction context. Pass IDs between `Execute`
calls and look up the object again in the new context. `Get(id)` creates a
lazy reference and `Deleted()` checks whether the record exists. Stored
attributes of a record known to be missing return zero values. `Delete()`
removes ordinary records without cascading to references.

For tools that select a model at runtime, `ctx.NewSet("users")` returns an `*mdd.ObjectSet`. It exposes each record as an `mdd.Object`. When `*User` is registered for the model and implements `mdd.Object`, the interface contains the original `*User`.

See [`tests/meta.yaml`](tests/meta.yaml), [`tests/user.go`](tests/user.go), [`tests/order.go`](tests/order.go) and [`tests/meta.go`](tests/meta.go) for a larger application model, including collections, predefined objects and computed sets.

[Submodels](docs/runtime.md#submodels) let you declare an order line inside
an order. The generator maps `order.line` to `OrderLine`. Use `order.Lines()`
for that order's lines and `ctx.OrderLines()` for all lines.

## Queries and relationships

Inside the `app.Execute` callback in **`main.go`**, sets provide creation, filtering, ordering and iteration:

```go
for user := range ctx.Users().Filter("type", models.Enums.User.Type.Admin).SetOrder("login").All() {
	fmt.Println(user.Login())
}

first := ctx.Users().Filter("login", "alice").First()
count := ctx.Orders().Where("amount", ">", 10).Count()
_ = first
_ = count
```

Use `Find()` as an alias for `First()`, or `MustFind()` to panic with `mdd.ErrNotFound` if no match exists. `Fetch`, `Exists` and `Delete` operate on sets as well. `SetOrder("amount-")` selects descending order. `SetOrder("amount+")` and `SetOrder("amount")` select ascending order. Use `SetLimit(n)` to set the result limit and `Limit()` to read it. Pass the last record's ID to `SetCursor(id)` to resume the same query.

Use `Select` to load the fields you plan to read in the same query as the
IDs. It works on both typed sets and sets selected by name. Here the callback
reads each login from the object's cache.

```go
ctx.NewSet("users").Select("login").SetOrder("login").Fetch(func(user mdd.Object) {
	fmt.Println(user.UID(), user.Get("login"))
})
```

In the same **`main.go` callback**, xquery can also be applied to a set or used to create one:

```go
orders := ctx.Orders().Query("select(amount, user.login) where(amount > 10) order(amount desc) limit(5)")
allOrders := mdd.NewQuery[models.Order](ctx, "from(orders) order(amount)")
_ = orders
_ = allOrders
```

`&=` requires every listed element and `|=` requires at least one. Both operators
are only valid on collection fields. The [`tests` model](tests/meta.yaml) has a
`permissions` collection:

```go
users := ctx.Users().Query("where(permissions &= manage_users, manage_orders)")
users = ctx.Users().Query("where(permissions |= manage_users, manage_orders)")
users = ctx.Users().WhereContainsAny("permissions", models.Enums.User.Permissions.ManageUsers, models.Enums.User.Permissions.ManageOrders)
```

The Go API also provides `WhereContainsAll`. See the
[runtime reference](docs/runtime.md) for collection query semantics and driver
support.

A `set<order>` attribute with a `query` is accessed with `mdd.AttrSet[Order]`, as shown by `User.Orders()` above, or dynamically with `user.NewAttrSet("orders")`. Its placeholders are evaluated against the user and the set uses the user's transaction context. Query template placeholders passed to `Set.Query` are evaluated against the application context. See [`tests/query_test.go`](tests/query_test.go) and the [runtime reference](docs/runtime.md) for examples and supported behavior.

## Events and validation

Hooks are optional methods on the application context or on models. The `User.OnCommit` example validates the login by panicking; `Execute` catches the panic and returns an error. An ordinary Go error can likewise be passed to `panic(err)`.

- Context `OnInit()` runs before the `Execute` callback; context `OnCommit()` runs when committing.
- Model `OnNew()` runs when a new object receives its ID. `OnDelete()` runs when an existing object is deleted.
- Model `OnCommit()` runs before commit for new or changed objects. It can change objects or create others; their changes are included in the commit.
- Model `OnAfterCommit()` runs after a successful commit. It can read data but cannot modify it through the same context. An error here is returned after the original data has already committed; it cannot undo that commit.

For example, add this method to **`models/context.go`**:

```go
func (ctx *Context) OnInit() {
	ctx.Log("transaction started")
}
```

Add the following methods to **`models/user.go`** alongside `OnCommit`:

```go
func (u *User) OnNew() {
	u.Context().Log("new user", "user_id", u.ID())
}

func (u *User) OnDelete() {
	u.Context().Log("deleted user", "user_id", u.ID())
}

func (u *User) OnAfterCommit() {
	if old, changed := u.Changed("login"); changed {
		u.Context().Log("login changed", "user_id", u.ID(), "old", old, "new", u.Login())
	}
}
```

`Changed` compares the current value with the value before the first assignment
in this transaction. It works in `OnCommit` and `OnAfterCommit`, even across
multiple writes. Use [`attr.Changed()`](docs/runtime.md#tracking-attribute-changes)
when iterating over `u.Attrs()`.

Model `datetime` attributes named `created` and `updated` are filled automatically: an empty `created` before the initial write, and `updated` for new or changed objects before `OnCommit`. See the [lifecycle reference](docs/runtime.md) and [`tests/events_test.go`](tests/events_test.go) for details and examples.

## Templates

The Go runtime uses [xtpl](https://github.com/goldic/xtpl) by default. Model `title`, `description`, and `icon` describe the model definition. The runtime evaluates `to_title`, `to_description`, and `to_icon` against a particular instance. The example in **`models/meta.yaml`** uses two instance templates.

```yaml
to_title: '@{{login}} ({{name}})'
to_icon: '{{type.icon}}'
```

When upgrading existing metadata or queries, replace expression delimiters such as `{id}` with `{{id}}`. The default template parsers now treat single braces as literal text.

For a user with login `alice`, name `Alice` and the `admin` enum value from the example, `user.String()` returns `@alice (Alice)` and `user.Icon()` returns `⭐`. Placeholders can traverse model attributes or resolve Go methods; [`tests/user.go`](tests/user.go) and [`tests/meta.yaml`](tests/meta.yaml) show a computed method used in a template.

When `to_title` is omitted or empty, the runtime chooses `{{title}}` for a declared stored scalar string `title` attribute, then `{{name}}` for a `name` attribute of the same type, and `{{UID}}` when neither qualifies. The selected template can return an empty title. With the default parser, `{{UID}}` displays a user with ID `123` as `user-123` and can write a new record to assign its ID. The title is empty if no ID is available.

`mdd.TemplateEngine.Text` and `mdd.TemplateEngine.Query` can be set to custom parsers before the first application opens with a configuration. The shared schema caches compiled templates, including configured and default title expressions, for reuse. See [`template.go`](template.go) and the [runtime reference](docs/runtime.md) for the parser interface.

## Scheduled work

`Cron` blocks until its context is canceled. In **`main.go`**, after opening the application, start it in a goroutine and stop it before closing the application. This snippet requires the standard `context` and `time` imports:

```go
cronCtx, cancel := context.WithCancel(context.Background())
done := make(chan struct{})
go func() {
	defer close(done)
	app.Cron(cronCtx, time.Minute, func(ctx *models.Context) {
		ctx.SetTimeout(15 * time.Second)
		ctx.Log("processing orders")
		// Process orders in this transaction.
	})
}()

// At shutdown:
cancel()
<-done
```

Each run uses a new context and transaction. Log messages start with `[cron]` by default. Runs start at boundaries measured from the Unix epoch, never overlap, and skip boundaries missed during a run. A failed run is logged and later runs continue. Cancellation while waiting is checked at least every 15 seconds; a running callback must cooperate with cancellation. `SetTimeout` must be called before opening a driver transaction.

## Storage

The main module registers the `mem`, `file`, `json` and `yaml` storage
drivers. The example imports `github.com/metadata-driven/mdd/driver/mysql`
to register the MySQL driver.

To use PostgreSQL, register its driver in your application.

```go
import _ "github.com/metadata-driven/mdd/driver/postgres"
```

Set the source's connection URL in your metadata.

```yaml
sources:
  - name: main
    conn: 'postgres://shop@localhost:5432/shop'
```

The driver also accepts `postgresql://`. See the [PostgreSQL guide](docs/runtime.md#postgresql)
for database creation, storage types and full-text search.

SQLite is a [separate Go module](driver/sqlite/go.mod)
using the pure-Go `modernc.org/sqlite` driver. When using SQLite, install and
import `github.com/metadata-driven/mdd/driver/sqlite` and check its `go.mod`
for the Go version requirement.

Choose a source using its connection string in metadata. Driver capabilities and database restrictions can differ, including support for indexes and full-text queries. See the [runtime reference](docs/runtime.md) and the driver packages for configuration and details.

## Further reading

- [MDD metadata specification](https://github.com/metadata-driven/spec/blob/main/specification.md) and its [canonical example](https://github.com/metadata-driven/spec/blob/main/examples/canonical.yaml)
- [Go runtime reference](docs/runtime.md) and [local metadata format reference](docs/metadata-format.md)
- [Example application and integration tests](tests/)
- [Go package documentation](https://pkg.go.dev/github.com/metadata-driven/mdd)

## License

MDD for Go is licensed under the [MIT License](LICENSE).
