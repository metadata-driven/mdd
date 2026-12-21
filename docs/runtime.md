# Runtime and example

The root `mdd` package provides `Application`, `Context`, `Object` and the
`Set[T]` query. `Open` converts metadata to driver schemas, opens the sources,
and initializes configured items. Import a driver package to register its
connection scheme; the memory driver is registered by default.

Applications that use SQLite can import `github.com/metadata-driven/mdd/driver/sqlite`
for its registration side effect. The SQLite module requires Go 1.26.0. The
root module requires Go 1.24.0.

From the repository root, run the root and SQLite tests separately.

```sh
GOWORK=off go test ./...
(cd driver/sqlite && GOWORK=off go test ./...)
```

The root suite includes MySQL tests that expect a local `testdb` database.

## IDs

The Go API uses `int64` for record IDs, references, enum IDs and cursors.
Stored records and declared items have positive IDs. A new record starts
with ID zero. Passing zero to `Transaction.Set` requests a generated ID.
Zero also represents an unset reference or the start of a query.
Negative IDs and cursors are invalid.

Regenerate model bindings with `go generate ./models` after updating MDD.
Custom drivers and application callbacks must use `int64` for IDs and
`[]int64` for lists of IDs.

PostgreSQL and MySQL store IDs and references in signed `bigint` columns.
The MySQL driver ignores integer display widths when comparing schema types,
while preserving signedness and other type attributes.
SQLite uses `INTEGER`. Before opening an incompatible schema, check that all
IDs fit in a signed 64-bit integer. Migrate the ID and reference columns
while preserving primary keys and automatic ID generation. SQLite reference columns need a
`CHECK` that requires non-negative integer storage. Rebuild tables missing
that constraint before using `Increment` on references, since SQLite can
promote an overflowing integer sum to `REAL`.

## PostgreSQL

Import `github.com/metadata-driven/mdd/driver/postgres` for its registration
side effect. The driver is part of the root module and uses `github.com/lib/pq`.

```yaml
sources:
  - name: main
    conn: 'postgres://shop@localhost:5432/shop?create'
```

Both `postgres://` and `postgresql://` accept PostgreSQL connection options
such as `sslmode` and `search_path`. By default the database must already exist.
With `?create` or `?create=true`, the driver connects to the maintenance database
`postgres` and creates the requested database if missing. The role needs
permission to connect to `postgres` and the `CREATEDB` privilege to create a database.

On open, the driver creates missing tables and columns in the current schema
and reconciles its own indexes. It leaves extra columns in place. If a stored
column has an incompatible type, migrate the column before reopening the source.

A `bigserial` primary key generates positive IDs. The driver skips IDs already
used by explicit inserts. Decimals use `numeric`, UTC timestamps use
`timestamptz`, binary values and files use `bytea`, and JSON and collections
use `jsonb`. Files load on first read inside the transaction.

Regular and unique indexes use B-tree. A `fulltext` index on string columns
uses GIN with the `simple` text search configuration. For a full-text index
on `book` and `instructions`, query the same expression in column order.

```go
orders := ctx.Orders().WhereSQL(
    "to_tsvector('simple', j0.book || ' ' || j0.instructions) @@ plainto_tsquery('simple', $1)",
    "Paris")
```

The structured `~` operator performs a case-sensitive substring search.

## Storage schema renames

On opening a source, MDD passes the model's `previous_set` as
`driver.Table.PreviousName` for each of its storage tables. A stored attribute's
`previous_name` becomes `driver.Column.PreviousName`. Applications that build
driver schemas directly can set these fields themselves.

An empty previous name leaves normal schema reconciliation in effect. When
only the old object exists, the driver renames it and preserves its values and
record IDs. When only the current name exists, the rename has nothing to do.
When both are absent, the driver initializes the current object as usual.
When both exist, the driver returns an error. In record-based storage, column
conflicts are checked per record. Keep a former name free from other
declarations while it is used for a rename.

MySQL, PostgreSQL and SQLite rename tables and columns before reconciling indexes.
PostgreSQL and SQLite apply the schema changes in one transaction. MySQL DDL commits each
statement, so reopening with the same configuration can resume the migration
after a later operation fails. The JSON and YAML drivers rewrite the database
document. The `file` driver updates record fields and separately stored file
values before moving the table directory. Reopening with the same configuration
resumes an interrupted directory migration. The `mem` driver renames entries in
an initial snapshot and preserves its ID sequences.

## Generate Go models

From the MDD repository, pass the directory containing the model package and
its `meta.yaml` to the generator.

```sh
go run ./cmd/modelgen ./path/to/models
```

The generator reuses the existing Go package name, or derives it from the
directory name. It creates missing model structs, registrations, typed set
methods on `Context`, and attribute accessors. It also generates a method on
`Context` for each predefined model item.

The generator embeds the YAML in `meta.go` and binds four package variables
during initialization.

```go
var Meta = meta.MustParseYAML(mddMetaYAML).Bind(&Models, &Enums, &Domains, &Sources)
```

- `Models.User.Login` is an attribute. Each model embeds `meta.Model` and
  exposes all its attributes, including `ID`.
- `Enums.Currency.USD` is a root enum value. `Enums.Order.Status.Placed` is
  a model-scoped value. Both have type `meta.EnumItem`.
- `Domains.Shop` and `Sources.Main` reference the corresponding domain and
  storage source. Sources include the memory source used for enums.

`Bind` returns the configuration and panics if a binding fails. If you own
the `Meta` declaration, include the same `Bind` call in its initializer.
Both `Bind` and the generator derive Go field names from the metadata. For
example, `capUSD` maps to `CapUSD`. `meta.ParseYAML` rejects two attributes
such as `capUSD` and `cap_usd` in the same model because both map to `CapUSD`.
Rename one of the attributes in the YAML to resolve the conflict.

The generator also creates missing `Context` and `App` declarations,
`NewApp() (*App, error)` and `(*Context).App() *App`. `NewApp` opens the
application using `Meta`.

The generator reads declarations across the package, so a method can live in
a separate file from its model. New predefined model item methods extend the
group that starts with the model's set accessor on `Context`. Existing
getter and setter groups are extended in place. Accessors for
`set<T>` attributes join the model's getter group. Commented-out methods stay
disabled.
New model types get commented examples of `OnNew`, `OnDelete`, `OnCommit`, and
`OnAfterCommit`. Uncomment a hook and edit it like any hand-written method.

