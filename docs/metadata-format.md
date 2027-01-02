# Metadata configuration format

> **Status: local reference.** The current specification and canonical
> configuration example live in [metadata-driven/spec](https://github.com/metadata-driven/spec).

The metadata document describes an application as a set of logical models,
their attributes, queryable sets, presentation metadata, storage sources,
indexes, and predefined data. It is an application model rather than a
database-only schema.

The Go parser fixture is [`meta/testdata/config.yaml`](../meta/testdata/config.yaml).

## Design principles

- Metadata is model-centered. Attributes, indexes, and predefined items
  stay with their owning model. Enums may be declared at the root, within a
  model, or inline on an attribute.
- Logical models are independent from physical storage. One logical model may
  be assembled from attributes stored in several sources.
- A model describes one element. Its `set` property names the queryable
  population of those elements. A collection is a materialized attribute value.
- Repeated objects are YAML sequences. Their declaration order is preserved.
- An item may declare an explicit `id` alongside `name`. Otherwise its one-based
  sequence position is used as its effective ID.
- `kind` is normalized by the parser and is not normally written by an author.
- Stable machine names and user-facing presentation expressions are separate.

## Document structure

```yaml
# MDD (Metadata-Driven Development) configuration
# Application models, data structures, storage and presentation.
# https://github.com/metadata-driven/spec
mdd: 1.0
revision: 1.1.1

name: test-app
title: My Test App
description: Comprehensive metadata configuration example
icon: 🧩

vars: {}
domains: []
enums: []
models: []
sources: []
```

| Field | Meaning |
| --- | --- |
| `mdd` | Optional MDD format version. Defaults to the parser's current format version. |
| `revision` | Optional configuration revision. Defaults to `1.0.0`. |
| `name` | Optional stable application name. Defaults to `project`. |
| `title` | Optional application display title. |
| `description` | Optional application description. |
| `icon` | Optional application icon. |
| `options` | Optional application settings as defined in [Common metadata object](#common-metadata-object). |
| `vars` | Optional mapping of application-defined variables. |
| `domains` | Optional logical classifications referenced by models and attributes. |
| `enums` | Ordered root enum declarations. |
| `models` | Ordered root model declarations. A model can also declare [submodels](#submodels). |
| `sources` | Ordered declarations of storage, search, file, API, composite, or other data backends. |

The order of top-level mapping keys has no meaning. The order of models,
attributes, enums, enum values, indexes, and predefined items is preserved and
may be used by editors and generators. For an item without an explicit `id`,
this order also determines its effective ID.

### Format and configuration revision

`Config.FormatVersion()` returns the effective `mdd` string in `major.minor`
form. The Go parser defaults to `1.0` and accepts any `1.x` format.
Both `mdd: 1.10` and `mdd: "1.10"` preserve the trailing zero.

`Config.Revision()` returns a `meta.Revision` in `major.schema.minor` form.
It defaults to `1.0.0`. Authors may use `0.x.x` during development.
Use `meta.ParseRevision(s)` to parse a revision outside a YAML document.
For a configuration with `revision: 2.15.37`, the accessors return the
following values.

```go
rev := config.Revision()
rev.Major()  // 2 (uint64), selected by the author
rev.Schema() // "2.15", the storage schema across all sources
rev.String() // "2.15.37", the full configuration revision

major, schema, minor := rev.Parts() // 2, 15, 37 (uint64)
```

When saving changes, use the first applicable method and write the result
of `String()` to the root `revision` field. Each method returns a new value.

| Change | Method | Result from `2.15.37` |
| --- | --- | --- |
| Author requests a new major release | `rev.NextMajor()` | `3.0.0` |
| Schema changes, including changes to columns, types or indexes | `rev.NextSchema()` | `2.16.0` |
| Other metadata changes, such as titles or icons | `rev.NextMinor()` | `2.15.38` |

Reading the file, reformatting YAML and editing application records leave
the revision unchanged.

### Application variables

`Config.Vars()` returns the top-level `vars` mapping as a `js.Object`, or `nil`
if `vars` is omitted or `null`. Values may be scalars, sequences, or nested
mappings with string keys.

## Common metadata object

Most named objects support the same presentation fields:

```yaml
name: stable_name
title: Human-readable title
description: Human-readable description
icon: 🔹
options:
  mysql:
    charset: utf8mb4
```

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | varies | Identifier inside the owning scope. Attribute groups can omit it. |
| `title` | no | Primary display value. When omitted or empty, defaults to the group label for attribute groups or the capitalized name otherwise. |
| `description` | no | Longer user-facing presentation. |
| `icon` | no | Icon name, emoji, URI, or provider-specific icon value. |
| `options` | no | Arbitrary JSON-compatible settings for schema builders and drivers. |

`options` is available on every metadata node. MDD preserves its nested values
without interpreting provider-specific keys. Schema builders may copy the
object into the corresponding `dbschema` object for consumption by a driver.

`title`, `description`, and `icon` are strings. At the document root, they are
literal values describing the application. On a model, the literal values
describe the model definition. The model's `to_title`, `to_description`, and
`to_icon` fields describe a particular instance. Attributes can use templates
directly in their presentation fields.

Template syntax, including delimiters, expressions, variable and method names,
and their case sensitivity, is outside this specification. These rules depend
on the template engine chosen by an implementation. The examples below and
elsewhere in this document use one possible syntax for illustration; they do
not prescribe that syntax. They illustrate the Go template engine
[xtpl](https://github.com/goldic/xtpl) configured with `{{...}}` delimiters; other
template engines may be used:

```yaml
to_title: '{{login}}'
to_description: '{{display_name}}'
to_icon: '{{type.icon}}'
```

The metadata parser stores template expressions as strings without interpreting
or validating their language. An implementation may compile templates when an
application opens and evaluates them in the appropriate runtime context.

The object kind determines the evaluation context and how a renderer uses the
result. Objects without an element context, such as projects and sources,
normally use literal presentation values.

`name` is never a template expression. When `title` is missing or requires a runtime context
that is unavailable, a renderer can humanize `name` to produce a label
(`valid_for_user_type` becomes `Valid for user type`). Other missing common
presentation fields are empty.

A template language may provide fallback operators. UI or control metadata may
override presentation for a particular UI.

Names should use lowercase `snake_case`. Renaming a `name` changes metadata
identity and may require a migration. Presentation fields may change without
changing identity.

Names must be unique inside their owning scope. The parser does not infer
singular or plural variants; irregular pairs such as `person` and `people` must be
written explicitly.

## Names, sets, and paths

Model names are singular. Set names are normally plural:

```yaml
models:
  - name: user
    set: users
```

`user` identifies the model and its value type. `users` is the value of the
model's `set` property and is used as a query root. It is not a metadata object
or path. A language binding may derive `User` from `user`; no separate Go model
name is required in the metadata.

The Go parser checks that names within each binding scope produce distinct
Go fields. For example, `capUSD` and `cap_usd` both produce `CapUSD` and
cannot be attributes of the same model. An attribute and its enum can share
a name because they belong to separate scopes.

Metadata lookup treats the set name as an alias for its model:

```text
Lookup("user")  -> model user
Lookup("users") -> model user
```

Both calls return the same model object. The alias does not change `Path()`, so
the second result still has the canonical path `user` and kind `model`.

In the Go API, `Node.String()` returns the display title. Use `Path()` to read
the canonical path. Formatting a node with `%#v` also prints that path through
`GoString()`.

Canonical logical paths include:

| Node                        | Path or expression      |
|-----------------------------|-------------------------|
| Model                       | `user`                  |
| Model set name (not a path) | `users`                 |
| Attribute                   | `user.login`, `user.type` |
| Attribute group             | `user.groups.group_1`   |
| Root enum type              | `status`                |
| Model-scoped enum type      | `user.type`             |
| Enum item                   | `user.type.admin`       |
| Predefined model item       | `user.super_admin`      |
| Named index                 | `user.indexes.location` |

Model and attribute paths use singular model identities. Queries use the set
name stored on the target model:

```text
type: user
from(users)
```

Model paths use singular model names at every level. A set alias can share
its spelling with the path of a set attribute.
`db1.users` is a physical provider concern, and `users` is only a query name.

## Attribute groups

Attribute groups organize presentation in an editor and can supply a shared
storage source. A group is declared inside `attrs` and contains its attributes
in a nested `attrs` list:

```yaml
models:
  - name: user
    attrs:
      - name: created
        type: datetime

      - group: General
        icon: 👤
        description: Basic user information
        attrs:
          - name: login
            type: string(25)

          - name: avatar
            type: file
```

Groups are metadata nodes with `KindGroup` and a path such as
`user.groups.group_1`. Their attributes remain direct children of the model:
`user.login` has `user` as its parent, and is the same object in both
`Model.Attrs()` and `Group.Attrs()`. Groups are included in `Model.Children()`;
their `Children()` are empty because they do not own the attributes. Group and
attribute order follows the YAML declaration. Ungrouped attributes, including
implicit identifiers, remain in `Model.Attrs()` and may be shown on a default
tab by an editor.

The presence of `group` in a model's `attrs` list declares a group, even
when the entry also has a `name`. Its string value supplies the display
title unless a nonempty `title` overrides it. If both are empty, the usual
capitalized name fallback applies. Labels may repeat and may contain spaces.
Groups also support `icon`, `description`, `options`, and `source`.

An explicit `name` must be a unique local identifier among the model's
groups. The parser reserves all explicit group names, then assigns unnamed
groups `group_1`, `group_2`, and so on in declaration order, skipping reserved
names. Use an explicit name for a stable path across reordering. For example,
this group has path `user.groups.activity` in the `user` model and appears
as “Current session”:

```yaml
- group: Activity
  name: activity
  title: Current session
  icon: 🟢
  attrs:
    - name: online
      type: bool
```

Groups cannot nest. Attribute names cannot contain dots and must be unique
across the model, including all groups.

## Domains

Domains classify models and attributes by subject area. Their metadata paths
are based on the model and attribute names.

```yaml
domains:
  - name: shop
    title: Shop
    icon: 🛒

  - name: game
    title: Game
    icon: 🎮
```

A model and each of its attributes can declare domain references as a single
name or an ordered list of names. `domains: game` is equivalent to
`domains: [game]`.

```yaml
models:
  - name: user
    domains: [shop, game]
    attrs:
      - name: login
        type: string

      - name: score
        type: int
        domains: game
```

The parser resolves either form to a list of domain objects declared at the
document root. An attribute that omits `domains` inherits the list from its
model declaration. An explicit value replaces that default for the attribute,
and `domains: []` gives the attribute no domain membership. In this example,
`user.login` belongs to both domains and `user.score` belongs to `game`.

## Sources

A source is an abstract data provider. It may represent a relational database,
key-value store, memory database, file system, HTTP API, website, blockchain,
search engine, or another storage mechanism.

```yaml
sources:
  - name: db1
    title: Main database
    description: Primary application storage
    icon: 🗄️
    conn: 'mysql://app@/test_app?create'

  - name: realtime
    title: Realtime storage
    conn: 'redis:localhost:6379/0'
```

`conn` is an opaque provider connection string. Its scheme selects or assists
in selecting the appropriate adapter. Credentials and deployment-specific
values may later be supplied through an external configuration mechanism.

For the MySQL driver, the `create` query option creates the named database if
it is missing, before applying the model schema. Use `?create` or
`?create=true` to enable it. Omit the option or use `?create=false` to disable
it. Creation requires the MySQL `CREATE` privilege. New databases use
`utf8mb4` with `utf8mb4_unicode_ci`. Native MySQL DSN parameters such as
`charset` continue to configure the connection.

The [PostgreSQL driver](runtime.md#postgresql) accepts `postgres://` and
`postgresql://` URLs. For example, `postgres://app@localhost:5432/test_app?create`
creates `test_app` if it is missing. Omit `create` to require an existing database.

A source declaration itself has no fixed physical shape. Its adapter may combine
several resources, such as a database and an internal cache, and may eventually
reference other sources. Source composition is intentionally not specified yet.

### Authoritative storage

`Config.DefaultSource()` returns the first declaration in `sources`, or `nil`
when the list is absent or empty. Memory sources generated for enums are outside
the declared list.

Root models inherit the document's default source. Submodels inherit the
enclosing model's source.
`model.source` overrides it:

```yaml
- name: user
  source: db1
```

`Group.Source()` returns the group's declared source or the model's effective
source. A grouped attribute inherits the group's effective source. An ungrouped
attribute inherits the model's effective source. Either may declare its own
`source`:

```yaml
- name: online
  type: bool
  source: realtime
```

The effective source is:

```text
attribute.source ?? group.source ?? model.source ?? enclosing model source ?? document default source
```

This allows one logical `user` value and one logical `users` set to be assembled
from physical records in several sources. Every physical fragment uses the same
logical identifier. Cross-source reads, writes, consistency, and transactions
depend on runtime and provider capabilities.

## Models

A model describes one logical element:

```yaml
models:
  - name: user
    title: User
    description: Application user
    icon: 👤
    to_title: '{{login}}'
    to_description: '{{UID}} @{{login}} ({{display_name}})'
    to_icon: '{{type.icon}}'
    source: db1

    domains: [shop, game]

    set: users
    set_title: Users
    set_description: All application users
    set_icon: 👥

    attrs: []
    models: []
    enums: []
    indexes: []
    items: []
```

### Model fields

| Field | Meaning |
| --- | --- |
| Common fields | Model definition metadata. `title`, `description`, and `icon` are literal strings. |
| `previous_name` | Optional former model name for a configuration transition. |
| `to_title` | Optional instance title, as a literal or a template. |
| `to_description` | Optional instance description, as a literal or a template. |
| `to_icon` | Optional instance icon, as a literal or a template. |
| `source` | Default authoritative source. |
| `domains` | Domain name or ordered list of names. Provides the default for attributes. |
| `set` | Local set name. Defaults to `name` when omitted, empty, or `null`. |
| `previous_set` | Optional former effective set name for a storage rename. |
| `set_title` | Set title. When omitted or empty, defaults to the local set name with its first letter capitalized. |
| `set_description` | Set description. |
| `set_icon` | Set icon. |
| `attrs` | Ordered attribute declarations. |
| `models` | Ordered [submodel declarations](#submodels). |
| `enums` | Ordered enum declarations scoped to this model. |
| `indexes` | Ordered compound or external index declarations. |
| `items` | Ordered predefined records with fields fixed by metadata. |

`set`, `set_title`, `set_description`, and `set_icon` are ordinary model
properties. They do not create a nested or synthetic metadata object. An editor
may group them visually without changing the metadata graph.

### Submodels

An order can declare its lines inline on a set attribute. The outer
`name` identifies the field and the local set. The inner `name` identifies
the row model. The parser derives the attribute type `set<order.line>`.

```yaml
models:
  - name: order
    set: orders
    attrs:
      - name: lines
        title: Order lines
        model:
          name: line
          attrs:
            - name: position
              type: int

            - name: quantity
              type: int
```

The equivalent named form places the row model under `models`. Both forms
produce ordinary models, references, indexes and queryable set attributes.

```yaml
models:
  - name: order
    set: orders
    attrs:
      - name: lines
        title: Order lines
        type: set<order.line>

    models:
      - name: line
        set: lines
        attrs:
          - name: position
            type: int

          - name: quantity
            type: int
```

In the named form, the entire `lines` field is optional. If absent, the
parser appends it after the declared attributes using the model's set title,
description and icon. An explicit field keeps its position, group and
presentation and must have the matching set type. An inline declaration
may specify `type` or `model.set` only if it agrees with the inferred value.
Named and inline declarations share one model namespace.

The parser prefixes each model and set with the enclosing model's full
path. A named model's local set defaults to its local name. Submodels can
nest recursively. For example, the owner of `order.line.adjustment` has
type `order.line`. Each submodel inherits its enclosing model's source
unless it declares a source of its own.

| Name | Meaning |
| --- | --- |
| `order.line` | Model path and reference type for a line. |
| `order.line.id` | Identifier unique across all lines of this model. |
| `order.line.owner` | Generated, stored, writable reference of type `order`. |
| `order.lines` | Set attribute on an order and set alias for the line model. |
| `from(order.lines)` | Query root for lines across all orders. |

The parser reserves the attribute name `owner` on submodels. It generates
a regular index on `[owner]` unless a regular or unique index in the same
source already starts with `owner`. Explicit column order and single-field
index shorthand retain their usual meaning. For example, a unique index
on `[owner, position]` permits position 1 in different orders. A unique
index on `position` alone makes that position unique across all orders.

Every set attribute whose element type is an immediate submodel of the
declaring model implicitly filters on the current record's ID. No `query`
is required. Additional conditions, ordering and limits apply to that
record's rows. For example, a second field on `order` can select lines
with multiple units.

```yaml
- name: bulk_lines
  type: set<order.line>
  query: 'where(quantity>1) order(position)'
```

For order 42 the effective query includes both `quantity>1` and `owner=42`.
The standalone query root remains available for reports across orders.
Applications decide how to validate owner references, handle reassignment
and remove related rows when deleting a record.

In Go, `Config.Models()` and `Config.Enums()` return only root declarations.
`Model.Models()` and `Model.Enums()` return the model's direct declarations,
named first and then inline in attribute order. `Config.AllModels()` visits
the entire tree in depth-first order, parents before their children.
`Config.AllEnums()` lists root enums first, then the enums of each model
in `AllModels()` order.

`Model("order.line")`,
`Type("order.line")` and `Lookup("order.lines")` return the model.
`Attr("order.lines")` returns the set attribute, including when the local
model name and set name coincide.

### Element presentation

Use `title`, `description`, and `icon` to display the model definition in a type
selector or metadata browser. Use `set_title`, `set_description`, and
`set_icon` to display the queryable set.

An instance uses `to_title`, `to_description`, and `to_icon`. Each field can
be a literal or a template.

```yaml
to_title: '{{login}}'
to_icon: '{{type.icon}}'
to_description: '{{UID}} @{{login}} ({{display_name}})'
```

Templates are evaluated in the context of the current model instance. Access to
its attributes, references, and methods depends on the template implementation.

Use `to_description` for details about the instance, such as its status or
last update time. Omit it when the title provides enough context. Use the
model's `description` for information about the type.

When `to_title` is omitted or empty, the Go runtime selects one title expression
when it builds the model's schema. It chooses `{{title}}` for a declared stored
scalar string `title` attribute, then `{{name}}` for a `name` attribute of the same
type, and `{{UID}}` when neither qualifies. The same configured text parser
compiles default and explicit title expressions. The template result supplies
the title, including an empty string.

With the default parser, `{{UID}}` returns the model path and ID, as in
`user-123`, and can write a new record to assign its ID. The title is empty if no
ID is available.

When `to_description` or `to_icon` is omitted or empty, the corresponding
instance value is empty.

### Identifiers

The parser automatically adds an `id` attribute to every
model. The name `id` is reserved in `attrs`. Queries, templates, and
indexes can use the generated attribute. Model references store the target
record's ID.

The parser reserves the `id` type for the generated identifier. Declared
attributes, including those inside groups, must not use `id` or `id[]`.
Use a model name for a reference, such as `payment_method`, or append
`[]` for a list of references. Use `int` or `string` for an external
identifier that has no corresponding model.

IDs use signed 64-bit integers (`int64` in Go). Stored records, predefined
model items and enum items have positive IDs. Zero identifies a new record
before the driver assigns its ID and represents an unset reference.
Negative IDs are invalid.

## Attributes

Attributes are declared as an ordered list:

```yaml
attrs:
  - name: login
    title: Login
    type: string(25)
    required: true
    index: regular

  - name: bio
    title: Biography
    type: string
    multiline: true
```

### Attribute fields

| Field | Meaning |
| --- | --- |
| Common fields | Attribute identity and presentation. |
| `previous_name` | Optional former name of the attribute within its owning model. |
| `type` | Complete value type expression. The parser infers the set type of an inline model. Otherwise the default is `string(255)` when omitted or `null`. Use `string` to leave the length unspecified. |
| `model` | Inline [submodel](#submodels) declaration. |
| `default_value` | Optional literal assigned when a new element is created. |
| `format` | Optional type-specific input and display pattern. |
| `unit` | Optional trailing-unit presentation. |
| `btn` | Optional ordered array of input action names. |
| `multiline` | Optional boolean. Uses a multiline control such as a `textarea` for a text input. Defaults to `false`. |
| `required` | Optional boolean. Requires a nonempty value when the input is submitted. Defaults to `true` for attributes in a unique index and to `false` otherwise. |
| `source` | Authoritative source override. |
| `domains` | Optional domain name or ordered list of names. Defaults to the model declaration's domains. |
| `index` | Shorthand single-attribute index type (`regular`, `unique`, or `fulltext`). |
| `lookup` | Query used to present selectable candidates for a model reference. |
| `query` | Query used to compute a `set<T>` value. |
| `items` | Values declared by an inline `enum` or `enum[]`. |

### Initial attribute values

```yaml
attrs:
  - name: active
    type: bool
    default_value: true

  - name: currency
    type: currency
    default_value: usd

  - name: manager
    type: user
    default_value: super_admin

  - name: tags
    type: string[]
    default_value: [new]
```

`default_value` follows the same rules as [predefined item data](#predefined-items).
Use the local item name for an enum value or a predefined record.
Collections take a sequence of values.
Strings are literal, including any template delimiters. Omitting the field
or setting it to `null` leaves the attribute unset.

Each new element receives its own copy before it is returned to the caller
or displayed in a form. Explicit assignments override the initial value,
including `false`, `0`, `""` and `[]`. Clearing a field never reapplies the
default. Existing records, predefined item initialization and storage schema
defaults are unaffected.

The generated `id`, queryable sets and automatic timestamps cannot declare
`default_value`.

`meta.Attribute.DefaultValue()` returns the declared literal or `nil`.
The runtime resolves references and converts the literal to its storage
representation when preparing the application.

### Automatic timestamps

An element model may declare scalar `datetime` attributes named `created` and
`updated`. The runtime fills an empty `created` value when the element is first
written, before `OnNew`, and leaves an explicitly supplied value unchanged. It
sets `updated` to the current time before `OnCommit` for every new or changed
element. Attributes with these names and other types have no automatic behavior.

### Attribute input presentation

An attribute uses the same presentation fields directly. In a generated input,
`title` is the input caption; the standard renderer uses it as a placeholder or
floating label. `description` is supporting or help text, `icon` is the leading
adornment, and `unit` is the trailing adornment (the right side in a
left-to-right interface).

The optional `btn` array lists action names in display order. For example,
`btn: [clear, pick]` requests controls to clear a value and open the picker
for its type. A string attribute can use `btn: [pick-icon]` to request an
icon picker regardless of the attribute name. The editor defines the actions,
their appearance and their defaults for each type. An explicit list replaces
those defaults. Use `btn: []` to omit extra buttons. A button does not change
the attribute's type, validation rules or write permissions.

`multiline: true` allows line breaks in text inputs for strings, JSON, and
collections edited as JSON. Specialized controls such as reference and file
pickers retain their usual behavior. The attribute keeps its declared type and
length.

`required: true` makes an editor reject an empty submitted value, including
missing values, whitespace-only text, empty collections or JSON objects, empty
files, and unselected references. Boolean `false` and numeric zero are valid
values. The default applies to each attribute in a unique index, including an
index declared with `index: unique` and a compound unique index. An explicit
`required: false` allows empty input while the index still enforces uniqueness.

```yaml
- name: currency
  title: Currency
  type: enum
  items:
    - name: usd
      title: USD
      icon: '$'

    - name: eur
      title: EUR
      icon: '€'

- name: amount
  title: 'Enter amount in {{currency.title}}'
  description: 'Order amount in {{currency.title}}'
  icon: '{{currency.icon}}'
  unit: '{{currency.title}}'
  type: number(12,2)
  format: '#,##0.00'
```

Attribute presentation fields are evaluated against the current owning model
element, so they can follow peer attributes and references. Literal values are
valid: `unit: 'kg'` describes a fixed unit without another property.
In Go, `meta.Attribute.Unit()` returns the declared expression. MDD compiles
the expression when opening the application, and `Attribute.Unit()` renders
the compiled template against the current owning object.

If `title` is absent or cannot be evaluated without an element, metadata tools
use the humanized attribute name as its definition label. An absent or empty
`icon` renders no leading adornment; an absent or empty `unit` renders no
trailing adornment.

The model layer deliberately does not distinguish a general field label from a
field placeholder. If a UI needs both, or needs different captions, that is a
view/control-level override rather than a second attribute property.

`format` describes the textual representation of the value inside the input;
`unit` is a separate UI adornment and is never appended to the stored value.
A unit or currency that affects calculations, validation, or conversion must
also exist as model data. `unit` only derives its user-facing representation.

The authoring format normally omits `kind`. The parser infers it:

| Type or structure | Normalized kind |
| --- | --- |
| Scalar, reference, or `T[]` | `KindAttr` |
| `enum` or `enum[]` declaration | `KindAttr` for the field and `KindEnum` for its type |
| `set<T>` | `KindSet` |

## Renaming tables and columns

Use a model's `previous_set` to rename a storage table and a stored attribute's
`previous_name` to rename its column. Set `previous_set` to the former effective
set name, including a name that previously defaulted to the model's `name`.

```yaml
models:
  - name: user
    set: accounts
    previous_set: users
    attrs:
      - name: display_name
        previous_name: nickname
        type: string(50)
```

Renames apply within each storage source. Queries and references use the
current names. A model's `previous_name` records the former logical model name.
See [storage schema renames](runtime.md#storage-schema-renames) for driver behavior.

## Type expressions

Cardinality is part of `type`; there is no separate `multiple`, `type_kind`, or
`is_collection` property.

```text
scalar              string
reference           user
materialized list   user[]
set                 set<user>
inline enum         enum
inline enum list    enum[]
```

The intended grammar is:

```text
type          = atom | atom "[]" | "set<" reference ">"
atom          = scalar | model-path | enum-path | "enum"
reference     = model-path | enum-path
```

`set<enum>` is not a valid inline declaration. A queryable view of an existing
enum uses its path, for example `set<user.type>`.
`bool`, `json`, and `file` attributes are scalar: `bool[]`, `json[]`, and `file[]` are not supported. Binary attributes may be collections, for example `binary[]`.

### Scalar types

| Type | Meaning |
| --- | --- |
| `bool` | Boolean value. |
| `int` | Signed integer. |
| `number` | Exact numeric value with provider defaults. |
| `number(p)` | Exact numeric value with precision `p` and scale `0`. Equivalent to `number(p,0)`. |
| `number(p,s)` | Exact numeric value with precision and scale. |
| `datetime` | Date and time value. |
| `string` | String with provider defaults. |
| `string(n)` | String with a maximum length of `n` characters; `0` means no declared length limit. |
| `binary` | Binary data represented as an in-memory byte sequence, without a declared length limit. |
| `binary(n)` | Binary data with a maximum length of `n` bytes; `0` means no declared length limit. |
| `file` | Binary data accessed through a stream. |
| `json` | JSON-compatible structured value. |

For parameterized `number` types, precision is the total number of decimal
digits and must be positive. Scale is the number of fractional digits and must
be between zero and precision, inclusive.

Attribute length limits are specified by the author. The metadata format does not
impose a universal maximum; providers and databases may impose their own limits.

Examples:

```yaml
- name: active
  type: bool

- name: amount
  type: number(12,6)

- name: units
  type: number(15)

- name: birthday
  type: datetime
  format: 'dd.MM.yyyy'

- name: created
  type: datetime

- name: login
  type: string(25)
```

### Input and display formats

`format` is a type-specific pattern used by generated fields to render a value
and parse user input. It does not change the logical type, precision, storage,
or business meaning of an attribute.

Date-time and decimal patterns use Unicode/CLDR syntax:

```yaml
- name: birthday
  type: datetime
  format: 'dd.MM.yyyy'

- name: created
  type: datetime
  format: 'dd.MM.yyyy HH:mm:ss'

- name: amount
  type: number(12,2)
  format: '#,##0.00'

- name: ratio
  type: number(8,4)
  format: '0.00%'
```

Date-time patterns are case-sensitive: `MM` means month, while `mm` means
minute. Common fields include `yyyy`, `MM`, `dd`, `HH`, `mm`, and `ss`.
Decimal patterns use `0` for a required digit, `#` for an optional digit, `,`
for grouping, and `.` for the decimal position. Runtime locale determines the
localized decimal and grouping symbols.

A `datetime` pattern containing only date fields may produce a date-only input,
while the normalized value remains `datetime`. Units and currency suffixes are
provided separately through `unit`, not encoded in `format`.

Formats should be quoted in YAML, especially number patterns beginning with
`#`. An absent `format` uses the runtime default for the value type and locale.
Invalid or type-incompatible patterns are configuration errors.

String masks, validation expressions, widget choice, timezone conversion,
and collection layout are separate concerns and are not defined by `format`.

### Model references

A model name is also its reference type:

```yaml
- name: manager
  type: user
```

The runtime exposes a `user` reference. A storage adapter persists the target
model's identifier and resolves it through model metadata.

### Materialized collections

The postfix `[]` creates a finite value stored as one logical attribute:

```yaml
- name: best_friends
  type: user[]

- name: tags
  type: string[]

- name: checksums
  type: binary[]
```

Its physical representation may be an array, JSON value, serialized blob, or a
provider-native equivalent. When binary collections are stored as JSON, each
byte sequence is represented as a base64 string. The length of `binary(n)[]`
applies to each byte sequence, not to the encoded string or the number of items. It is not a queryable set.

### Set attributes

`set<T>` represents a potentially large or unbounded queryable result:

```yaml
- name: orders
  type: set<order>
  query: 'from(orders) where(user={{id}}) order(ts)'
```

It is not stored as one attribute value. The runtime exposes query/set behavior
rather than a materialized `T[]` value.

In the canonical configuration, `order` is an ordinary root model with the
`orders` set name and a stored `user` reference. `user.orders` is a filtered
set over that population; it does not declare another storage object or imply
ownership semantics.

When `query` is absent, the root is inferred from the target model.
A set selects the complete population unless it targets an immediate
[submodel](#submodels) of the declaring model.

```yaml
- name: all_orders
  type: set<order>
```

This normalizes to `from(orders)`. Both complete and filtered sets have
`KindSet`.

## Item identity

Every object declared in an `items` sequence has a required `name` and an
effective identifier. An optional `id` sits alongside `name`.

```yaml
items:
  - name: admin
    id: 10
    title: Administrator

  - name: user
    title: User
```

`name` is the stable metadata and code identifier. It participates in paths
such as `user.type.admin` and in readable assignments such as `type: admin`.
If `id` is omitted, normalization assigns the item's one-based position in its
own sequence. The first item receives `1`, the second receives `2`, and so on.

```text
effective_id(items[i]) = items[i].id if present, otherwise int64(i + 1)
```

An explicit ID does not affect the positional IDs of other items, and the
normalizer never searches for the next unused value. It validates uniqueness
after every effective ID has been calculated.

`name` and an explicit `id` are literal values. An explicit `id` must be a
positive integer. Effective IDs must be unique in their `items` scope, even
when explicit and derived IDs are mixed. An item name must be unique among
children that share the same flattened metadata scope.

Changing `name` changes metadata paths and generated names. Reordering items,
or inserting or removing an item before one with a derived ID, changes that
item's data identity and may require a migration. Items whose order may change,
or whose IDs have already been persisted, should therefore declare `id`
explicitly.

Different enums may reuse the same IDs. A readable enum assignment is
resolved by `name`, while a storage adapter persists the effective ID.

For a predefined model item, the effective ID supplies the record
identifier. It must be unique in the model's canonical set. Reserve
these IDs in persistent storage. Bootstrap uses an existing record with the
same ID as the predefined item. Normalized item metadata exposes the effective
ID even when the raw YAML omitted the `id` key.

In Go, `Model.Predefined()` returns `[]meta.PredefinedItem` in declaration
order. Each record has kind `KindPredefinedItem` and exposes its fields
through `Data()`. `Enum.Items()` returns `[]meta.EnumItem` in declaration order.
Each enum value has kind `KindEnumItem`. Both expose `ID() int64`. Use
`Kind()` to distinguish the two when working with a generic metadata node.

## Enumerations

An enumeration defines an ordered set of values. The parser represents each
root, model, or inline declaration as a `KindEnum` node. The enum node owns its
`items` and has predefined string attributes `name`, `title`, `description`,
and `icon`. These metadata attributes use the memory source.

### Named enums

The root `enums` sequence defines types such as `status`. A model's `enums`
sequence defines types such as `user.type`. Append the item name to the type
path to address a value, for example `status.done` or `user.type.admin`.
References to a model-scoped enum use the qualified path, including from
attributes of the owning model.

```yaml
enums:
  - name: status
    title: Statuses
    items:
      - name: created

      - name: done

      - name: canceled

models:
  - name: user
    enums:
      - name: type
        title: Account types
        items:
          - name: admin
            title: Administrator

    attrs:
      - name: type
        title: Current account type
        type: user.type

      - name: status
        type: status
```

A named enum requires a `name` and accepts its own common metadata fields.
Its optional `items` sequence follows the [item identity rules](#item-identity).
The name is a single type path segment. It starts with a lowercase ASCII
letter and may contain lowercase ASCII letters, digits, and underscores.
Singular names are conventional. Root enum names must be distinct from model
names, model set names, primitive names, and the reserved token `enum`.

The parser collects all enum definitions before resolving attribute types.
Within a model, named and inline declarations share the type namespace. Two
such declarations of `user.type` are an error. Attributes have their own
namespace, so the named enum and the attribute `user.type` can coexist.

In Go, `Type("user.type")` and `Enum("user.type")` return the enum definition.
`Attr("user.type")` returns the field. The generic `Lookup("user.type")` resolves
to the enum at this shared path. `Type` and `Enum` give exact paths precedence.
A short name selects the first match in `Types()` or `AllEnums()` order, respectively.
Root enums precede model-scoped enums, which follow `AllModels()` order.
The YAML `type` field uses the full path of a model-scoped enum, such as
`type: user.type`. Its values use local names, such as `default_value: admin`.

`EnumItem("user.type.admin")` returns the enum value as a `meta.EnumItem`.
The enum portion may also use a short name, as in `EnumItem("type.admin")`.
On the `user.type` enum, `Item("admin")` and `Item("user.type.admin")` return
the same value. `Item` returns nil for a path belonging to another enum.
`ItemByID(id)` looks up a numeric ID. Both methods return the same nodes as
`Items()`, or nil if the value is absent. `Items()` returns values in
declaration order.

In Go, `info := attr.Type()` describes the value type or, for a collection or
set, its element type. Exactly one of `info.Primitive`, `info.Model`, and
`info.Enum` is set. It refers to the same node as `info.Node`.
Use `IsPrimitive()`, `IsModel()`, or `IsEnum()` to check the type.
`IsRef()` covers both models and enums. For either kind of reference,
`PrimitiveTypeName()` returns an empty string.

`StorageType()` returns the primitive name for a stored value or a collection
element. Model and enum references use `id`. For example, `user[]` returns
`id` even when the driver stores the collection as JSON. A queryable
`set<user>` returns an empty string because it has no stored value.

`Attr` also follows attribute references. If `user.orders` targets
`order`, then `user.orders.account`, `user.order.account`, and `order.account`
resolve to the same attribute. A declared field takes precedence over an
alias based on the reference's target model name.

### Inline enums

An attribute declared with `type: enum` or `type: enum[]` creates a separate
model-scoped enum node at the attribute's path. Presentation fields on the
inline declaration describe the field, and the enum's title defaults to its
name with the first letter capitalized. Moving the same `items` sequence to a
named declaration inside the same model preserves the enum path, item paths,
and effective IDs.

#### Scalar enum

```yaml
- name: type
  title: User type
  type: enum
  items:
    - name: admin
      title: Administrator
      icon: 🤠

    - name: user
      title: User
      icon: 👤

    - name: guest
      title: Guest
      icon: 👻
```

This declaration creates the enum type `user.type` and items such as
`user.type.admin`.

#### Enum collection

```yaml
- name: permissions
  title: Permissions
  type: enum[]
  items:
    - name: manage_users
      title: Manage users

    - name: manage_orders
      title: Manage orders
```

The declared enum type is `user.permissions`; the attribute value type is
`user.permissions[]`.

### Enum reuse

An attribute can use a root or model-scoped enum by its type path:

```yaml
- name: status
  type: status

- name: previous_type
  type: user.type

- name: inherited_permissions
  type: user.permissions[]
```

On an attribute, `items` belongs to the inline declaration forms `enum` and
`enum[]`. An attribute that references an existing enum uses the values from
that enum definition.

## Lookups and queries

### Reference lookup

`lookup` restricts or orders the candidates offered for a model reference:

```yaml
- name: manager
  type: user
  lookup: 'from(users) order(login)'
```

It does not compute the stored value of `manager`. Enum candidates come from
the enum's `items` in declaration order.

### Collection membership in queries

Use `&=` to require **all** supplied values or `|=` to require **at least one**:

```text
from(users) where(permissions &= manage_users, manage_orders)
from(users) where(permissions |= manage_users, manage_orders)
```

The first query matches users with both permissions; the second matches users
with either permission or both. Additional collection elements do not affect
a match. A single value checks membership with either operator. Empty
collections never match, and duplicate candidates do not affect the result.

Both operators require a collection field and at least one candidate. An empty
candidate list or a scalar field is an error. Use `=` with a list to match a
scalar field against any listed value. For reference and enum collections,
candidates identify elements of the corresponding model or enum. Both operators
test element membership, not substring matching or equality of the whole
collection. Query execution remains subject to provider support.

### Set query

`query` computes a `set<T>` attribute:

```yaml
- name: orders
  type: set<order>
  query: 'from(orders) where(user={{id}}) order(ts)'
```

For a model, `from(...)` names its effective set. A submodel qualifies the
local set name with the enclosing model path, as in `from(order.lines)`.
For an enum, use the enum type path. The query
parser treats the source name as a single token: ASCII letters, digits,
underscores, hyphens, and dots are allowed; slashes are not. It does not split
the name at dots. No set metadata node is created. A query template in an
attribute is evaluated in the context of the model instance that owns the
attribute. The template syntax in the examples is illustrative.

When `set<T>` has one unambiguous canonical set, `from(...)` may be omitted:

```yaml
- name: recent_orders
  type: set<order>
  query: 'where(user={{id}}) order(ts)'
```

The declared query is preserved. For [submodel sets](#submodels), the
effective query also includes the owner filter. In this example, `orders` from
`order.set` is the default source. An explicit `from(...)` is required when
the query name cannot be inferred.

The query grammar shown here is preliminary. Regardless of its eventual parser,
the query result must be compatible with the declared `set<T>` type.

The [xquery reference](../xquery/spec.md#cursor) describes cursor pagination
in the Go runtime.

## Predefined items

`items` on a model declares records identified by stable IDs. A
named item resolves to the same record as a lookup by its ID in the model's
set within the active application context.

```yaml
items:
  - name: super_admin
    id: 1
    title: Super administrator
    description: Built-in administrator account
    icon: 👑
    data:
      login: root
      active: true
      type: admin
      permissions: [manage_users, manage_orders]
```

The metadata path is `user.super_admin`. Its explicit `id` is both the stable
item ID and the value of the model identifier. The explicit ID preserves its
identity when the item moves within the sequence.

Bootstrap inserts the record when needed and writes only the attributes
present in `data`, in their respective sources. For an existing record,
omitted attributes retain their stored values. On insertion they receive their
storage defaults. The runtime may read attributes declared in `data` directly
from metadata. Those attributes and the ID are read-only. Application
operations can read and update omitted attributes through the model's normal
storage and transaction rules. Predefined records are protected from deletion
through the ordinary model API.

In `default_value` and `items[].data`, the attribute type determines which
enum or model owns each item. Use only the item's local `name` for both
scalar values and collection entries. Qualified paths are invalid here.
A model reference can also point directly to a record by numeric ID.

```text
manager: super_admin
    -> user.super_admin

type: admin
    -> user.type.admin

permissions: [manage_users, manage_orders]
    -> user.permissions.manage_users
    -> user.permissions.manage_orders
```

Use canonical paths such as `user.super_admin` and `user.type.admin` for
metadata lookup outside an attribute assignment. In Go,
`attr.Type().ResolveItemID(value)` resolves one assignment value to its ID.

## Indexes

| Type | Meaning |
| --- | --- |
| `regular` | General-purpose index. Default for explicit declarations. |
| `unique` | Enforces uniqueness of the indexed values in the index's source. |
| `fulltext` | Full-text search over attributes. |

A unique index over multiple attributes enforces uniqueness of the value tuple
across records. Individual attribute values may repeat.

### Single-attribute shorthand

```yaml
- name: login
  type: string
  index: unique
```

The `index` field normalizes to a single-attribute index of the specified type
in the attribute's effective source. Omit `index` when no shorthand index is
needed. A matching explicit index on the same attribute, of the same type and
in the same effective source, takes precedence.

### Explicit indexes

```yaml
indexes:
  - attrs: [type, active]

  - name: location
    source: realtime
    attrs: [latitude, longitude]

  - name: search
    type: fulltext
    source: search
    attrs: [login, display_name]
```

| Field | Required | Meaning |
| --- | --- | --- |
| `attrs` | yes | Ordered model attribute names. |
| `name` | no | Stable model-local index name. |
| `type` | no | `regular` (default), `unique`, or `fulltext`. |
| `source` | no | Native or derived index target. |

A `session` model can require each `sid` to be unique within its `host`.

```yaml
indexes:
  - type: unique
    attrs: [host, sid]
```

Attribute order is significant. `[latitude, longitude]` and
`[longitude, latitude]` describe different indexes.

Index declarations may refer to stored attributes of any type, including JSON
and collections. Provider or database capabilities determine which index types
and attribute types can be implemented; unsupported combinations are reported
by the provider.

When `name` is omitted, normalization joins the ordered attribute names with
underscores. It adds `_unique` for a unique index and `_fulltext` for a
full-text index. For example, an index on `login` is named `login`,
`login_unique`, or `login_fulltext`, depending on its type.

Without `source`, the index is created in the common effective source of its
attributes. An explicit different source, such as `search`, describes a derived
index that the runtime or provider integration must keep synchronized.
The Go runtime rejects indexes whose target table does not already contain
every indexed column, except for the driver-managed `id`.

## Normalization and validation

A conforming parser or compiler should:

1. Preserve the order of every declared sequence.
2. Require unique names inside each scope. Collect named and inline
   [submodels](#submodels) before resolving types. Generate owner references
   and missing set attributes before resolving indexes and queries.
3. Reject declared attributes named `id` or typed `id` or `id[]`, including
   grouped attributes. Add the system attribute `id` of type `id` to every model.
4. Derive a missing item ID from its one-based sequence position; validate the
   uniqueness and type compatibility of every effective ID.
5. Resolve all domain, source, model, enum, attribute, index, and model-set-name
   references without creating set metadata nodes.
6. Resolve model references through the target model's generated identifier.
7. Normalize `enum` and `enum[]` to attributes that reference separate
   model-local enum type nodes.
8. Read enum `items` from a named `enums` entry or an inline `enum` or
   `enum[]` attribute declaration.
9. Normalize the attribute's `index` shorthand to explicit index metadata.
10. Resolve source inheritance and each attribute's effective domains.
11. Validate an attribute format's syntax and compatibility with its value type.
12. Validate predefined values and attribute defaults against their declared types.
13. Preserve presentation expressions as strings without interpreting or
    validating the template language in metadata.
14. Permit `unit` only on attributes.
15. Validate query result types when executing the query.
16. Require an explicit or unambiguously inferable query root at execution.
17. Let the selected provider validate its ability to implement or materialize
    requested indexes and cross-source behavior.

## Canonical syntax decisions

The following metadata syntax choices are intentionally canonical. The
template expressions shown in `to_title` and `unit` are illustrative only:

```yaml
type: user[]          # not []user or user.collection
type: set<user>       # queryable set, not a stored collection
type: enum[]          # inline enum collection

type: datetime        # one temporal value type
format: 'dd.MM.yyyy'  # concrete input and display pattern

title: User           # model definition title
to_title: '{{login}}'    # literal or computed instance title
set: users            # ordinary model property; creates no metadata node
set_title: Users

unit: '{{currency.title}}'

items:
  - name: super_admin
    id: 1             # optional, keeps the ID stable when items are reordered
```

The format uses a scalar `set` name and expresses cardinality through `type`.

## Implementation status

A complete query compiler and provider capability checks still require runtime
and storage adapters.