A trailing `// mdd:generated` lets subsequent runs update that declaration.
Regeneration refreshes the fields of each marked binding struct and removes
obsolete marked accessors, predefined item methods and model registrations.
It also removes generated enum variables and deletes `enums.go` if only the
package clause remains. Update callers to use `Enums` when regenerating an
existing package. Remove the marker to take ownership of a declaration.
The generator formats files it edits.

The generated API uses the `id` supplied automatically for every model.
A queryable attribute targets a model's canonical set.

## Application and context

An application owns its connections. Use `app.Execute` to run work in a typed
context. The application manages the context and its
[transactions](#transactions). Objects and sets are bound to that context and
must not be used after it closes. A context and its objects are not intended
for concurrent use. Sets are mutable. `Where`, `Filter`, `SetOrder`, `SetLimit`,
and `SetCursor` update the receiver and return it for chaining. `Limit()` returns
the configured limit. Zero means unlimited.
`Where(name, op, values...)` adds a
condition; `Filter(name, values...)` adds an equality condition. Multiple
conditions are combined with AND. For equality, multiple values are
alternatives; for inequality, the value must differ from all supplied values.
Model and enum arguments are converted to IDs. Use `SetOrder("amount-")` for
descending order and `SetOrder("amount+")` or `SetOrder("amount")` for ascending
order. Use a new set for an independent query. `First`, `Find`, `MustFind`, `FindBy`,
`FindOrAdd`, and `FindOrAddBy` do not change the set's query. `Add` creates a
record. `All` returns an `iter.Seq[*T]` that captures the query when `All` is
called and executes it when iteration starts. `AllFiltered(match)` captures
the query in the same way and calls `match` on each result during iteration.
The query's order, limit, and cursor apply before this check. Consume the
iterator before closing the context. Use `slices.Collect(set.All())` when a
slice is needed.
Drivers use `driver.Query` independently of the [`xquery`](../xquery) package. `Table` identifies
the table and `Index` optionally selects one of its indexes. `Filters` and
`Order` specify conditions and per-field ordering; `Limit` and `Cursor`
control pagination. When no explicit order is supplied, results follow the
selected index or the primary ID order. Equal sort values are ordered by ID,
using the direction of the last sort column. `Cursor` is the `int64` ID of
the last delivered record. Zero starts at the beginning of the query.
`Extra` is reserved for driver-specific queries; the current drivers reject it.
Driver `Fetch` calls `func(id int64, data []any) error` for each record.
`Fields` selects the values delivered in `data`, in the listed order. If
`Fields` is empty, `data` is nil. Each value uses its column's driver type,
including `driver.File` for a non-empty file read within the transaction.
The driver's `Fetch` returns an error. `Fetch` on `Set[T]` and `ObjectSet`
returns the set. To continue a list, take the last delivered record's ID and
pass it to `SetCursor` on the next request with the same filters and order.
A full page can be followed by an empty page.

MDD builds the table, column and index lookup maps after assembling all
models and before opening connections. Drivers read the completed schema.
When building a driver schema by hand, call `db.TableByName("")` once after
defining all tables, columns and indexes, before opening a connection.
Build a new schema when adding or renaming fields.

`Joins` adds left joins to tables in the same database. Each `QueryJoin` specifies
the parent `Source`, its local `Column`, the target `Table`, and the resulting
`Alias`. The source column must have type `TypeID` and is matched against the
target's primary `id`. An empty `Source` identifies the main table. Every join
declares a unique, nonempty alias, and its source must already be declared.
Aliases are opaque names. SQL drivers generate internal SQL aliases.

```go
query := &driver.Query{
    Table: "orders",
    Joins: []driver.QueryJoin{
        {QueryField: driver.QueryField{Column: "user"}, Table: "users", Alias: "buyer"},
        {QueryField: driver.QueryField{Source: "buyer", Column: "manager"}, Table: "users", Alias: "manager"},
    },
    Fields: []driver.QueryField{
        {Column: "amount"},
        {Source: "manager", Column: "name"},
    },
    Filters: []driver.QueryFilter{
        {QueryField: driver.QueryField{Source: "buyer", Column: "active"}, Op: driver.OpEqual, Values: []any{true}},
    },
    Order: []driver.QueryOrder{
        {QueryField: driver.QueryField{Source: "manager", Column: "name"}},
    },
}
```

`QueryJoin`, `QueryFilter`, and `QueryOrder` embed `QueryField`. Initialize
`Source` and `Column` inside `QueryField` in Go literals. In JSON, `source`
and `column` appear directly on each object. `Source` identifies a declared
alias, or the main table when empty. `Column` contains the local column name, including
names containing dots. A joined primary key uses its source alias and `Column: "id"`.
`Query.AddFilter` adds a filter on the main table. Missing references preserve
the main record and supply nil for selected joined fields. Filters apply after joining,
so comparisons against missing joined fields do not match. Ascending order places missing joined
fields first, and descending order places them last. Pagination and callbacks
use the main record's ID. Joins are supported by mem, JSON, YAML, file, MySQL,
PostgreSQL and SQLite drivers, with each driver's existing restrictions on filtering and ordering.

`Set.Query` adds conditions and ordering from an xquery expression. The set's
model is the default `from`, and `{{...}}` expressions are evaluated against the
application context. Existing conditions and ordering remain first; specified
nonzero limits and cursors replace the previous values. Use `SetLimit(0)` or
`SetCursor(0)` to clear them. Queries without `{{...}}` expressions are cached
per application schema and source. Sets share cached query elements and keep
their own query state when adding conditions or changing ordering.

Reference fields such as `user.manager.name` in `Set.Query`, `Filter`, `Where`,
`SetOrder`, `FindBy`, and `FindOrAddBy` are resolved through model metadata. A dot
always separates path components. The schema adds the
required joins with aliases `user` and `user.manager`, and uses
`Source: "user.manager", Column: "name"` for the field. Repeated paths share one
join. Every reference must be a single model reference stored in the model's primary table, and every
joined table must belong to the same database. `FindOrAdd` and `FindOrAddBy`
initialize the new object from equality filters on the main table.

```go
orders := ctx.Orders().Query("where(status=placed) order(ts desc)")
// Or construct a set directly:
orders = mdd.NewQuery[Order](ctx, "where(status=placed) order(ts desc)")
```

`&=` requires every listed element; `|=` requires at least one. Both operators
are only valid on collection fields. Use `=` for scalar fields:

```go
users := ctx.Users().Query("where(permissions &= manage_users, manage_orders)")
users = ctx.Users().WhereContainsAll("permissions", Enums.User.Permissions.ManageUsers, Enums.User.Permissions.ManageOrders)
users = ctx.Users().Query("where(permissions |= manage_users, manage_orders)")
users = ctx.Users().WhereContainsAny("permissions", Enums.User.Permissions.ManageUsers, Enums.User.Permissions.ManageOrders)
```

Both operators check JSON array elements, not substrings. Empty collections do
not match; an empty candidate list or a scalar field is an error. Model and enum
values are converted to IDs, while other values use the collection element type.
Both work through joined references, such as `where(user.tags |= featured, pinned)`.
`Where` also accepts the operator constants exposed by `mdd`, such as
`mdd.OpContainsAll` and `mdd.OpContainsAny`; string operators remain valid.
At the driver boundary, `driver.OpContainsAll` and `driver.OpContainsAny` accept
a nonempty list of scalar candidates for a JSON array column. IDs, references
and integers are `int64`, decimals are `json.Number`, and
strings, timestamps and base64-encoded binary values are `string` (a nil
binary value remains nil). MySQL uses
`JSON_CONTAINS` with the entire list for `&=` and one check per candidate
combined with OR for `|=`. PostgreSQL uses `jsonb` containment (`@>`) with
the entire list for `&=` and each candidate for `|=`. SQLite uses registered JSON comparison functions
that preserve integer precision. The mem, file, JSON and YAML drivers compare
decoded values in memory. No collection
index is implied. Callers constructing driver queries directly should supply
normalized values; drivers determine their supported operators and values.

`object.Attr(name)` returns an `*mdd.Attribute` bound to the object, or nil if
the name is unknown. `object.Attrs()` returns all attributes in metadata order.
`attr.Meta()` returns the definition, `attr.Value()` reads the stored value
(an ID or list of IDs for references), and `attr.SetValue(value)` delegates to
`object.Set(name, value)`. Use `attr.ObjectSet()` for a `set<T>` attribute. Like
the object, a bound attribute follows its transaction lifetime.

`attr.UID()` combines the canonical model path, record ID, and attribute
name, for example `user-3-name`. Use `ctx.AttrByUID(uid)` to resolve the UID
inside an execution context. `attr.Writable()` reports whether the field has
mutable storage. IDs, set attributes, and fields fixed in a predefined item's
`data` are read-only.

`attr.Lookup()` returns an `*mdd.ObjectSet` for a model reference. The set uses
the target model and evaluates any configured `lookup` against the owning
object. Callers can iterate or refine the set. `ObjectSet.Limit()` reports the
active limit, and `SetLimit(n)` replaces it. For an enum reference, use the
metadata enum's `Items()` method to get all declared values in order.

`object.NewAttrSet(name)` builds an `*mdd.ObjectSet` from the attribute's
metadata query in the object's transaction context. `mdd.AttrSet[T](object, name)`
builds a typed set in the same context.
It evaluates `{{...}}` expressions against the object using its Go methods and
stored attributes, parses the result with `xquery`, and translates its
filters, ordering, limit and cursor into a driver query. Each call creates an
independent set. Query fields may follow single model references, for example
`where(user.type=admin) order(user.manager.name)`. MDD resolves their paths from
the metadata and adds the required left joins. `Where`, `Filter`, `FindBy` and
`SetOrder` also accept these paths. Joins must stay within one database, and each
referenced field must be stored in its model's primary table. Collections,
computed query fields and `select` are not supported and cause a panic. The
chosen driver can impose additional query restrictions.

`object.MDDContext()` returns the object's base `*mdd.Context`. Use
`ctx.NewAttrSet(object, name)` when the owner belongs to that context.

Metadata stores template expressions as strings. The first `Application.Open`
for a configuration compiles and caches model `to_title`, `to_description`, and
`to_icon` templates and attribute `unit`, `query`, and `lookup` expressions. It
reports syntax errors with the metadata path and field. Applications can replace
`mdd.TemplateEngine.Text` and `mdd.TemplateEngine.Query` before opening. Both
default parsers use `{{...}}` for expressions and treat single braces as
literal text.

The default query template binds model objects by ID and enum items by
canonical path, independently of their `MarshalJSON` methods. For example,
when `type` holds the admin enum item, `where(type={{type}})` renders as
`where(type="user.type.admin")`. MDD resolves the path to an ID using the
field's enum. Use `{{type.Name}}` for the local name or `{{type.ID}}` for the
numeric ID.

Arrays and slices of references, including mixed `[]any` lists, apply these
rules to each element. A `*Set[T]` or `*ObjectSet` runs its query during
template evaluation and supplies the matching IDs. An empty set renders as
`[]`, so `where(id={{selection}})` matches no records. Nil values render as
`null`. Other values use standard JSON encoding.

The shared schema captures the configured parsers on the first `Open()`.
`Set.Query` expressions are compiled and cached on first use. Rendered set
queries are parsed when used, with the set as their default source.

A model's `title`, `description`, and `icon` describe the model definition.
`Object.String`, `Object.Description`, and `Object.Icon` evaluate its `to_title`,
`to_description`, and `to_icon` against the current record. The configured
`mdd.TemplateEngine.Text` parser compiles both explicit and default title
expressions.

When `to_title` is omitted or empty, the runtime selects one expression for the
model during schema initialization. It chooses `{{title}}` for a declared stored
scalar string `title` attribute, then `{{name}}` for a `name` attribute of the
same type, and `{{UID}}` when neither qualifies. The template result supplies the
title, including an empty string.

With the default parser, `{{UID}}` calls `Object.UID()` to return a value such as
`user-123`. This can write a new record to assign its ID. The title is empty if
no ID is available, as when the record was deleted before its first write. An
omitted or empty `to_description` or `to_icon` yields an empty string.

Expressions are resolved according to the configured template engine. They can
use computed values that have no corresponding metadata attribute. Query field
names outside template expressions continue to use metadata names.

```go
func (u *User) Orders() *mdd.Set[Order] {
    return mdd.AttrSet[Order](u, "orders")
}
```

The driver value contract uses `int64` for IDs and integers, `bool`,
`string`, `time.Time` in UTC with microsecond precision, `[]byte` for binary,
`driver.File` for files, and
decoded JSON values. Datetimes are truncated to microseconds before storage.
Decimal
values use base-10 strings, preserving precision; converting a floating-point
input cannot recover precision already lost by that input. JSON numbers use
`json.Number`. Collections are JSON arrays at the driver boundary. References
inside them are stored as IDs and resolved by `Attr`. Index support for
collections depends on the driver. Absent JSON, binary and file values are returned as nil.

SQLite stores decimal fields as `REAL` and returns them to MDD as decimal
strings rounded to the declared scale. It supports up to 10 total digits of
declared precision. A plain `number` uses precision 10 and scale 0. Decimal increments use
`round((value + delta) * 1e14) / 1e14`. Applications are responsible for
keeping values within the declared precision and scale.

MDD prepares `driver.QueryFilter.Values` before passing them to a driver. Scalar
filters use the column's normalized type; file filter values are read into
`[]byte`. JSON filter values can contain decoded JSON structures; drivers
determine which JSON operations they support. See `driver.QueryFilter` for the
filter value contract.

`driver.Cast(value, typ, isCollection)` normalizes a primitive or a collection
of elements with the given type. It panics on unsupported values. For a
collection, it returns a JSON-compatible `[]any`: numeric values are represented
as `json.Number`, dates as UTC strings, and binary values as base64 strings.
This keeps JSON numbers precise and lets drivers store the collection as JSON.
Both MDD and drivers can use this utility.

Model and set operations return values directly and panic on failures. `Find`,
`First`, `Last`, `FindBy` and `FindByID` return nil when no record matches;
`MustFind` panics with `mdd.ErrNotFound`. `Get` returns a lazy object for any
positive ID without checking the record; `Deleted` checks whether it exists.
`Commit` panics on failure. `app.Execute` catches panics, rolls back open
transactions, and returns the failure as an error to its caller.

Application-specific contexts embed `mdd.Context` by value. The
application embeds `mdd.Application[Context]` and is bound when opened:

```go
type App struct { mdd.Application[Context] }
type Context struct { mdd.Context }

func (ctx *Context) App() *App { return mdd.App[App](ctx) }

//go:embed meta.yaml
var metaYAML []byte

var Meta = meta.MustParseYAML(metaYAML).Bind(&Models, &Enums, &Domains, &Sources)

func NewApp() (*App, error) {
    return mdd.NewApp[App](Meta)
}

err := app.Execute(nil, func(ctx *Context) {
    // Use ctx here.
})
```

An optional `context.Context` can be passed as the first argument to control
cancellation. The context is committed on success and rolled back on panic.

The application implements `http.Handler`. Its `ServeHTTP(w, r)` runs your
context's `HandleHTTP()` method in a transaction. It sets `ctx.Request` to
`r`, uses `w` for output, and uses `r.Context()` for cancellation. If the
context type has no `HandleHTTP()` method, the application logs the error and
sends a 500 response before initializing the context.

```go
func (ctx *Context) HandleHTTP() {
    name := ctx.FormValue("name")
    if err := ctx.WriteText("Hello, " + name); err != nil {
        ctx.LogErr(err, "operation", "write response")
    }
}
```

Call `app.ListenAndServe(":8080")` to start an HTTP server with the application
as its handler. The call blocks while the server is running and logs any
server error. You can also pass the application to a mux or an `http.Server`.

`ctx.FormValue("name")` reads a form field or URL query parameter. The first
call parses the form, including multipart data, and later calls reuse it. A
parsing error causes a panic, so `app.ServeHTTP` rolls back the transaction and
logs the error. A missing field returns an empty string.
For multipart uploads, use `ctx.Request.FormFile("file")`. To decode a JSON
request, read `ctx.Request.Body`.

In an `Execute` callback, set `ctx.Request` directly and use `ctx.SetWriter(w)`
to choose the output. Pass `r.Context()` to `Execute` to use the request's
cancellation. If you construct a context directly, call `SetWriter` before
writing to it.

Pass the context itself to functions that accept an `http.ResponseWriter`.
Its `Header`, `WriteHeader`, and `Write` methods forward to the HTTP writer.
`WriteText(text)` and `WriteJSON(value)` set the content type and write the body.
They return write errors, and `WriteJSON` returns encoding errors before setting
headers or writing the body. The handler can roll back the transaction by
panicking with the error.

`app.ServeHTTP` logs execution errors. Before a final status or body write, it
sends the status from `mdd.HTTPStatusCode(err)` and the standard status text.
The default status is 500. After the response starts, the client keeps the
status and body already sent.

`ctx.SetWriter` also accepts a plain `io.Writer`. In that case `Header()` holds
local headers and `WriteHeader()` has no effect. A nil writer uses `os.Stdout`,
including in `Execute`. Output is written immediately, so a later rollback
cannot undo bytes already sent.

Call `ctx.SetTimeout(15 * time.Second)` before the first database transaction to
set a timeout for one `Execute` call, including a single `Cron` run. Calling it
again before a transaction opens replaces the timeout; the parent context's
earlier deadline still applies. Setting a timeout after opening a transaction
panics. MDD checks cancellation during database operations and before commit;
application code must cooperate with cancellation during its own work.

Applications use `slog.Default()` by default. Pass a `*slog.Logger` to
`app.SetLogger` to choose the handler, format, and minimum level.

```go
logger := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("app", "shop")
app.SetLogger(logger)
err := app.Execute(nil, func(ctx *Context) {
    ctx.Log("processing request", "user_id", userID)
})
```

`Log`, `LogWarn`, and `LogDebug` write messages at `Info`, `Warn`, and `Debug`
with optional structured attributes. Their formatted variants are `Logf`,
`LogfWarn`, and `LogfDebug`.

`LogErr` and `LogfErr` take an error as their first argument and log it at
`Error` with an `err` attribute. `LogErr` uses the error text as its message
and accepts additional attributes. `LogfErr` formats the message. Both methods
ignore a nil error.

```go
ctx.LogWarn("retrying request", "attempt", attempt)
ctx.LogfDebug("processed %d orders", count)
ctx.LogfErr(err, "failed to save order %d", orderID)
```

Each context inherits the application logger when it starts. `app.ServeHTTP`
sets the `[http]` log prefix and `app.Cron` sets `[cron]` before `OnInit()`.
`app.Execute` starts with an empty prefix. Use `ctx.SetLogPrefix` to set or
replace the prefix for one execution. The prefix starts the message from the
`Log` methods and from `ctx.Logger()`, including in JSON output.
Calling `ctx.SetLogPrefix("")` clears it.

```go
err := app.Execute(nil, func(ctx *Context) {
    ctx.SetLogPrefix("MOB")
    ctx.Log("sync completed") // The message is "[MOB] sync completed".
})
```

Use `ctx.SetLogger` to replace the logger for one context. To add fields while
keeping its existing attributes, use `ctx.SetLogger(ctx.Logger().With("user_id", userID))`.
Passing nil to `ctx.SetLogger` restores the inherited logger. Passing nil to
`app.SetLogger` restores `slog.Default()` for new contexts. Errors from `Open`,
`Close`, and transaction execution are logged at `Error` with an `err` attribute.

To trace MySQL or PostgreSQL statements, set `mysql.SQLTracer` or
`postgres.SQLTracer` to a `*slog.Logger`
with `Debug` enabled before using the driver. Statements are logged in the `sql`
attribute.

`ctx.App()` returns the original `*App`. The underlying transaction and
application links are internal to `mdd`.

`app.Cron` runs a callback in a new transaction at each period boundary:

```go
cronCtx, stopCron := context.WithCancel(context.Background())
done := make(chan struct{})
go func() {
    defer close(done)
    app.Cron(cronCtx, time.Minute, func(ctx *Context) {
        ctx.ProcessOrders()
    })
}()

// Stop the cron and wait for an active callback before closing the app.
stopCron()
<-done
```

`Cron` blocks until its context is canceled. The first run waits for the next
boundary, measured from the Unix epoch. Runs do not overlap; boundaries missed
while a callback is running are skipped. A failed transaction is logged and the
cron continues. A nonpositive period causes a panic. Canceling
the context prevents further runs; an active callback must handle cancellation
itself. Stop and wait for cron goroutines before closing the application.
While waiting for a boundary, cancellation is checked at least every 15 seconds.

Models embed the `mdd.Object` interface. Register each Go
model type and its metadata name at package initialization, then pass the
application context to `NewSet`:

```go
type User struct { mdd.Object }

var _ = mdd.RegisterModel[User](Meta, "user")

func (ctx *Context) Users() *mdd.Set[User] {
    return mdd.NewSet[User](ctx)
}

func (u *User) Context() *Context { return mdd.Ctx[Context](u) }
```

For tools that select models at runtime, `ctx.NewSet("user")` (or
`ctx.NewSet("users")`) returns an `*mdd.ObjectSet`. `Get` and `All` expose
records as `mdd.Object`, and `Fetch` takes a `func(mdd.Object)` callback.
The interface contains the original registered model when it implements
`mdd.Object`, or the runtime's private implementation otherwise. `set.Model()`
returns the model metadata, and `obj.Meta()` returns it for an individual record.

```go
ctx.NewSet("users").Filter("active", true).Fetch(func(user mdd.Object) {
    fmt.Println(user.UID(), user.Get("login"))
})

ctx.Users().Filter("active", true).Fetch(func(user *User) {
    fmt.Println(user.UID(), user.Login())
})
```

`Set[T]` uses the same query implementation and exposes records as `*T`.

`user.Context()` returns the original `*Context`. Calling a promoted method
requires an initialized model. The example models define nil-safe `ID` and
`Context` methods. Attribute getters implemented with `mdd.Attr` can be
chained through nil model pointers.

A nil context produces a nil set, and nil set read operations return zero values
or an empty iterator. The model's embedded interface points to the state owned
by the context. Models must be used through their original pointers rather than
copied by value.

A transaction context retains one model object per model type and record ID.
`Add`, `Get`, query results, and references return that same object during the
transaction, so pointer comparison is meaningful within it. Objects obtained
in different transactions are distinct. The context releases its cache when it
commits or rolls back; retained objects remain bound to the closed context.

Binary attributes are accessed as byte slices. File attributes return a lazy
`mdd.File`:

```go
func (u *User) Token() []byte {
    return mdd.Attr[[]byte](u, "token")
}

func (u *User) Avatar() mdd.File {
    return mdd.Attr[mdd.File](u, "avatar")
}

func (u *User) SetAvatar(value any) *User {
    return mdd.SetAttr(u, "avatar", value)
}
```

Read a non-nil file with `Read`, `io.ReadAll`, or `Bytes`. Close an opened file
before the transaction ends. The file is tied to its transaction; its source
may be opened again after reading or closing if it supports reopening.

Model registration associates a Go type with a metadata model for sets and
reference resolution. Models embed `mdd.Object` at any field position.
`RegisterModel` validates the embedded interface and caches its field path.
The factory uses that path to initialize new objects through reflection.
Additional fields retain their zero values.

`Object.Get(name)` reads model references as `mdd.Object` or `[]mdd.Object`,
and enum references as `mdd.EnumItem` or `[]mdd.EnumItem`. It also returns an
`*mdd.ObjectSet` for `set<T>` attributes. The attribute metadata identifies the
target, and a reference uses the registered concrete Go type when available.
`mdd.Attr[T]` can also read model references as `mdd.Object` or `[]mdd.Object`.
`NewSet[T]` requires a registered model type.

`mdd.SetAttr` updates an attribute and returns the same model, so typed model
setters can be chained. Assigning a scalar string beyond its declared character
limit returns HTTP 422 through `Execute`. See [Transactions](#transactions) for
when setters write to storage. Reading an attribute of a new object without an ID
returns nil when the attribute has not been set. Reading a buffered file
attribute of a saved object flushes it before returning a reader.

During a flush, pending non-file changes are merged into the object's cache.
File changes are read back from the driver. The cache retains the values sent
to the driver until commit or rollback, including when the database transforms
them.
Errors from a buffered write panic when it is flushed. File attributes accept
an `io.Reader`, `[]byte`, or string; binary attributes accept `[]byte` or string.
A nil model returns nil without writing.

`Object.Delete()` removes the object's records from its storage sources without
changing references in other objects. A reference to a deleted or missing record
keeps its ID; `Deleted()` reports true, `Get()` returns nil for stored attributes,
and `Attr[T]` returns the zero value. Setting a known deleted object panics with
`ErrNotFound`. `Deleted()` checks the primary source when the object's existence
is not already known in the current transaction. Its cached state is cleared on
commit and rollback. At the driver level, `Get` returns `driver.ErrNotFound` for
a missing record, while deleting one is a no-op.

`Object.UID()` joins the model path and object ID with a hyphen, as in `user-123`.
In a writable execution, it writes a new object to obtain its ID, just like `ID()`.
It returns an empty string when the object has no ID, including a nil object or
an object deleted before it was written.

`Object.IsNew()` reports whether `Add` created the object in the current
transaction, including a new object returned by `FindOrAdd` or `FindOrAddBy`.
It remains true after assigning an ID, flushing changes, or deleting the object, and throughout
`OnNew`, `OnCommit`, and `OnAfterCommit`. It becomes false when `Commit` or
`Rollback` completes. Existing and predefined objects return false.

```go
user := ctx.Users().FindOrAddBy("login", "alice")
if user.IsNew() {
    user.SetName("Alice")
}
```

### Tracking attribute changes

`obj.Changed(name)` and `attr.Changed()` return `(old any, changed bool)`.
They compare the current value with the value before the first assignment
in the transaction, including across intermediate writes. Changing a score
from 10 to 20 and then to 30 returns `10, true`. Restoring 10 returns
`nil, false`. An untouched field, the ID and a computed set also return
`nil, false`.

`obj.Changed(name)` resolves references like `obj.Get(name)`. For example,
the [sample user model](../tests/user.go) can save the previous enum item
in the same transaction.

```go
func (u *User) OnCommit() {
    if old, changed := u.Changed("type"); changed && !u.IsNew() {
        u.Set("previous_type", old)
    }
}
```

`attr.Changed()` returns stored values like `attr.Value()`, including IDs
for references. This hook logs selected fields after a successful commit.

```go
func (u *User) OnAfterCommit() {
    for _, name := range []string{"login", "name", "type"} {
        attr := u.Attr(name)
        if old, changed := attr.Changed(); changed {
            u.Context().Log("user field changed", "field", name, "old", old, "new", attr.Value())
        }
    }
}
```

New objects start with a nil original value for every field, including
fields initialized by metadata defaults. Use `IsNew()` to exclude initial
values. Tracking ends when the object is deleted or when `Commit` or
`Rollback` finishes. Direct driver writes bypass tracking.

Before overwriting an existing value, MDD can read its row to capture the
original. Replacing a file keeps its previous contents in memory until the
transaction ends. Calling `Changed` on a pending file reads its input and
keeps it available for the write.

### Initial values and timestamps

`Add()` applies [attribute defaults](metadata-format.md#initial-attribute-values)
in memory in both writable and read-only contexts. For example, with
`default_value: usd` on `order.currency`, the first call to `Currency()`
returns the USD enum item before the order has an ID.

```go
order := ctx.Orders().Add()
order.SetCurrency(Enums.Currency.EUR)
```

`FindOrAdd` and `FindOrAddBy` apply equality filters after these defaults
only when creating a record. Subsequent setters take precedence. The first
write includes the resulting values and runs `OnNew` after assigning the ID.

Use `meta.Attribute.IsCreated()` and `meta.Attribute.IsUpdated()` to identify
automatic timestamps. For a bound attribute, call `attr.Meta().IsCreated()`
or `attr.Meta().IsUpdated()`.

If a model declares a scalar `datetime` attribute named `created`, a new
object's empty value is filled with the current time before its first write and
`OnNew`. An explicitly supplied time is preserved. A scalar `datetime`
attribute named `updated` is set to the current time before `OnCommit` for each
new or changed object, including models without event handlers. Other types and
collections named `created` or `updated` are not filled automatically. Both
timestamps participate in the transaction and are discarded on rollback.

### Lifecycle hooks

Application context types can optionally define `OnInit()` and `OnCommit()`.
`OnInit` runs once after the context is initialized and before the `Execute`
callback. `OnCommit` runs once at the start of each commit, including an
explicit `Commit`, before pending changes are flushed and model `OnCommit`
hooks run. It can change or create objects; their model hooks run normally.
Calling `Commit` or `Rollback` recursively from `OnCommit` is not supported.
A panic in either hook is handled like a panic in the `Execute` callback.

Model types can optionally define `OnNew()`, `OnDelete()`, `OnCommit()`, and
`OnAfterCommit()` methods. `OnNew` runs when a new object receives its ID, after
its initial values are written. `OnDelete` runs immediately after an existing
object is deleted within the transaction. Its ID remains available, `Deleted()`
returns true, and its stored attributes return their zero values. It does not
run for missing objects or new objects that have not been written. Recursive
deletion of the same object during its `OnDelete` is ignored. `Set.Delete()`
invokes `OnDelete` for each object.

`OnCommit` runs once per commit for each new or changed object before the
underlying transactions are committed. Modified and deleted objects are tracked
in one queue, processed in order of their first change. Changes and new objects
created by the hooks are flushed, and newly changed objects receive their own
`OnCommit`. Objects deleted before their turn do not receive `OnCommit`.
Deleting an object runs its `OnDelete` immediately, even if its `OnCommit`
was already processed. A hook failure aborts the transaction; calling `Commit`
or `Rollback` recursively during commit is not supported.

`OnAfterCommit` runs once for each written or deleted object after all involved
transactions commit successfully. It can read cached attributes and execute
queries. Uncached attributes are read through new transactions, opened lazily
and rolled back after all callbacks. Cached file values are discarded before
the callbacks and read again because they belong to the completed transactions.
The remaining cache is cleared after the callbacks. Cached values reflect what
the original transaction read or wrote; later reads may observe newer database
state, but do not overwrite other cached attributes. The context cannot change
model data, commit, or roll back during the callbacks. A read transaction stays
open until all callbacks finish; drivers
that serialize transactions can block a nested `Execute` on the same source.
Panics are collected while remaining callbacks continue;
`Execute` returns an error identifying `OnAfterCommit` and the affected objects.
Wrapped errors can be inspected with `errors.Is` and `errors.As`. The transaction
has already committed and cannot be rolled back. When `Commit` is called
explicitly, it panics with that error. Callbacks are not guaranteed to run if
the process stops after commit.

`Set.Delete()` selects IDs using the current filters, ordering, limit and cursor,
then deletes the selected objects individually. References are not cascaded.

Unique indexes enforce uniqueness of the stored values, including defaults
for attributes that were not explicitly set. MySQL can index bounded binary
columns stored as VARBINARY, subject to its index limits. It cannot create a full
unique index over unbounded or large binary or file columns. MySQL stores
strings with a length of 1 to 1023 in VARCHAR; unbounded strings and strings
of at least 1024 characters use LONGTEXT and cannot be indexed by this driver.
The `mem`, `file`, JSON and YAML drivers reject indexes over file and JSON
columns (including collections) and check uniqueness by scanning records.

```go
func (o *Order) SetPaid(value bool) *Order { return mdd.SetAttr(o, "paid", value) }
order.SetPaid(true).SetAmount(42.50)
```

An enum value is a metadata node. The generator binds each value under
`Enums` and uses `mdd.EnumItem`, an alias of `meta.EnumItem`, in attribute
accessors.

```go
func (u *User) Type() mdd.EnumItem {
    return mdd.Attr[mdd.EnumItem](u, "type")
}

func (u *User) SetType(v mdd.EnumItem) *User {
    return mdd.SetAttr(u, "type", v)
}
```

Use `[]mdd.EnumItem` for collections. An enum attribute returns the same node
as `Meta.EnumItem` for the value, so `user.Type() == Enums.User.Type.Admin` compares
them directly within the same configuration. A missing scalar value returns
nil. The setter checks that each value belongs to the target enum and stores
its numeric ID. Enum IDs in persistent configurations should be explicit and
stable.

Model registrations belong to the specific `meta.Config`. Run registrations
and the first `Open()` for each configuration sequentially during startup,
before concurrent use. Registration panics for invalid paths, invalid types,
or conflicting registrations. The low-level metadata API accepts a Go struct
type, for example `model.Register(reflect.TypeFor[User]())`. For types bound
directly through this API, MDD validates the factory when `Open()` prepares
the schema.

Each predefined model item has a generated method that looks up its effective
ID in the model's set:

```go
func (ctx *Context) CurrencyBTC() *Currency { return ctx.Currencies().Get(1) }
```

Within one context, `ctx.CurrencyBTC()` and `ctx.Currencies().Get(1)` return
the same object. Like other model lookups, `Get` constructs or returns a
cached handle. Reading a field declared in the item's `data` uses metadata
without opening a driver transaction. Reading an omitted field uses the usual
lazy load and transaction cache. Omitted fields can be updated through
ordinary setters.

`Object.IsPredefined()` checks whether the object's ID is declared in the
model's `items`. Both lookup methods above return an object for which this
method reports true. The check uses metadata alone, and unsaved objects
without an ID return false.

`mdd` keeps one schema per parsed configuration. The schema retains fixed
fields and enum values. Each application owns its connections, and each
execution context owns its model objects and transactions.

`Set.FindBy` returns nil when no record matches. `First` and `Last` use the
query's ordering, limit and cursor. `FindOrAdd` returns the first match or
creates a record and initializes it from equality filters, using the first value
for each filter. Other operators do not assign values, and IDs are assigned by
the driver. `FindOrAddBy(name, val)` runs `FindOrAdd` with an additional equality
filter on the named field. Both methods perform a lookup followed by an insert
when no record matches. Concurrent transactions can both miss the lookup.

`Object.Set` accepts a model reference as a positive ID, a model instance,
zero, or nil. Use a model instance of the referenced type from the current
context. Setting a reference stores its ID without checking whether the
target record exists. For an enum attribute, pass a registered value of the
expected enum type from the same metadata configuration, or its integer ID.
Named Go integer types are accepted as IDs. Zero means unset. When reading an
enum attribute as a typed enum value, MDD resolves positive IDs against the
configured enum. The same rules apply to reference and enum collections.

A model method can then resolve a reference:

```go
func (o *Order) User() *User {
    return mdd.Attr[*User](o, "user")
}
```

`Attr` uses metadata to read scalar values, model references and collections.
For example, `mdd.Attr[[]string](user, "tags")` reads strings and
`mdd.Attr[[]*User](user, "friends")` resolves model references. The
requested Go model type must be registered for the model named by the
attribute. A null or zero reference returns nil. A nonzero reference returns a
lazy object, including when the record is missing; `Deleted` checks its primary
source. Attributes load their own source on first access and the object caches
the row. `Attr` returns its zero
value when passed a nil model. To make a model accessor nil-safe, pass the
model itself to the helper, not its embedded `Object` field:

```go
func (u *User) Login() string {
    return mdd.Attr[string](u, "login")
}
```

With nil-safe accessors, `order.User().Login()` returns an empty string when
there is no user. A nil context and nil set also allow chained reads such as
`order.User().Context().Users().First().Login()`. Methods on application model
wrappers must handle nil receivers explicitly when they call promoted methods.
A nil model
has no metadata, so the helper cannot validate attribute names or target types
in that case. Model methods that access fields or promoted methods directly
must handle nil themselves. Operations on a nil set return zero values; they do
not create records. `MustFind` still panics with `ErrNotFound`. Errors while
reading an existing model remain visible.

`tests` shows typed model wrappers and relationships using its embedded
configuration. Run the example checks with:

```sh
go test ./tests
```

The example uses memory storage, so its data lasts only for the life of the
application. Its configuration is a runnable subset of the larger metadata
example in `meta/testdata/config.yaml`.

On each application open, predefined records are initialized per source.
Driver `Set` creates a record with the specified ID when needed and updates
only fields explicitly supplied in `data`, including in secondary sources.
Other fields keep their values on existing records and receive storage defaults
on insertion. The ordinary model API protects predefined records from deletion.

File operations use a driver's streaming interface when
available and otherwise buffer the value in memory. Binary collections are
stored as JSON arrays of base64 strings and read as `[][]byte`. Boolean, JSON,
and file collections are not supported. SQLite, MySQL and PostgreSQL expose JSON numbers as `json.Number` when
reading raw values to preserve their precision.

Reserve predefined IDs for their declared items when using persistent storage.

`Object.Get` reads the driver row, including binary byte slices. Files are
returned as lazy readers.

## Transactions

### Read-only execution

Use `app.ExecuteReadOnly` to inspect a new or edited object without writing it.
The context reports `ctx.IsReadOnly() == true` before `OnInit` runs. Its mode
stays fixed until execution ends.

```go
err := app.ExecuteReadOnly(nil, func(ctx *Context) {
    order := ctx.NewSet("orders").Add()
    order.Set("paid", true)
    for user := range order.Attr("user").Lookup().All() {
        fmt.Println(user.String())
    }
})
```

Both typed and dynamic setters keep changes in memory. Reads on the same
object see them. Queries select stored rows, so unsaved objects do not appear
in a result set and filters use stored values. Lookup templates see the
owner's current field values. A new object has `IsNew() == true`, ID zero and
an empty UID. Lookup templates see the same ID. For a new owner,
`where(id != {{id}})` evaluates to `where(id != 0)`.

Read-only executions never flush writes or run `OnNew`, `OnDelete`, `OnCommit`
or `OnAfterCommit`. They roll back open read transactions on exit. Deleting
records, calling `Commit`, requesting raw transactions and executing driver-native
SQL (including `WhereSQL`) panic in read-only mode. The application returns an error
if the panic reaches `ExecuteReadOnly`. This guarantee covers operations through
the read-only context. Application code must guard external side effects separately.

### Writable execution

A context opens a separate driver transaction for each metadata source on
first use. `Object.Set` and typed model setters buffer changes for one object
at a time. Several calls on the same object can accumulate changes for the
same flush, even when the attributes are stored in different sources.

The context flushes pending changes before adding or changing another object,
reading an attribute that requires a storage read, or executing a query.
Allocating a new object's ID and committing also trigger a flush. Reads served
from the cache or from pending non-file values leave the buffer in place.

During a flush, MDD sends the changed fields together to each affected
source. For SQL sources, this is when the driver executes the `INSERT` or
`UPDATE` within its open transaction. Those writes remain subject to rollback
until the transaction commits.

When the callback returns normally, MDD commits in this order.

1. Run the context's `OnCommit` and flush pending writes. Run model
   `OnCommit` hooks, flushing additional changes after each hook.
2. Call `Commit` on each open driver transaction, one source at a time.
   The order of sources is unspecified.
3. Run model `OnAfterCommit` hooks once all driver commits succeed.

MySQL with InnoDB, PostgreSQL and SQLite report a `UNIQUE` index violation during the
`INSERT` or `UPDATE`. MDD panics on that error during the flush, before any
driver commit. If the panic reaches `app.Execute`, it rolls back the open
transactions and returns the error.

If a driver commit fails, any earlier source commits stay in effect.
Rollback can discard only the uncommitted work.

An explicit `ctx.Commit()` uses the same sequence and panics on error. If
you recover a write or commit panic inside the callback, use `ctx.Rollback()`
to discard pending writes and roll back transactions that are still open.

### Physical records

`ctx.RawTransaction(source)` returns the `driver.Transaction` that the context
uses for a named metadata source. Its operations use physical table and column
names and the types defined by the driver API.

```go
err := app.Execute(nil, func(ctx *Context) {
    tx := ctx.RawTransaction("main")
    if err := tx.Increment("orders", orderID, driver.DataObject{"attempts": int64(1)}); err != nil {
        panic(err)
    }
})
```

`RawTransaction` flushes pending model changes before returning the driver
transaction. If you stage more model changes, call `RawTransaction` again
before a driver operation that needs to see them. Direct writes affect the
selected source and bypass model validation, automatic timestamps, hooks, and
cache invalidation. Read through the driver transaction to see those writes
even when the context has cached a model value.

The context manages the transaction's lifetime. Use `ctx.Commit()` and
`ctx.Rollback()` to end it. `RawTransaction` is unavailable during
`OnAfterCommit`. Preparation failures panic, and driver operations return
errors. To abort `Execute` on a driver error, panic with it as in the example.

## Native SQL queries

MySQL, PostgreSQL and SQLite support SQL predicates on a regular set.

```go
orders := ctx.Orders().
    Filter("status", Enums.Order.Status.Placed).
    WhereSQL("j0.amount >= ? OR j0.amount < ?", minimum, refundThreshold).
    SetOrder("ts-").
    SetLimit(50)
```

Each `WhereSQL` call adds a parenthesized predicate with `AND`. Use physical
column names and `j0` as the stable alias of the model's primary table. Use
`?` placeholders and pass the values as separate arguments. Arguments use
the SQL driver's binding types. Structured filters, ordering, and pagination
continue to apply.

PostgreSQL also accepts `$1`, `$2` and so on. Number parameters from `$1`
in each `WhereSQL` call. When using the JSONB `?` operator with parameters,
use numbered placeholders, for example `WhereSQL("j0.parcel ? $1", "weight_g")`.

Use a full SQL query when you need to control joins, grouping, or other
clauses directly.

```go
orders := mdd.NewSQLQuery[Order](ctx,
    "SELECT id, amount FROM orders WHERE amount >= ? ORDER BY ts DESC, id DESC", minimum)

// Select the model by name at runtime.
dynamic := ctx.NewSQLQuery("orders",
    "SELECT id FROM orders WHERE amount >= ? ORDER BY ts DESC, id DESC", minimum)
```

The set's model supplies the primary table and storage source. The first SQL
column contains IDs from that table, with zero representing an absent object.
`IDs()` includes zero values, and model iteration yields `nil` for those rows.
Sets use only the first SQL column to build objects, in SQL result order.
For a raw SQL set, express filters, ordering, limits, and cursor predicates in the SQL
statement. Use `LIMIT 1` to cap the SQL result when calling `First()` or
`Exists()`. Use `DISTINCT` on IDs when joins can return the same object more
than once.

Structured queries always use `driver.Transaction.Fetch`, including when
`driver.Query.SQLFilters` contains native predicates. Raw SQL statements are
held by the set and sent directly to `driver.SQLTransaction.FetchSQL`. MySQL,
PostgreSQL and SQLite buffer results and close the SQL rows before invoking callbacks
in either method. Drivers without SQL support return
`driver.ErrSQLUnsupported` for SQL predicates and raw queries.

`ctx.RawSQLTransaction(source)` returns the context's raw driver transaction
with SQL support. MySQL, PostgreSQL and SQLite implement `driver.SQLTransaction`, which
provides both `FetchSQL` and `ExecSQL`. For other drivers,
`RawSQLTransaction` panics with `driver.ErrSQLUnsupported`.

`FetchSQL` calls `func(row []any) error` for each row. Values follow the SQL
column order and use Go types based on the SQL result types. Text is `string`,
binary data is `[]byte`, and `NULL` is `nil`. MySQL returns unsigned integers
as `uint64` and `DECIMAL` values as strings to preserve precision. PostgreSQL
returns `numeric` and `jsonb` as strings. Both drivers return `bigint` IDs as
`int64`. SQLite uses its storage types, including `int64` for `INTEGER` and
`float64` for `REAL`.
When several MDD types share a physical SQL type, as with SQLite booleans and
integers, `FetchSQL` uses the physical type.

You can retain row slices and use the same transaction inside the callback.
`driver.ErrBreak` stops delivery of the buffered rows successfully.

```go
tx := ctx.RawSQLTransaction("main")
if err := tx.FetchSQL("SELECT status, COUNT(*) FROM orders GROUP BY status", nil, func(row []any) error {
    fmt.Println(row[0], row[1])
    return nil
}); err != nil {
    panic(err)
}
```

```go
tx := ctx.RawSQLTransaction("main")
var affectedRows int64
if err := tx.ExecSQL("UPDATE orders SET amount = ? WHERE id = ?", []any{amount, orderID}, nil, &affectedRows); err != nil {
    panic(err)
}
```

`ExecSQL` accepts the SQL arguments as a slice and returns an error. Pass a
non-nil `*int64` for the last inserted ID or affected row count, and `nil` for
each result you want to skip. On PostgreSQL, requesting the last inserted ID
adds `RETURNING id` unless the statement already has a `RETURNING` clause.
The clause must return one integer ID per row that fits in `int64`. For several
rows, the driver returns the last ID and the number of rows returned.

Supply trusted SQL and pass values as parameters.
As with other raw writes, model hooks and cache invalidation are bypassed. The
database's transaction rules apply, including any implicit commits for DDL.
