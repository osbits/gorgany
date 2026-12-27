# Changelog

All notable changes to the gorgany framework.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased]

## [2.10.3] - 2026-12-27

A security release. The Postgres driver has a fix for an SQL injection, a rate limiter counts the requests in
a batch as those of the client that sent it, and `read_only` and `external_schema` find writes that they
missed. No API is removed, and no database migration is needed. Read the
[2.10.3 migration guide](MIGRATION_v2.md#61-upgrading-to-v2103) if your application uses `BulkController`, or
SQL of your own on a datasource with `read_only` or `external_schema`.

### Security

- pgx 5.14.1, for an SQL injection in its simple protocol
  ([GHSA-m6r9-8553-h4xj](https://github.com/jackc/pgx/security/advisories/GHSA-m6r9-8553-h4xj)). It concerns
  a Postgres datasource with `prefer_simple_protocol: true` and SQL of your own in which an `E'...'` string
  goes on on the next line. The framework renders no such string.
- A rate limiter counts the requests in a batch of `BulkController` as those of the client that sent the
  batch. They reach the application from its own address, so all clients shared one limit: one of them could
  use it up for the others, and had a second one beside its own. If `http.security.trustedProxies` had the
  loopback address and the application could also be reached without the proxy, the client could even choose
  the address, with a header. `message.Request().IP()` is the client's address in such a request too, and was
  `127.0.0.1`. **Upgrade note:** read the [migration guide](MIGRATION_v2.md#61-upgrading-to-v2103) if your
  code allows something to `127.0.0.1`, or if several instances answer the requests of a batch, where nothing
  changes until `app.server.host` leads to the instance itself.
- `read_only` and `external_schema` find a write or a DDL statement in more places. They ended some comments,
  names, numbers and literals elsewhere than the engine does, so that a `DELETE` or a `DROP` after it was not
  seen: on Postgres after an `E'...'` string that goes on on the next line, `@` or `#` before a `$$`, and a
  character such as a zero-width space in a name; on MySQL after a carriage return in a comment,
  `/*!99999 ... */`, `1.e--`, and `"..."` under `ANSI_QUOTES`; on SQL Server after `--(*` and `$--`, which open
  no comment there, and in `1eDELETE`, which is a number and a statement; on all of them after a form feed in
  a comment. This concerns SQL that you write yourself: what the query builder renders has none of this. Both
  are still a safety net, and only the rights of the database user are a guarantee. **Upgrade note:** a few
  harmless statements are refused too. The [migration guide](MIGRATION_v2.md#61-upgrading-to-v2103) has them.

### Fixed

- `read_only` and `external_schema` accept an `E'...'` string that goes on on the next line and has a `\'`
  there. It was refused as unterminated.
- `LangMiddleware` serves a route without `{lang}` if `i18n.lang.default` is not set. It redirected the
  request to the same address, for ever.
- `LangMiddleware` keeps the query: `/en/news?page=2` leads to `/news?page=2`, and led to `/news`. A route
  that has `{lang}` further back, such as `/shop/{lang}/news`, is served. It was redirected to a path without
  its first letters.

## [2.10.2] - 2026-12-26

A security release. A request that was bound to a struct with a `model.File` could make the application read
or delete a file outside `resource/public`. The framework is also built and tested with Go 1.27.5 now. No API
is removed, applications still need only Go 1.26, and neither configuration nor a database migration is
needed. Read the [2.10.2 migration guide](MIGRATION_v2.md#60-upgrading-to-v2102) if your application stores
files outside `resource/public`, or calls `Writer` of a file.

### Security

- A `model.File` stays in `resource/public`. Its path and name went into the name of the file as they came,
  so with `../` in them it was any file that the process may read, write or delete. A request can set both:
  JSON for every `model.File` in the struct that it is bound to, and a query or a form for one in a list and
  for one that is embedded itself. If your code then read, measured, moved or deleted that file, the request
  chose which one. This was also true of a path that your code passes to `Write`. Such a file has no
  `FullPath` now, and it cannot be read, measured, written or deleted. **Upgrade note:** an application that
  stores files elsewhere with a path such as `../private` has to change. Read the
  [migration guide](MIGRATION_v2.md#60-upgrading-to-v2102).
- The name of an upload starts with 26 random characters. It was the time and a number below 10000, and who
  knows the name of a file in `resource/public` can fetch it.

### Fixed

- `Writer` of a `model.File` and of an upload can be written to, and replaces the content as `Write` does. It
  opened the file for reading, so that every write failed. **Upgrade note:** it empties the file, or creates
  it, as soon as you call it. Use `Read` if your code reads from what it returns, and `IsExists` if it only
  looks whether the file is there.
- `Write` creates the folder for a name that has one in it, such as `2026/a.txt`. It was an error.

### Changed

- The framework is built and tested with Go 1.27.5. Applications still need Go 1.26 or later, and nothing
  changes for one that stays there: Go does not use the `toolchain` line of a dependency. **Upgrade note:**
  read the [migration guide](MIGRATION_v2.md#60-upgrading-to-v2102) before you build your application with
  Go 1.27. Its HTTP server refuses a request with more than 500 header lines, and `go vet` reports some
  errors that are wrapped with `%w`.

### Internal

- CI also builds and tests the framework on Go 1.26, the oldest version it supports.
- golangci-lint 2.16.0 in CI and in the application template. 2.12.2 cannot read the packages of Go 1.27.

## [2.10.1] - 2026-12-26

A security release. A client with IPv6 could get around every rate limit, the one on a login included, and
errors in the log had the identifiers of sessions, with which one could take them over. No API is removed,
and neither configuration nor a database migration is needed. Look at who can read your old logs, and read
the [2.10.1 migration guide](MIGRATION_v2.md#59-upgrading-to-v2101) if your code calls
`RateLimitMiddleware.ClientIP` or your servers are behind a translator from IPv4 to IPv6.

### Security

- The rate limiter counts a client with a public IPv6 address by its network of 64 bits. It counted each
  address, and as a connection to the internet usually comes with such a network at least, a client could
  send each request from another address and was never limited. This concerns every limit without a
  `KeyFunc`, and `RateLimitMiddleware.ClientIP`, which a `KeyFunc` usually calls: it returns the first
  address of the network for such a client. `message.Request().IP()` returns the address itself, as before.
  Read the [migration guide](MIGRATION_v2.md#59-upgrading-to-v2101) if your code compares what `ClientIP`
  returns, or if a translator puts your IPv4 clients into a public IPv6 prefix.
- Errors about a session no longer have its whole identifier, which is the value of the session cookie. Many
  are written to the log, and whoever could read it could take over a session that was still alive. They have
  the first eight characters now, `session 1f0c9a7e...`, and none of an identifier shorter than 32. This
  includes the errors of the database that the framework's session store passes on. The statement log,
  `databases.<name>.log`, still has every value; it is off unless you turn it on. **Upgrade note:** logs
  from before still have the identifiers. Keep them from others until those sessions have ended.

### Internal

- The release script fetches the published `develop` over HTTPS, and before it renames the local one. It
  needed an SSH login to GitHub on the host for that, and stopped halfway without one.

## [2.10.0] - 2026-12-25

Several deploys may migrate the same database at the same time: `db:migrate` and `db:seed` take turns. A
login is no longer undone by a late answer to an earlier request, and a server without `MODE` runs in
production mode. No API is removed, and no database migration is needed, but set `MODE=dev` where you
develop, and look at migrations that start `db:migrate` or `db:seed` themselves. Read the
[2.10.0 migration guide](MIGRATION_v2.md#58-upgrading-to-v2100) before deploying.

### Changed

- A server that is started without `MODE` runs in production mode. It ran in development mode, and answered
  a failed request with the error and a stack trace. They are in the log in any mode, and a line at the
  start says so. **Upgrade note:** set `MODE=dev` where you develop, if you want to see them in the answer.
  `app.GetRunMode()` returns `prod` without `MODE` too.

### Fixed

**Commands**

- Two `db:migrate` or `db:seed` on the same database at the same time take turns, and the second one skips
  what the first one has done. Both ran the same migration. On MySQL, which commits with every change of
  the schema, its data changes were applied twice; on Postgres and SQL Server the second one failed. The
  lock for this has a connection of its own, one more than the pool is configured for. A database that
  gives none is migrated as before, with a warning: see
  [DEPLOYMENT.md](docs/DEPLOYMENT.md#two-runs-at-the-same-time). **Upgrade note:** a migration that starts
  `db:migrate` or `db:seed` itself waits for ever now, unless it does so with `--no-lock`.
- `db:migrate down` rolls back nothing and exits with 1 if another run has changed which migrations are the
  last ones while it waited.

**Sessions**

- A visitor who comes back after a break and signs in is no longer signed out by a request that was sent
  before the login and answered after it. That request had renewed the session from before, or been given
  a new one because the store no longer had it, and a browser keeps the cookie that arrives last. Such a
  cookie is looked at once more just before the response is sent, and taken back, with the `X-CSRF-Token`
  of its session, if the visitor has logged in or out in the meantime. This is one more lookup in the
  session store for these responses, which wait for it for half a second at most, and none for others.
  They set the cookie once now, however often the handler has asked for the session. A session that an
  application's own storage or strategy renews is not looked at.

**HTTP**

- When a request cannot be handled because the application has not bound what every message needs, a
  `core.IEngineRenderer` for example, the log says so. The answer was an empty 500, and nothing told why.

**Files**

- `model.File.Write` closes the file it has written. Each upload stored with it left a file open until the
  garbage collector came by.

**Start of an application**

- An error in the framework's providers while the application starts is in the log. Those from a binding
  that cannot be registered or resolved were dropped, and the application failed later, somewhere else.
- `core.Controllers.AddController` adds the controller. It added it to a copy. It needs a variable now:
  `Controllers{}.AddController(c)`, which did nothing, no longer compiles.

### Deprecated

- `core.OriginalURLPathKey`. Nothing ever stored a path under it. The path as the client sent it is in the
  `RequestURI` of the raw request.

### Added

- `db:migrate up`, `db:migrate down` and `db:seed` take `--no-lock`, with which they do not wait for
  another run.
- `http.ResponseWriterWrapper.BeforeHeaders` and `http.CookieManager.BeforeHeaders` call a function just
  before the headers of a response are sent. If your application puts a response writer or a cookie manager
  of its own in place of these, give it this method, or a late answer can still undo a login there.

### Internal

- golangci-lint runs in CI, and reports nothing. `.golangci.yml` says which rules are off, and why.
- `golang.org/x/exp` is no longer a dependency.
- CI runs the current releases of the actions it uses, still pinned to a commit.

## [2.9.1] - 2026-12-25

A bug fix release, with some hardening. A logged value can no longer pass for a log entry of its own,
the rules of embedded structs next to each other are all checked, and `Save` stores an entity that was
given a new key. Command flags may be of every basic type. No API is removed, and no configuration or
database migration is needed, but some requests that passed by mistake are answered with a 422, and a
log entry of several lines looks different. Read the
[2.9.1 migration guide](MIGRATION_v2.md#57-upgrading-to-v291) before deploying.

### Security

- A value from a request can no longer pass for a log entry of its own. In the default logger a line
  break continues the entry on an indented line, and other control characters, among them those that
  change the direction of text, are written as escape sequences. Codes that colour text still work, and
  end with their entry. Entries written at the same moment keep their own level and place in the code.
  **Upgrade note:** a stack trace in the log is indented by a tab.
- Where two embedded structs have a field of the same Go name, the `validate` rules of both apply if a
  request can fill both, by the json names or by the scheme names, whichever the DTO is read by. Those of
  the second were skipped. **Upgrade note:** such a request can get a 422 now.
- `ValidateStruct` returns an error that names the field for a value that contains itself. It ended the
  process with a stack overflow.
- A server that is started without `MODE` says in the log that it runs in development mode, in which
  the answer to a failed request holds the error and a stack trace.
- The image that publishes a release accepts only the host keys GitHub publishes, and the workflows run
  actions and tools of a fixed version. [SECURITY.md](SECURITY.md) says how to report a vulnerability.

### Fixed

**ORM**

- `Save` inserts an entity that was given another key since it was read, if no row has that key. It
  sent an `UPDATE` that matched nothing, and reported success. A model that soft-deletes still gets
  `ErrRowGone`.
- A model with no column but a generated key can be created on Postgres. The `INSERT` was not valid
  SQL; it is `INSERT INTO ... DEFAULT VALUES` now.
- `orm.Transaction` recognises its session behind an executor of yours that embeds
  `core.IQueryExecutor`, to log the statements for example. After a rollback, the next save of the same
  entities stored nothing, and reported success.
- A related row that no `UPDATE` can address, because a part of its composite key is zero, is refused
  before anything is written, and not after the row of its owner was.

**Commands**

- Flags may be of any integer or float type, or one of your own based on it, a `time.Duration`, or an
  `encoding.TextUnmarshaler`. A default may contain `=`, and a description `name=`.
- A flag whose value breaks its `validate` rule is named in the error. A flag that cannot be read, or has
  a default that does not fit, is named in the panic at the start.

**Logging**

- `Panic` and `Panicf` write their entry, with level and place, before they panic.
- The framework no longer writes colour codes into the log.

**Testing**

- Under `testsupport.IsolateByRollback`, `Database.Session()` is the test's transaction. It was a
  connection of its own, whose rows stayed, and which did not see those of the test. **Upgrade note:**
  on SQL Server a statement that fails ends the whole transaction of the test: see
  [TESTING.md](docs/TESTING.md).

## [2.9.0] - 2026-12-25

The ORM stores what the struct says. Relations are saved once, with their keys, and only where
something was changed. A model with a `gorm.DeletedAt` field is soft-deleted. An `UPDATE` or `DELETE`
keeps every clause it is given, or is refused, and an event reaches all of its subscribers.
`orm.Transaction` is new. The release also closes a way to inject SQL through the `ORDER BY` of a
window. No API is removed, and no configuration or database migration is needed, but check your code
that deletes rows, saves relations or subscribes to events. Read the
[2.9.0 migration guide](MIGRATION_v2.md#56-upgrading-to-v290) before deploying.

### Security

- The `ORDER BY` of a window or an aggregate (`WindowDefinition`, `AggregateFunction`) takes a column
  name, or an expression marked `Raw`. Anything else was written into the SQL as it stood, so a sort
  field taken from a request could inject SQL. A window with such a field is refused now.
  `WindowDefinition.Validate` tells in advance.
- A DTO is not bound from a query string or form that asks for more than 10 000 list entries, all
  lists together, or for an index above 999. `QueryParam` and the like still read such a query string.
  They leave a list that cannot be read under the whole names of its parameters.
- `Inf` and `NaN` are no numbers, in a query string, a form or a filter.

### Added

- `orm.Unscoped()` reads, updates and deletes the rows of a soft-deleting model like any others.
- `orm.Transaction(ctx, session, fn)` runs `fn` with a session for `orm.New` whose statements are all
  stored, or none. After a rollback the same entities can be saved again: the keys, versions, times
  and foreign keys the ORM set on them are taken back.
- `core.EventArgs(ctx)` returns the arguments an event was published with, in a subscriber.
  `core.WithEventArgs` is for an event bus of your own, and for tests.
- `model.NewSortParamWithAccess` checks a sort field from a request against the model and the access
  rules, and returns it as the name of the column. `NewSortParam` takes any name.
- `auth.ErrReplacedByLogin` and `core.ConflictHttpStatus` (409).
- `decoder.ReadableUrlValues` reads what it can of a query string that `ParseUrlValues` refuses.
- Mail goes over TLS from the first byte when `SMTP_PORT` is 465. `Send` waited there until its time
  was up.

### Changed

- **Soft delete.** A model with a `gorm.DeletedAt` field, as one that embeds `gorm.Model` has, is
  soft-deleted by the ORM. `Delete` sets the field, and reads, updates and relations leave out the
  rows where it is set. `Delete` removed the row, and reads returned deleted ones. Saving an entity
  whose row was deleted returns `orm.ErrRowGone`. **Upgrade note:** use `orm.Unscoped()` where a row
  has to go, where deleted ones have to be read, and to restore one.
- **Events.** An event goes to every subscriber registered for its name, in the order they were
  registered. Only the last one got it. Each has argument maps of its own. **Upgrade note:** a
  subscriber that another one had replaced runs now.
- An asynchronous subscriber gets a context that does not end with the request. Its queries failed
  once the response was written.
- `Save` writes a related entity only if it is new or was changed since it was read. All of them were
  written back whole, over what another request had stored in the meantime. One that was given another
  key since is a new one, so a copy with its key set to zero is inserted. **Upgrade note:** the hooks of
  an unchanged one no longer run.
- An embedded struct with a json name is a field of that name in a response, wherever its
  `AllowedFields` is declared. With the method on the value instead of the pointer, its fields were
  written among those of the outer DTO. **Upgrade note:** such a response has another shape now.

### Fixed

**UPDATE and DELETE**

- An `UPDATE` or `DELETE` built with the query builder keeps every clause on Postgres and MySQL, or is
  refused. `Limit`, `OrderBy`, joins, `From` and CTEs were left out without an error, so
  `Delete("sessions").Limit(100)` emptied the table. A `Limit` works on every engine now, and on
  Postgres it locks the rows it picks, so several workers can share a queue. **Upgrade note:** a join,
  another table in `From`, `GroupBy`, `Having`, `Union` and, on MySQL, `Offset` are errors.
- An `UPDATE` or `DELETE` whose conditions all come out empty is an error on Postgres and MySQL. It
  reached every row.
- The left side of a comparison in the `WHERE` of an `UPDATE` or `DELETE` has to be a column or `Raw`,
  as in a `SELECT`. It was bound as a value, and the condition compared two constants.
- An `INSERT` refuses `Where`, `Limit` and other clauses it has no place for, and keeps its CTEs with
  `FromSelect`.

**Relations in the ORM**

- What an entity belongs to is saved first, and its key is stored with the entity. The key was only
  set on the struct, never in the row.
- Entities loaded with a relation are updated by a later `Save`. They were inserted a second time.
- A many-to-many relation that was loaded writes the difference only. It deleted the links another
  request had added, and those a preload condition had left out.
- An entity in a belongs-to or many-to-many relation whose key names a row that is there is linked to
  it, so `&Role{ID: 10}` is role 10. It was inserted. A later save writes only what you change on it
  after that, and no column you never set, even if a hook fills it.
- A related entity that was read from another datasource, such as a replica, is written only if it was
  changed, and then only the columns that were. If its row is not there, it is inserted. Giving it to
  another owner is refused if the row with its key here belongs to a different one than it did there.
- An entity that a query returned without its key is refused in a relation.
- A relation to an entity that a save finds without a row, because each waits for the other, is an
  error.
- A relation without a row is `nil`, or an empty slice. A belongs-to or has-one relation held an empty
  entity, which the next `Save` stored.
- Composite, polymorphic and `references:` keys link the right columns, and entities held by value
  are saved.
- Entities that refer to each other are saved once. `Save` never ended.
- Changing the parent of a row whose foreign key is part of its own key is refused, before anything is
  written. The `UPDATE` addressed another row. A copy of the parent, stored with `Create`, gets copies
  of such rows.
- A guarded update, or `UpdateExisting`, that is refused has not written what the entity belongs to.
- A soft delete, and a foreign key stored by itself, read the `grgorm:"readback"` columns back.
- `Preload` works for a model whose key field is not named like its column, reads each relation of
  all entities in one go, and takes nested paths such as `"Orders.Items"` and conditions for each.
  Conditions of an unknown type and unknown relations are errors.
- `PreloadFirst` reads one row. It read them all.

**Columns in the ORM**

- Fields with a gorm serializer, in an embedded pointer or under `embeddedPrefix` are written and read
  like the others.
- A query with a join that selects nothing in particular reads the columns of the model only. An `id` or
  a `name` of the joined table replaced the model's own.

**Query builder**

- `DistinctOn` is `DISTINCT ON` by itself. Without `Distinct()` it did nothing.
- A subquery in a condition keeps its table aliases, `ROLLUP`, `CUBE` and `GROUPING SETS`, and one that
  names no columns selects `*`.
- Window frames and aggregates are valid SQL: `COUNT(DISTINCT x)`, `3 PRECEDING`, `WITHIN GROUP` before
  `FILTER`.

**Sessions**

- A request that was on its way during a login no longer logs the user out again. It was given an
  anonymous session, whose cookie took the place of the login's. For ten seconds after a login, the
  old cookie gets no session, and the CSRF endpoint answers it with 409 and `Retry-After`.
- A session keeps its attributes when it is renewed because of its age or after a break. Everything
  but the user and the CSRF token was lost. What another request changes on it at that moment is kept
  too. A login still starts an empty one.

**Request binding**

- `items[10][name]` is the eleventh entry. Only one digit was read, so a form with more than ten
  lines lost the rest.
- `items=x` together with `items[0][name]=y` is a 400 every time. It depended on the order of a map.
- An object for a `NullField` of a DTO is bound as the DTO, the way it is written in a response.
- An object for a text field is a validation error. It was stored as `map[a:1]`.
- A path parameter may have a type of its own, such as `type UserID string`, and a handler that takes
  more of them than its route has is an error instead of a panic.

**Mail**

- Messages have a `Date` and a `Message-ID`.

## [2.8.2] - 2026-12-25

A bug fix release. Features that did not work as documented now do: several event subscribers and
jobs, sessions that outlast their renewal, the API login controller, large numbers, dates and
nullable fields in requests, handlers for wrapped errors, and mail through a relay without a
sign-in. It also closes a few smaller security gaps in logouts, logins and filters. No API is
removed, and no configuration or database migration is needed, but a server may start subscribers
that never ran, and plain numbers in some timeouts now mean seconds. Read the
[2.8.2 migration guide](MIGRATION_v2.md#55-upgrading-to-v282) before deploying.

### Security

- A logout that raced the timed renewal of its session left the renewed session signed in. The
  logout now ends both.
- Both login controllers take as long for a user who does not exist as for one who does, and the
  web login answers a failed lookup like a wrong password. The difference told a caller which
  users exist. Where passwords are hashed at a higher bcrypt cost than `util.HashWithSalt` uses, the
  times match from the first sign-in after a start.
- A file `SpaController` or `PublicController` sends together with a cookie, such as that of a
  session renewed by the request, is `private`. A shared cache could keep the cookie with the file
  and hand the session to others.
- A DTO inside a `field.NullField` keeps to its `AllowedFields`. **Upgrade note:** fields the list
  leaves out are sent as their zero value there.
- A filter middleware (`AsFilter()`) and the `ExcludedPrefixes` of `SpaController` also cover a
  path in another case, which leads to the same file where the file system ignores case. The SPA
  exclusions cover doubled slashes and dot segments too. **Upgrade note:** a filter on `/admin/**`
  now runs on `/Admin` as well.

### Fixed

**Events and jobs**

- Each event reaches the subscriber registered for it. All of them went to the one registered
  last. **Upgrade note:** a subscriber that was never used is created now, and one with a missing
  dependency stops the server from starting.
- `JobProvider` runs every job it is given. A second one of the same Go type was dropped without an
  error. **Upgrade note:** a job registered twice by mistake now runs twice.

**Sessions and logins**

- Parallel requests no longer log the user out when a session is renewed. The old identifier leads
  to the renewed session for a minute, on every server. This covers the framework's storages; one
  of your own renews as before.
- A renewal the session store fails to write no longer logs the user out. The session goes on, and
  a later request renews it. One that nobody asked for until the response was sent is left to the
  next request, which can still pass the new cookie on.
- The session cookie of a signed-in user is sent again as the session goes on, so the browser keeps
  it as long as the server keeps the session.
- The sweep of expired sessions deleted live ones on a MySQL server whose clock runs ahead of UTC.
- A plain number in `auth.session.rotationInterval`, `auth.session.activityTimeout`,
  `auth.session.lifeTime` or `app.server.timeout.*` means seconds. All but `lifeTime` were read
  as nanoseconds, and still are from a billion up. **Upgrade note:** such a setting takes effect now.
  `lifeTime` also accepts `1h`.
- The API login controller issues tokens through the strategy `AppProvider` registers as `api`. It
  asked for `jwt`, which nothing registers, and always answered 500. A strategy an application
  registers as `jwt` still comes first.
- The web login controller redirects with 303. Browsers keep a 301, so `/login` could lead to the
  home page after a logout, and they repeat the POST for a 307.
- The CSRF token is read from the field of a multipart form, so a form that uploads a file works
  without a header.

**Errors**

- An error wrapped with `fmt.Errorf("...: %w", err)` or `errors.Join` reaches the handler
  registered for its type, which is given the inner error. It was answered with 500. So was a
  `ValidationError` passed by value.
- An error of another package whose type is called like one of the framework's, such as
  `ValidationErrors` of go-playground's validator, goes to the application's `Default` handler.

**Request binding**

- Integers of a million or more in a JSON body are bound. They were refused, or stored as `1e+06`
  in a text field.
- A number that does not fit its field is a 422. It was cut to size, so 300 in an `int8` became 44.
- Path parameters of type `uint16` and `uint32` work instead of ending in a panic.
- A decimal type or `json.Number` gets every digit of a number, not what a `float64` keeps of it. A
  number no `float64` can hold is a 422.
- A nested DTO with a `time.Time` among its fields is bound as an object, and a record with one by its
  primary key. Both were taken for a date.
- `model.DateLocal`, `model.DateTimeLocal`, `field.NullField` and the `sql.Null` types are bound from
  a single value. It was refused or skipped, and a date for a `sql.NullTime` was saved as null.
- `null` in a list, for a list or for a map, UUIDs and other types with `UnmarshalText`, and `Bind`
  methods that take a list no longer end in a 500.
- `?tags=a` binds to a `[]string`, and `sort[0][field]=name` to a query DTO.
- Text sent for a struct or file field of a multipart form is a 422 when the field cannot take it.
  It was skipped without an error. A form that sends one field of a list entry twice, such as
  `items[0][name]`, is a 400 instead of a 500.

**Filters and filtered DTOs**

- `NewFilter` refuses an operator it does not know with a validation error. It was read as `=`, so
  `<>` found the opposite of the request. An empty one, `==` and `eq` are still `=`.
- `FieldFilteredDto` leaves out a field the caller may not read when its type cannot write a zero
  value. The whole response failed.

**Mail**

- A sender or recipient with a display name, `App <app@example.com>`, is accepted. The SMTP
  commands now get the bare address.
- Without `SMTP_USERNAME` and `SMTP_PASSWORD` no sign-in is attempted, so a relay that asks for none
  works.
- `Send` keeps to the deadline of its context, and without one waits at most five minutes for each
  answer of the server. It could wait forever. A cancelled context does not stop it, so mail sent
  in the background of a request still goes out.
- Bodies and attachments are written in lines of 76 characters. They were one line, which a server
  may refuse or cut.

## [2.8.1] - 2026-12-25

A security release. It closes two SQL injections, a login filter bypass, response fields sent
in spite of an allowlist, filters that were dropped from a query without an error, and an access
rule regression from 2.8.0. Update from any earlier v2 release. No API is removed, and no
configuration or database migration is needed, but some responses carry fewer fields and some
requests that used to pass are refused. Read the
[2.8.1 migration guide](MIGRATION_v2.md#54-upgrading-to-v281) before deploying.

### Security

- The `ORDER BY` of a query used inside a condition (`InSubquery`, `NotInSubquery`, `Exists` and
  the other subquery conditions) was written into the SQL as it stood on Postgres and MySQL, so
  a sort field or direction taken from a request could inject SQL. It now follows the rule
  `OrderBy` has everywhere else: a column name is written, anything else is bound, and an
  unknown direction is `ASC`. **Upgrade note:** pass a trusted expression to `OrderByRaw`.
- A subquery in a condition keeps its `UNION` arms and its CTEs. They were dropped without an
  error, so a `NOT IN` over a `UNION` excluded only the rows of the first arm.
- A request body bound to an ORM entity could set `BaseEntity.Meta`, and with it the table name
  the ORM writes into its SQL. `Meta` and the fields of `orm.EntityMeta` are now tagged out of
  JSON and of the request binders. **Upgrade note:** an entity that embeds `orm.BaseEntity` no
  longer has a `Meta` key in JSON.
- A field rule on one table's column no longer allows the column of the same name on another. In
  2.8.0 a rule that allowed `company.email` also allowed `users.email`, over the domain-level
  rule. Rules on another table, or without one, can now only refuse. A field with no rule of its
  own needs every one of them and the domain-level rule to allow it.
- A filter middleware (`AsFilter()`) covers a path that is sent with doubled slashes or dot
  segments. The file controllers serve
  the path a request cleans up to, so `/public//invoices/7.txt` and
  `/public/x/../invoices/7.txt` were answered without the filter on `/public/invoices/**`. A
  filter on `/admin/**` also covers `/admin` now, as other middleware always did, and an exclude
  only applies when the cleaned path matches it too. **Upgrade note:** a filter may run on
  paths it used to miss.
- `ApiReturnObject` holds every DTO in a response to its `AllowedFields`. The list was ignored
  when it is declared on the pointer (`func (*UserDto) AllowedFields()`), which includes a list
  of `[]*UserDto`, and for a DTO in an `any` field, behind a pointer, in an array or in the
  errors. A `MarshalJSON` declared on the pointer was ignored as well. **Upgrade note:** fields
  that were sent in spite of the list disappear from responses, or are sent as their zero value
  where the DTO sits in an `any`, a pointer or an array. A DTO that embeds a type with such a list
  and has none of its own inherits it, and needs a list to keep its other fields, the embed
  included if its json tag names it. A type with a
  `MarshalJSON` of its own decides what it writes, as before.
- `FieldFilteredDto` and its siblings find an `AllowedFields` declared on the pointer of a DTO
  passed by value, and restrict fields promoted through an embedded pointer to an unexported
  struct.
- `FieldFilteredCollection` and `FieldFilteredPagination` decide an `owner` field rule for each
  item. They asked whether the signed-in user owns itself, so fields that only an owner may read
  were sent for every row. **Upgrade note:** an item has to implement `core.OwnerProvider` or
  `core.AccessibleEntity` for its owner to see those fields in a list, and an `AccessControl` of
  your own gets the item in `GetReadableFields`, where it got the entity passed with the list.
  `GetReadableFieldsForCollection` and `GetInheritedFieldPermissions` no longer list the fields.
- A `model.Filter` that cannot be applied makes the query match nothing. It was left out, and
  the query matched everything: `in` with a Go slice or a number, and any operator the filter
  does not know, did that. `in` and `not in` now take any slice or a single value, and operators
  are matched without regard to case. In `NewFilter` as well: `NOT LIKE` became `=` there, the
  opposite of the request. An operator it does not know is still `=`.
- `DomainFilters` filled in from JSON is checked against the model. A request could name anything,
  and Postgres reads `users.quote_literal` as a function of the whole row, so a `like` on it
  searched every column. `{}` and `null` in the list no longer panic. Filters the application
  adds to the list in code are its own, and are not checked.
- `NewPaginationParamsWithAccess` refuses a qualified name such as `users.quote_literal` that no
  field rule mentions, for the same reason. **Upgrade note:** to filter or sort on a joined
  column, give it a field rule.
- Row-level filters (`DBRBACConfig`) expand `{{user_id}}` and the other placeholders inside
  subqueries, lists, named string types and the filters a processor returns. The text itself was
  compared with the column, so a `NOT IN` hid nothing. A placeholder there that is unknown, or
  that sits in a struct, a map or a `[]byte`, is an error.
- A role in `SkipOwnershipForRoles` whose filter processor returns no filters gets no rows. It
  got all of them. A user who also has an exempt role with no filters configured still does.
  **Upgrade note:** a processor that means "no restriction" returns
  `DBFilter{RawSQL: "1 = 1"}`.
- `Deny` in an `OperationConfig` wins over `Allowed` for reading, filtering and sorting fields
  and in `CanAccessEntityType`, as documented. Only `CanAccessEntity` and `owner` rules honoured
  it.
- `RecoveryMiddleware` sends the text of a panic only in development. In production it went out
  in the 500 response whenever the panic value was not an error, or an error handler panicked.
- Two mails sent at the same time from one shared recipient list could go to each other's cc and
  bcc. `util.MergeSlice` appended into its first argument, and no longer does.

### Fixed

- A malformed query string (`?limit=%zz`) on a route with a query DTO is answered with 400
  instead of a panic and a 500.
- A response that cannot be encoded as JSON is logged and answered with 500. The status went out
  first and the error was dropped, so the client got a success with an empty body.
- `DomainFilters` in a query string or a form (`filters[0][field]=name`) is bound. The query
  parser refused it with 422 and the multipart parser failed with a 500.
- A validation error in an element of a list in a JSON body is answered with 422 instead of 500.
  It names the field, or the list when the element itself is wrong.
- `NewFilter` parses `in` and `not in` for numeric, boolean and date columns, so `5,6` works on
  an integer column. It also accepts RFC 3339 dates, and returns an error instead of a nil
  filter when the domain is not a model.
- A field of an API response whose type declares `AllowedFields` on the value was left out of
  the response. It is written, holding the fields its list allows.
- A value that contains itself is an error from `ApiReturnObject` instead of a stack overflow,
  which ended the process.

## [2.8.0] - 2026-12-25

A security release: a new policy for the client address behind a proxy, rate limits that
cannot be evaded by changing the path or a header, field rules and DTO allowlists that hold
where they were skipped, and a Go toolchain and drivers with published fixes. No API is
removed and no database migration is needed, but an application behind a reverse proxy has to
list it, and requests that used to pass may be refused. Read the
[2.8.0 migration guide](MIGRATION_v2.md#53-upgrading-to-v280) before deploying.

### Security

- Build with Go 1.26.12 to address GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051 and
  GO-2026-7052 in `net/http` and `mime/multipart`, which multipart parsing, form parsing and
  outgoing requests reach. `golang.org/x/net` moves to 0.64.0 for the last two. The toolchain
  directive, the e2e image and the app template pin 1.26.12. Rebuild deployed binaries and
  images.
- `FieldFilteredDto`, `FieldFilteredCollection` and `FieldFilteredPagination` put the entity
  they were given, normally the signed-in user with its password hash, in the response when
  the DTO implements `LimitedFieldsMarshaller`. `FieldFilteringMarshaller` had no
  `MarshalJSON`, so `encoding/json` wrote its own exported fields. It now writes the DTO
  alone, holding only the fields both the access control and the DTO's `AllowedFields` admit;
  the others are zero, as for any other filtered DTO. The response shape changes from
  `{"LimitedFieldsMarshaller": {...}, "Entity": {...}, ...}` to the DTO's own.
- The same types ignored the `AllowedFields` of a DTO nested in the one they filter, in a
  field, a pointer, a slice, a map or an embed, so a field that DTO left out of its own
  responses was written there. Each nested DTO is now held to its own list, and what the list
  leaves out is written as its zero value.
- `LangMiddleware` redirected to another site for a path such as `/en//evil.example` or
  `/en/%5Cevil.example`. The target is now always a path on the same host, and is escaped.
- A `FieldAccess` rule applies however its key and the request spell the field. A key such as
  `"Email"` from a map literal or JSON was never found, and a rule on `PasswordHash` was
  missed by a request that filtered or sorted on `password_hash`, or the other way round. The
  field then fell back to domain-level access. Names now match without regard to case,
  underscores or a table prefix, and `NewFilterWithAccess` also checks the name a `column:` tag
  gives. `NewPaginationParamsWithAccess` has no model to read tags from, so for such a column
  write a rule under both names. **Upgrade note:** a rule that was silently skipped now takes
  effect, so a request that used to pass may be refused.
- `GetInheritedFieldPermissions` and `GetAccessibleEntitiesWithFields` listed a field to every
  caller when its required roles and the domain's had none in common, the domain having none
  included. With no domain roles the field's own now decide, and with nothing in common nobody
  gets the field. **Upgrade note:** a field whose roles do not overlap with the domain's is no
  longer listed; give the two a role in common.
- `RateLimitMiddleware` keys on the route pattern instead of the path. On `/{lang}/login`,
  `/aa/login` and `/ab/login` each had a budget of their own, so a client was never limited.
  Requests that match no route share one bucket per client. **Upgrade note:** every value of a
  path parameter now shares one budget, so raise a limit that relied on one per value, or set
  `KeyFunc`.
- `github.com/jackc/pgx/v5` moves to 5.14.0 (GHSA-w722-7wvf-5whx, `sslmode=verify-ca` without
  a root certificate accepted a publicly trusted certificate for any host; GHSA-j38q-h3ph-jjpq
  and GHSA-xj8m-whmx-jxhc, SQL injection under the simple protocol; GHSA-6h54-xp68-7vc5, row
  injection through `CopyFrom`; GHSA-95fj-3fxw-g62g, `require_auth` bypass;
  GHSA-w9rp-vfrh-q8vv, a panic on malformed rows), `github.com/go-sql-driver/mysql` to 1.11.0 (GHSA-9qjq-77h9-895w, a
  crash before TLS starts; GHSA-4v5x-9mc8-gr98) and `github.com/gabriel-vasile/mimetype` to
  1.4.16 (GHSA-jjmc-jx7j-hp68, CPU exhaustion). `govulncheck` reports none of them.
  **Upgrade note:** pgx 5.11 returns `timestamptz` values read under the simple protocol in the
  local time zone, as it always did otherwise, and refuses impossible dates; the MySQL driver
  supports MySQL 8.0 and MariaDB 10.11 upwards. pgx 5.14 checks the host name under
  `verify-ca` when no root certificate is configured, and supports PostgreSQL 15 upwards.
- `github.com/go-chi/chi/v5` moves to 5.5.0 for GO-2026-6823 (client IP spoofing in
  `ClientIPFromXFF`) and GO-2026-6824. The framework calls neither function, but an application
  that uses chi's middleware gets the framework's version. The app template moves to it too,
  and from gorgany v2.2.1 to v2.7.0.
- Rate limits could be bypassed behind a reverse proxy, and `message.Request().IP()` returned
  whatever address the caller put in a header. With `TrustForwardedFor` (or
  `CsrfController.TrustRateLimitForwardedFor`) set, `RateLimitMiddleware` keyed on the left-most
  `X-Forwarded-For` entry from any peer. A proxy that appends to the header, such as nginx's
  `$proxy_add_x_forwarded_for` or AWS ALB, leaves what the client sent on the left. So a client
  that sent a new value with every request got a new bucket every time, and was never limited.
  Three more defects compounded it:
  - The header was read with `header.Get`, which returns only the first line. A client's line
    ahead of the proxy's won, even for a reader taking the right-most entry.
  - An entry with a port (`203.0.113.50:50112`) was a new bucket per connection.
  - `X-Forwarded-For` was preferred over `X-Real-IP`, so behind a proxy that sets only
    `X-Real-IP` the key was the client's own `X-Forwarded-For`.

  `IP()` read both headers from anyone, with or without the flag.

  The client address now comes from one policy, `http.security.trustedProxies` (CIDR ranges or
  addresses) and `http.security.clientIPHeader` (`X-Forwarded-For`, `X-Real-IP`, or another
  single-address header). Every rate limiter, `GET /csrf`'s included, and `IP()` use it. A
  header is read only on a connection from a listed proxy:
  - `X-Forwarded-For` is read right to left across all its lines, past each listed address.
    The first address that is not listed is the client.
  - A single-address header must arrive exactly once.
  - Ports are dropped, `[v6]:port` included. An entry that is not an address makes the peer the
    client.
  - The header is never defaulted.

  With nothing listed, the default, forwarded headers are ignored and the client is the
  connection's peer. `TestTheLeftmostForwardedForEntryIsTheClient`, which pinned the old
  behaviour, is replaced by tests of the new one, including one behind a real appending proxy.

  **Upgrade notes:**
  - Behind a proxy, list it (`docs/DEPLOYMENT.md`, "Behind a reverse proxy"). Until you do,
    every client shares the proxy's rate-limit bucket, and `IP()` and `GetIp()` return the
    proxy's address instead of a header value.
  - An app that sets `TrustForwardedFor` or `TrustRateLimitForwardedFor` without listing a
    proxy no longer boots, because the router refuses the limiter. List the proxies and remove
    the flag.
  - List every hop, CDN egress ranges included. An unlisted hop is taken for the client, so
    every client of one CDN edge would share one bucket.
  - A custom `KeyFunc` that calls `ClientIP` gets the new answer too.

### Fixed

- The field-filtered DTOs match readable field names case-insensitively. The access control
  stores its field names in lower case and the filter compared them with the Go names, so
  every field configured through `AddFieldAccess` or the builder came out empty.
- The nightly `govulncheck` workflow fails when it finds a reachable vulnerability. It took
  the exit code of `tee` and always passed.

### Added

- `http.TrustedProxies` (`NewTrustedProxies`, `MustTrustedProxies`, `TrustedProxiesFromConfig`)
  and the framework-wide default (`DefaultTrustedProxies`, `SetDefaultTrustedProxies`,
  `LoadTrustedProxies`), which `RouteProvider.Boot` installs from configuration. A malformed
  entry stops the boot, and so do a range that covers every address, a list with no header
  named, and the unsupported `Forwarded` header.
- `RateLimitMiddleware.Proxies`, to give one limiter a policy of its own.
- `core.IMiddlewareConfigCheck`, an optional interface the router calls when it registers a
  middleware; an error stops the boot. `RateLimitMiddleware` implements it, so a limiter with a
  zero `Rate` that the router registers now stops the boot as well, instead of panicking on its
  first request.

### Deprecated

- `RateLimitMiddleware.TrustForwardedFor` and `CsrfController.TrustRateLimitForwardedFor`. They
  switch nothing on. Set without a trusted proxy they stop the boot; with one they change
  nothing.

## [2.7.0] - 2026-12-02

Four fixes reported from production services. The ORM stores the timestamps a model declares
the gorm way, a datasource waits for its server at boot instead of failing on the first
refused connection, the HTTP server bounds slow headers and idle connections, and a config
placeholder can be optional. No API is removed and no database migration is needed, but each
fix changes a default, so check the upgrade notes and the
[2.7.0 migration guide](MIGRATION_v2.md#52-upgrading-to-v270) before deploying.

### Added

- `${VAR:-default}` in a config value marks an environment variable as optional. It resolves
  to the default when the variable is unset or empty and logs nothing; `${VAR:-}` is the same
  with an empty default. `${VAR}` is unchanged: a warning, or a stopped boot for a
  security-relevant key. A security-relevant key or datasource credential
  (`auth.jwt.secret`, `auth.session.cookie.secure`, `databases.<name>.auth.client_secret` and
  `.certificate_password`) written with a default stops the boot whether or not the variable
  is set, and the error does not print the default.
- `databases.<name>.connect.retry_for` and `connect.attempt_timeout` set how patiently a
  datasource makes its first connection, on every engine. `dsconfig.DataSource` gains
  `Connect` and `Name`, and `db/sql/gorm/connect` holds the retry loop and the classification
  of network errors for a driver of your own.
- `app.server.timeout.read_header` (default `10s`) and `app.server.timeout.idle` (default
  `120s`), and `app.ConfiguredServerTimeouts()` for an application that builds its own
  `http.Server`.

### Fixed

- The ORM sets the fields gorm marks `autoCreateTime` and `autoUpdateTime`, by tag or by the
  names `CreatedAt` and `UpdatedAt`. It builds its own `INSERT` and `UPDATE`, so gorm's
  callbacks never ran, and both columns were stored as the Go zero time (`0001-01-01`) with no
  error; an update wrote back whatever the entity held. On create a zero field is now set to
  the current time and a value the caller or a `BeforeCreate` hook set is kept. On update
  every `autoUpdateTime` field moves to the current time, also when `DirtyColumns` names only
  other columns, and the create time is left alone. Integer fields take unix seconds, or
  `:milli` or `:nano`. The same on Postgres, MySQL and SQL Server.
- A datasource that cannot reach its server at boot keeps trying for `connect.retry_for`,
  30 seconds by default, before it fails the boot. Postgres and MySQL made one attempt, so a
  container whose network was attached a few seconds late, or a database or proxy sidecar
  still starting, failed a rollout of a healthy application. A refused, reset or timed-out
  connection, a name that does not resolve and a server that says it is starting, busy or
  failing over are retried, with one warning per attempt that names the datasource and the
  time left. A wrong password, a missing database and a certificate that does not verify
  still fail on the first attempt. Each attempt is bounded (`connect.attempt_timeout`, 5
  seconds on Postgres and MySQL), where a connection the network swallowed used to wait for
  the operating system's TCP timeout.
- The HTTP server sets `ReadHeaderTimeout` and `IdleTimeout`. It set only the read and write
  timeouts, so a client had the whole read timeout, 60 seconds by default, to send its
  headers, and many slow clients could hold many connections open (slowloris) wherever no
  load balancer read the request first.

### Upgrade notes

- A model with a `time.Time` or integer field named `CreatedAt` or `UpdatedAt`, or tagged
  `autoCreateTime` or `autoUpdateTime`, now has those columns written by the ORM. An
  application that relied on `UpdatedAt` not moving on `Update`, or that writes a zero time
  on purpose, tags the field `autoUpdateTime:false` or `autoCreateTime:false`. `BeforeCreate`
  and `BeforeUpdate` hooks that set these fields can be removed; left in place, a value from
  `BeforeCreate` is kept and one from `BeforeUpdate` is overwritten with the current time.
  Rows already stored with `0001-01-01` are not repaired.
- A database that is down now fails the boot after `connect.retry_for` (30 seconds) rather
  than at once, with a warning per attempt, and so does a wrong host or port, which the
  network cannot tell from a server that is not up yet. Set `connect.retry_for: 0` on a
  datasource to make one attempt as before; tests that expect a closed port to fail fast
  need it. `testsupport` sets it itself and keeps its own `EngineWait`. An application that
  waits for its database in a provider of its own can remove that.
- SQL Server's fixed boot retry (five attempts, about 15 seconds of pauses) is replaced by
  the same `connect` block. It now also retries a refused connection and an unresolved host
  name, and `retry_for: 0` switches all of its retrying off, Azure SQL's resume and failover
  errors included.
- Request headers must arrive within 10 seconds, independent of `app.server.timeout.read`,
  and an idle keep-alive connection is closed after 120 seconds instead of after the read
  timeout. Set `app.server.timeout.read_header` or `idle` to change either; keep `idle` above
  the idle timeout of the proxy in front.
- A config value that already contains `:-` inside `${…}` used to be read as a variable of
  that whole name, and blanked with a warning. It is now a default.
- `github.com/go-sql-driver/mysql` is a direct dependency in `go.mod`; the version is
  unchanged.

## [2.6.1] - 2026-12-01

Security release: a patched Go toolchain, and three fixes. Request binding let a client set
fields tagged `-`, the API envelope sent fields `AllowedFields` excluded, and a raw SQL
condition containing `OR` could escape the tenant filters beside it. No API is added or
removed and no database migration is needed, but responses can lose fields that were
leaking and generated SQL gains parentheses. See the
[2.6.1 migration guide](MIGRATION_v2.md#51-upgrading-to-v261).

### Security

- Build with Go 1.26.11 to address GO-2026-6859, a remotely triggerable HTTP server crash
  involving `http.MaxBytesReader`, and GO-2026-6809 (x509). The framework wraps every
  request body in `MaxBytesReader`, so every server built with Go 1.26.9 is affected.
  `go.mod`, the e2e image, and the app template's `go.mod`, Dockerfiles and CI image now
  pin 1.26.11; `golang.org/x/net` moves to 0.62.0. Rebuild deployed binaries and images.
- The JSON, query-string and multipart binders honour the `-` tag. They read `json` and
  `scheme` tags themselves and treated `-` as the literal wire name "-", so a field tagged
  `json:"-"` to keep it out of client input (a role, an owner id) was bound from any body
  carrying the key `"-"`, and an embedded struct tagged `-` was bound anyway. `-,` now names
  the field "-", and a tag with an empty name part (`json:",omitempty"`) binds under the
  default name instead of the empty key. A promoted field is bound where it lives, not into
  an outer field of the same Go name, and field maps are cached per tag, so a DTO bound
  both as JSON and as a query string no longer shares one parser's field names with the
  other.
- The API envelope applies a DTO's `AllowedFields` to the fields promoted from a plain
  embedded struct. They were built with an implicit `["*"]` since embedded structs began to
  be inlined (2.0), so a public DTO that embedded its entity shipped every column of it,
  password hash included. A promoted field is now emitted only when `AllowedFields` names
  it, or names the embed itself (its type name), which admits all of the embed's fields. An
  embed that implements `LimitedFieldsMarshaller` still applies its own list, as before.
- `RawCondition` renders parenthesised, as one self-contained predicate. It rendered as
  written, so a raw predicate containing `OR` (a `DBFilter` `raw_sql`, for example) took
  the tenant, owner and deny filters joined with it as operands: AND binds tighter than OR,
  so `tenant_id = ? AND owner_id = ? OR is_public = true` matched every public row of every
  tenant. This applies in `WHERE`, `HAVING`, `JOIN … ON` and inside a `CompositeCondition`,
  on every dialect, and a trailing line comment in a raw predicate is now a syntax error
  instead of commenting out the conditions after it.

### Upgrade notes

- Rebuild with Go 1.26.11 or later. The module's minimum Go version is unchanged.
- Generated SQL changes wherever a `RawCondition` is rendered: `ON a.id = b.a_id` becomes
  `ON (a.id = b.a_id)` and a raw `WHERE` predicate gains parentheses. The queries mean the
  same; tests that compare generated SQL text need updating (both golden files changed).
- A DTO that lists only its own fields in `AllowedFields` and embeds a plain struct now
  omits the embed's fields. Add the promoted field names, or the embed's type name to keep
  all of them.
- A request key `"-"` no longer reaches a field tagged `-`; a field that must be bindable
  needs a name in its tag.

## [2.6.0] - 2026-10-18

Security and reliability improvements for session persistence, singleton initialization,
database cancellation and bulk requests. `ORM.WithContext(ctx)` lets applications pass
request cancellation through ORM operations. Existing framework interfaces remain
compatible; the build toolchain and some initialization patterns need attention when
upgrading.

### Security

- Build with Go 1.26.9 and `golang.org/x/net` 0.60.0 to address the October 2026
  HTTP, TLS, MIME and template advisories. The framework and app template now require
  Go 1.26; their Docker and CI pins match the patched toolchain. Rebuild deployed binaries
  and images to receive the standard-library fixes.
- Concurrent database session saves acknowledge only mutations included in their
  snapshots. Queued heartbeats and attribute writes no longer erase newer write intent
  or restore identity and attributes removed by another replica. Clean loaded sessions
  no longer issue unguarded full-row updates.

### Added

- `ORM.WithContext(ctx)` returns an independent ORM handle whose reads, writes,
  relation loads, preloads and cascades use the supplied context. Pass the HTTP request
  context to cancel database work when the client disconnects or its deadline expires.
  Existing callers retain background-context behavior; `IORM` is unchanged.

### Fixed

- Concurrent singleton resolution waits for injection and initialization to finish,
  with synchronized publication and cleanup of failed construction attempts. A dependency
  cycle spanning concurrent resolutions returns an error instead of deadlocking;
  configured field cycles within one resolution retain their existing behavior. `Init`
  must use injected dependencies rather than resolve its own unfinished singleton.
- Bulk request validation accepts one to ten entries, rejects empty or oversized
  batches, and validates each entry without panicking on its struct type.
- The dependency container no longer keeps every initialized request and transient service
  alive. Initialization tracking uses weak identities and removes collected entries while
  preserving once-per-instance initialization.
- PostgreSQL and MySQL transactions use the caller's context and roll back on callback
  panics, releasing connections and transaction goroutines. PostgreSQL executor methods
  now propagate the supplied context so cancellation can interrupt queries.
  Transactions no longer serialize through a session-wide lock; nested calls on the
  same session start independent transactions, not savepoints.
- Database session caches evict expired entries locally even when session rows are cleaned
  by an external job. Active session operations retain their shared object identity.
- Bulk requests inherit client cancellation and have a deadline for the entire batch,
  including response bodies. `BulkController.Timeout` overrides the new 30-second default;
  nonpositive values use `DefaultBulkTimeout`. Unstarted requests receive error results
  after cancellation, and the controller waits for workers to release their resources.

### Upgrade notes

- Build with Go 1.26.9 or a later patched toolchain and rebuild deployed binaries and
  images. The module's minimum Go version is now 1.26.0.
- Pass request contexts through application services and use the handle returned by
  `WithContext(ctx)` to enable ORM cancellation. Existing calls retain background-context
  behavior.
- An `Init()` must not resolve its own unfinished singleton, directly or through another
  service. Use the receiver and injected dependencies; move startup work that needs both
  sides of a dependency cycle to provider `Boot` after resolution.
- Bulk clients must send one to ten valid entries per batch. The default timeout is now
  30 seconds for the whole batch; configure `BulkController.Timeout` if a different
  deadline is needed.
- This release adds no database/schema migration. Earlier migrations still apply when
  skipping releases. See the [2.6.0 migration guide](MIGRATION_v2.md#50-upgrading-to-v260)
  for examples and verification steps.

## [2.5.0] - 2026-10-01

SQL Server and Azure SQL join PostgreSQL and MySQL, as a second datasource on a schema another
system owns, such as an EF Core database, or as the `default` gorgany owns. Two datasource
flags come with it, `external_schema` and `read_only`, on every engine, and so do ORM fixes that
change what Postgres and MySQL apps see too. No existing interface gains a method. The
**Upgrade notes** say what an app on Postgres or MySQL has to check.

### Added

#### Every engine: datasource flags, policy and guards

- Five datasource keys under `databases.<name>`: `instance`, `external_schema`, `read_only`,
  `lazy_connect`, and an `auth` block (`method`, `tenant_id`, `client_id`, `client_secret`,
  `certificate_path`, `certificate_password`, `send_certificate_chain`, `resource_id`,
  `object_id`, `token_file_path`, `redirect_url`, `scope`, `login_timeout` in seconds,
  `token_cache` and `authentication_record_path`). They are parsed as strictly as the other
  keys: a flag that is not a boolean (an unresolved `${VAR}` included), an unknown key under
  `auth` and a negative `login_timeout` all fail the boot. A SQL Server or Azure spelling at the
  top level, such as `encrypt`, `server`, `fedauth`, `ApplicationIntent` or `tenant_id`, gets a
  suggestion naming the key it belongs to. The SQL Server engine reads them all. On Postgres
  and MySQL:
  - `instance` is refused, since a named instance is a SQL Server concept.
  - `auth` is refused unless it is absent or `method: sql` with nothing else in it. That is the
    top-level username and password both engines have always used.
  - `read_only: true` is enforced, in the layers the `read_only` entry below describes.
  - `external_schema: true` says another system owns the schema. The datasource reports it in
    its policy, and its connection refuses DDL through the `db/sql/gorm/guard` guard below.
    `db:migrate`, `db:seed` and `db:diff` refuse such a datasource before they send any SQL,
    `db:migrate` leaves the sessions migrations out on such a `default`, and database session
    storage refuses one (see Changed). So is a `Save` that would cascade into related
    entities. DDL the guard cannot see is not refused: what server code runs on a statement's
    behalf, such as a `CALL`, or a function or procedure that runs DDL, and a statement sent on
    the `*sql.DB` that `DB()` returns. Dynamic SQL, whose statement the guard cannot read, is
    refused instead: a Postgres `DO` block and MySQL's `PREPARE … FROM`. A principal without DDL
    rights is the guarantee.
  - `lazy_connect: true` opens no connection in the constructor, so the first query opens the
    first one, and an unreachable server or a bad credential surfaces there rather than at
    boot. On MySQL it also skips gorm.io/driver/mysql's `SELECT VERSION()`. Without the answer,
    the driver writes the SQL MySQL 8 takes, and MariaDB and MySQL 5.x reject some of it, so
    leave the key off against those.

  Each refusal is a `core.UnsupportedError` naming the key. It is returned before anything is
  dialled. A refused `auth` block is named by its method, and no other value from the block
  is repeated.

  A driver an app registers gets the same rule from `driver.New`: when the config sets
  `external_schema` or `read_only` and the datasource its constructor returns does not report
  the flag through `core.PolicyReporter`, the datasource is closed and the boot fails with a
  `core.UnsupportedError` naming the driver and the key. Only the engine can enforce either
  flag, and a constructor written before they existed ignores them. A config that sets neither
  boots as before.
- `core.DataSourcePolicy`, `core.PolicyReporter`, `core.PolicyOf`, `core.IsExternalSchema`,
  `core.IsReadOnly` and the sentinels `core.ErrExternalSchema` and `core.ErrReadOnly`: what a
  datasource's configuration lets gorgany do beyond reading, and `DataSourcePolicy.Refusal()`,
  the sentinel a refusal under it wraps. Any `IDataSource` can be asked. One that does not
  implement `PolicyReporter`, including one an app wrote, reports the zero policy, which is what
  gorgany assumed of every datasource before, and `driver.New` refuses it when its config sets
  either flag (see above). The Postgres, MySQL and SQL Server datasources implement it. Every
  policy refusal gorgany makes, from whichever of its layers, wraps `core.ErrExternalSchema` or
  `core.ErrReadOnly`, so `errors.Is` tells a refusal from a database error, and names
  `external_schema` when both flags are set. A refusal the server makes itself, where a
  `read_only` datasource asks it to (see below), is a database error.
- SQL guards in `db/sql/core`, which never quote the SQL in their errors. A refusal names what
  it refused in the guard's own words, as in `INSERT statement refused`:
  - `GuardReadOnlySQL` checks every word, for SQL written by hand. It refuses the words that
    write, lock or change the session wherever they stand, `NEXT VALUE FOR`, the locking
    clauses, `FOR SHARE` and `FOR KEY SHARE` included, and a call of Postgres's `set_config`,
    the function form of `SET`, however its name is qualified or quoted, and of a function
    named with a `U&"…"` identifier, whose escapes could spell it. On SQL Server, which needs no
    `;` between statements, it also refuses the reserved words that begin a statement and have
    no place in a query, such as `BEGIN`, `COMMIT`, `IF`, `WAITFOR` and `SETUSER`, so
    `SELECT 1 DELETE FROM t` and `SELECT 1 BEGIN TRAN` are refused. SQL Server's locking
    clauses are table hints, and it refuses the ones that lock, `UPDLOCK`, `XLOCK`, `TABLOCK`,
    `TABLOCKX`, `HOLDLOCK`, `SERIALIZABLE` and `REPEATABLEREAD`, with or without `WITH`, and
    bracketed or quoted in a hint list, as in `WITH ([UPDLOCK])`. `NOLOCK`, `READUNCOMMITTED`
    and `READPAST` pass, and so does a column named `[updlock]`. A second read with no `;`,
    `SELECT 1 SELECT 2`, is not told from one statement there.
  - `GuardReadOnlyShape` checks only the structure, for SQL a dialect rendered: one statement,
    no `INTO`, no locking clause, no `NEXT VALUE FOR`, no call of `set_config`, which a raw
    `Select` field can carry into a builder's SQL, and CTEs that read. On SQL Server it is
    `GuardReadOnlySQL`, since a structure check cannot tell where a statement ends there, and
    a builder carries an app's raw fragments into the SQL it renders.
  - `GuardExternalSchemaSQL` refuses DDL and `SELECT … INTO` a new table. Only SQL Server's
    `#temp` objects are exempt: a Postgres or MySQL temporary table carries no marker in its
    name, so `CREATE TEMPORARY TABLE`, and Postgres's `SELECT … INTO TEMP`, are refused there.
    DDL includes Postgres's `IMPORT FOREIGN SCHEMA`, `REASSIGN OWNED` and `SECURITY LABEL`,
    MySQL's `IMPORT TABLE`, and the statements that rebuild what the owner manages:
    `REFRESH MATERIALIZED VIEW`, `CLUSTER`, `REINDEX`, `VACUUM FULL`, and MySQL's
    `OPTIMIZE TABLE` and `REPAIR TABLE`. A plain `VACUUM` and `ANALYZE` pass, since they
    rewrite no table and block no read or write. An `EXPLAIN` is checked with the statement it
    explains standing alone, since `EXPLAIN ANALYZE` runs it:
    `EXPLAIN ANALYZE CREATE TABLE t AS SELECT 1` is refused, and `EXPLAIN SELECT …` passes. On
    MySQL, `SELECT … INTO @var` assigns user variables and passes, and `INTO OUTFILE` and
    `INTO DUMPFILE` are refused, since each writes a file on the database server. It also
    refuses a `SET` of MySQL's `foreign_key_checks` or Postgres's `session_replication_role`,
    which switch the owner's constraints off for as long as the pooled connection lives. It
    refuses dynamic SQL, whose statement it cannot read: a Postgres `DO` block, MySQL's
    `PREPARE … FROM`, and on SQL Server `EXEC (…)`, an `EXEC` of a procedure named by a
    variable, and `sp_executesql` and the other system procedures that run SQL text. That
    refusal says to send the statement itself. A procedure called by name, such as
    `EXEC dbo.usp_archive 1`, passes: what it runs is server code, like a function. On SQL
    Server it also refuses the procedures that change a schema or who may use it, such as
    `sp_rename`, `sp_settriggerorder` and `sp_addrolemember`, `ENABLE TRIGGER` /
    `DISABLE TRIGGER`, and `DBCC`, whose `CHECKIDENT … RESEED` moves an owner's `IDENTITY` for
    good. There it also refuses `OPENQUERY`, `OPENROWSET` and `OPENDATASOURCE` at any depth,
    since the linked server or OLE DB provider they reach, which may be this server, runs SQL
    the guard cannot read, and `OPENROWSET(BULK …)` reads a file.
    That refusal is reported only when nothing else in the statement is refused, and says to
    reach the data another way, such as a linked server's four-part name. It compares procedure
    names folded for width, accents and case, as the database's collation may, so
    `[sp_rénamé]` and a fullwidth `sp_rename` are refused.

  `core.SQLLexicon` tells the guards how an engine reads literals, quoted identifiers and
  comments, with its presets `core.LexiconTSQL`, `core.LexiconPostgres` and
  `core.LexiconMySQL`; a driver an app registers describes its engine with a `SQLLexicon` of
  its own. Text the lexicon cannot finish reading is refused. Where a server setting decides
  whether a backslash escapes, the text is read both ways. The guards are a safety net: a
  database principal without the rights is the guarantee.
- `db/sql/gorm/guard`: `InstallReadOnly` and `InstallExternalSchema` enforce a datasource's
  policy on a gorm handle at two points.
  - A callback on each of gorm's Create, Update, Delete, Query, Row and Raw checks the SQL a
    statement was given before gorm's own callbacks run: gorm's Migrator, an app's `db.Raw` or
    `db.Exec`, SQL set with `db.Raw` and sent through `Create`, `Update` or `Delete`, and the
    ORM and query builder where their executor goes through gorm. The read-only callback
    refuses gorm's Create, Update and Delete outright.
  - The connection pool checks every statement as it is sent: the handle's own pool, every
    transaction begun from it, and the pool a statement carries when it reaches the callbacks,
    such as the connection `db.Connection` pins. That is what sees the SQL gorm builds from a
    model and from the fragments an app adds to it in `Select`, `Table`, `Where`, `Joins`,
    `Group`, `Having`, `Order`, `Clauses` or a `gorm.Expr`, which no callback sees:
    `Select("* INTO t").Find(&rows)` and `Where("1=1; DROP TABLE t")` are refused, and so is a
    `DROP` with no `;` before it on SQL Server. It also sees what is sent on the pool
    directly, such as the Postgres and MySQL executors' `ExecInsert`. External schema checks
    with `GuardExternalSchemaSQL` there, read-only with `GuardReadOnlyShape`, so on Postgres
    and MySQL the words of a fragment gorm builds into a query are not checked: a function it
    calls, which may write, runs.

  Every refusal wraps `core.ErrExternalSchema` or `core.ErrReadOnly`, and a refused statement
  never reaches the database. One the pool refuses in a write gorm builds may have sent the
  `BEGIN` of gorm's default transaction, which gorm rolls back. A refused `Row()` returns a
  `*sql.Row` whose `Scan` and `Err` report the refusal, where gorm would return nil. The
  callbacks run ahead of every callback the handle had when they were installed; one
  registered later with `Before("*")` runs ahead of them, and what it sends is checked by the
  pool. The guards do not see a statement sent on a pool they did not guard: the `*sql.DB` that
  `DB()` returns, a `*sql.Conn` from it, or the pool a plugin such as gorm's dbresolver puts on
  a statement after the guard's callback ran. Nor do they see what the server runs on a
  statement's behalf. Only gorgany's own engines can mark a statement as rendered by their
  dialect, which gives it the shape check in the read-only callback. The mark is internal to
  `db/sql/gorm`, cannot be set with gorm's `Set`, and does not pass to a `Session` or
  `Transaction` derived from a marked handle. Installing twice adds nothing, and the package
  links no engine driver.
- `read_only: true` is enforced on Postgres and MySQL, in layers, each of which sees what the
  one before it cannot. The datasource reports the flag in its policy, which is what the db
  commands and database session storage refuse (see Changed). Every refusal gorgany makes
  wraps `core.ErrReadOnly`; the Postgres server's own, below, arrives as the driver's error.
  - The dialect refuses to render a write. `PostgresDialect` and `MySQLDialect` gain a
    `ReadOnly` field, which the datasource sets, and `FormatQuery` refuses an `INSERT`
    (`INSERT … SELECT` included), an `ON CONFLICT` upsert, an `UPDATE` or a `DELETE` before it
    renders anything, wherever it stands, so a data-modifying CTE is refused too. The error
    names the statement, as in `postgres refuses INSERT on a read_only datasource`, and on
    MySQL it comes ahead of the refusal a write MySQL cannot express would otherwise get.
    Every builder a read-only session or transaction hands out has the flag, so the ORM's
    writes are refused there. Reads render byte for byte as they do without it:
    `testdata/pg_mysql.golden` is unchanged, and a test renders its whole corpus through the
    read-only dialects.
  - The read-only guard from `db/sql/gorm/guard` is installed on the connection before the
    logging handle, the sessions and the transactions are derived from it. It refuses gorm's
    `Create`, `Update` and `Delete`, checks SQL set with `Exec` or `Raw` word by word, and
    checks every statement again as it is sent, `ExecInsert`'s included. The executors' `Exec`,
    `Find`, `Count` and `ExecInsert` mark the SQL a builder rendered, so the guard checks its
    shape only, and a builder read of a column named like a word the guard refuses, such as
    `copy` (or `lock` on Postgres), which the dialects write unquoted, runs. `ExecRaw`,
    `FindRaw` and `CountRaw` are not marked: their SQL is an app's, and such a word in it is
    refused unless quoted. The ORM reads through them, so on a read-only datasource an ORM
    read that names such a table or column is refused; read it with the session's builder and
    executor.
  - Postgres also asks the server to make every transaction read-only, with
    `default_transaction_read_only=on` in the DSN, so that a write that gets past both, such
    as one sent on the `*sql.DB` that `DB()` returns or one a function a `SELECT` calls runs,
    fails with SQLSTATE 25006. That error is the driver's (`*pgconn.PgError`), and does not
    wrap `core.ErrReadOnly`. It holds for as long as nothing switches the setting off on the
    pooled connection: the guard refuses `SET` and `set_config`, but a `set_config` it does
    not see, sent on `DB()` or run by a function, switches it off on that connection for the
    rest of its life, for every statement sent there afterwards, `DB()`'s included.
  - The parameter is left out when `options` set it themselves, off included, as a key of
    their own in any case, or with `-c` or `--` in `options`, however Postgres spells it there
    (`-c default-transaction-read-only=off` included); and when `options` set
    `target_session_attrs` to `read-write` or `read-only`, whose host check reads the setting
    and would then refuse every host, or take the primary for a standby. It is not left out for
    what the config does not show, `PGOPTIONS`, `PGTARGETSESSIONATTRS` or a service file, which
    pgx reads too: the added parameter overrides an `off` given there, and a
    `target_session_attrs` given there meets the host check above. Set those under `options`.
  - **Deployment note:** PgBouncer before 1.26 refuses every startup parameter it does not
    track, in every pool mode, so a `read_only` Postgres datasource behind one fails to connect
    with `unsupported startup parameter: default_transaction_read_only`. Either have PgBouncer
    track it, with `track_extra_parameters` (1.20 and later, on Postgres 14 and later; 1.26
    tracks it by default), or ignore it, with `ignore_startup_parameters`, or set
    `default_transaction_read_only: ""` under `options`, which sends nothing. Without the
    parameter, or with PgBouncer ignoring it, the server check is absent and the dialect and
    the guard refuse writes alone. `prefer_simple_protocol` has no bearing on it.
  - MySQL asks for nothing: the variable is `transaction_read_only` on MySQL 8 and
    `tx_read_only` on MySQL 5.7 before 5.7.20 and MariaDB before 11.1, and go-sql-driver sends
    a DSN parameter it does not know as a `SET` that fails the connection when the server does
    not know it either. On a server you know, set its variable under `options`; the server then
    refuses a write with error 1792, the driver's error.

  These are a safety net; a read-only principal is the guarantee. The dialect and the guard do
  not see what the server runs on a statement's behalf, such as a function a `SELECT` calls.
  On Postgres the server's check refuses a write made that way; on MySQL nothing refuses it,
  nor a write sent on the `*sql.DB` that `DB()` returns.
- `RequireOwnedDatasource`, `ResolveOwnedGorm`, `DomainDatasourceOf` and `OnOwnedDefault` in
  `command/db`: the ownership check the db commands make (see Changed); the datasource a
  registered domain belongs to, for an app's own schema-changing command, or the error a
  domain's naming method panicked with; and the wrapper that has `db:migrate` run a migration
  only on a `default` that can take it, which `DbProvider.Boot` puts on the sessions
  migrations. `ResolveGorm` is unchanged and checks no policy.
- `orm.CascadingSaves`, `interface{ CascadeSaves() bool }`. A model that returns true lets
  `Save` cascade into its related entities on an `external_schema` datasource, which is
  otherwise refused (see Changed). It is asked of each entity the cascade would reach, so a
  related entity's own relations cascade only if that entity opts in too. It changes nothing on
  a datasource gorgany owns.

#### Every engine: rendering seam and dialect capabilities

- A rendering seam for the condition family in `db/sql/core`: `RenderContext`,
  `ContextRenderer`, and `RenderCondition`, `RenderWhere` and `RenderHaving`. Conditions render
  themselves and `Condition.ToSQL` takes no dialect, so an engine could not quote the
  identifiers in a WHERE, HAVING or JOIN ON, or render the subqueries nested in one. Under a
  context it can: the context says what an identifier is and how it is quoted, how a subquery,
  an operator and an empty `IN` are rendered, and, with `Strict`, refuses what would otherwise
  degrade quietly. Every built-in condition gains `ToSQLContext`, and its `ToSQL` is
  `ToSQLContext(nil)`. `Condition` is unchanged, so app-defined conditions keep compiling and
  render through their `ToSQL`; one that embeds a built-in condition is rendered through its
  own `ToSQL` too, not the built-in's promoted `ToSQLContext`. SQL Server renders through the
  seam. Postgres and MySQL do not, and render what 2.4.3 did, apart from the `RawCondition` and
  `Clone()` fixes (see Fixed); `db/sql/core/testdata/conditions.golden` and
  `db/sql/builder/testdata/pg_mysql.golden` now pin that.
- `core.BindParameterLimiter` / `core.BindParameterLimit(d)` and
  `core.TriggerSensitiveReturning` / `core.ReturningBlockedByTriggers(d)`: optional dialect
  capabilities, probed the way `SupportsReturning` is. Postgres and MySQL do not declare them,
  so both probes answer there what callers assumed before they existed; the SQL Server dialect
  declares both, 2098 parameters and returning blocked by triggers.

#### SQL Server and Azure SQL: the engine

- A SQL Server and Azure SQL engine, `db/sql/gorm/sqlserver/v2`, behind the driver name
  `sqlserver_gorm` (`core.GormSQLServer`).
  `_ "github.com/osbits/gorgany/v2/db/sql/driver/sqlserver"` registers it with a SQL login, and
  `driver/sqlserver/azuread` (below) registers it with Microsoft Entra ID sign-in as well.
  `driver/builtin` imports neither, so an app on `builtin` links no SQL Server code until it
  adds one of them. It targets SQL Server 2016 or newer and Azure SQL Database.
  - Its dialect brackets every identifier, so EF Core names such as `[dbo].[2024Orders]` and
    `[Order]` work, in conditions too, through the rendering seam. It translates `Limit` to
    `TOP (n)`, `Offset` to `OFFSET … FETCH` (with `ORDER BY (SELECT NULL)` when there is no
    `ORDER BY`), `RETURNING` to `OUTPUT`, `DO NOTHING` to an `INSERT … WHERE NOT EXISTS` with
    locking hints, `DO UPDATE` to `MERGE … WITH (HOLDLOCK)`, `LATERAL` to `CROSS`/`OUTER APPLY`
    and `ILIKE` to `LIKE`, and a `DISTINCT` written into the first select item goes before
    `TOP`. Unlike Postgres's, the `DO NOTHING` translation fails a statement whose own rows
    share a key (Msg 2627), so deduplicate them first, and concurrent multi-row upserts whose
    keys overlap can deadlock (Msg 1205, which carries a hint); docs/DIALECTS.md says what to do
    about both. It refuses what T-SQL cannot express rather than emitting it, among others
    `DISTINCT ON`, `NATURAL JOIN`, `ORDER BY` in a subquery without `Limit`, a nested `WITH`,
    `FILTER (WHERE …)`, a `GROUP BY` position, a window frame T-SQL has no form for, Postgres
    and MySQL operators, and `search_path`; docs/DIALECTS.md, "What SQL Server refuses, and
    translates", has the full tables, each row with the test that pins it.
  - Its executor runs every statement through gorm, so gorm rewrites `?` to `@pN`. It binds a
    `time.Time` in UTC, since SQL Server stores a zoned time's wall clock in a `datetime2`, and a
    `json.RawMessage` as text rather than as `varbinary`. A builder write reports its own row
    count from `ROWCOUNT_BIG()`, not the driver's, which counts trigger rows; `ExecInsert` reads
    the key with `SCOPE_IDENTITY()`, which works on a table with triggers where `OUTPUT` does
    not (Msg 334). A statement from the builder, or from a raw path (`ExecRaw`, `FindRaw`,
    `CountRaw`, gorm's `db.Raw` and `db.Exec`), with more than 2098 bind parameters, counted
    after gorm expands `IN (?)` slices, is refused before it is sent; SQL that gorm builds
    itself (its chain API, `Create`, `Update`, `Delete`) is not counted, and reaches the server
    as Msg 8003. Every connection runs `SET XACT_ABORT ON`, so an error dooms the transaction
    as it does on Postgres. Server errors with a known cause, such as Msg 334, 544, 272, 8003
    and 1205, carry a hint that says what to change.
  - `read_only` and `external_schema` are enforced: the dialect refuses writes, the
    connection's guards refuse writes or DDL, and `read_only` also sets
    `ApplicationIntent=ReadOnly`.
  - `ssl` maps to go-mssqldb's `encrypt` and defaults to encrypted with the certificate
    verified; an Azure SQL host refuses anything weaker, and so does an Entra ID sign-in on any
    host, which also refuses `options.trust_server_certificate`, since either could hand its
    access token to whoever answers. `options` is a closed list, with snake_case names for
    go-mssqldb's spaced keys. A named `instance` is dialled through SQL Server Browser only on
    premises with no port; a set port wins, and an Azure host drops it, each with a boot
    warning. Pool settings left unset default to 10 open and 5 idle connections, closed after
    5 minutes idle or 30 minutes in all. At boot the datasource takes its first token, under an
    Entra ID method, and pings the server, trying five times over about fifteen seconds while
    Azure SQL answers that the database is resuming or busy (40613, 40501, 40197 and others),
    and failing at once on a failed login (18456) or a database the login cannot open (4060).
    With `lazy_connect` it does neither, and the first query does both. Every connection takes
    its token before it dials and signs in with that token, asking again only if it has expired
    by the time the login is sent: go-mssqldb would ask only after its prelogin and TLS, so a
    sign-in that waits on a person, as the first under `lazy_connect` with `interactive` or
    `device_code` does, would leave the connection idle until the Azure SQL gateway dropped it,
    and the query would fail with "write: broken pipe".

  docs/SQLSERVER.md, new, is the guide: the imports, the keys a DataGrip or SSMS connection maps
  to, signing in, adding an externally owned datasource to an app, mapping EF Core tables, SQL
  Server as the owned `default`, and the known limitations.
- In `db/sql/config`: `Auth`, the parsed `auth` block, whose `IsZero` reports a datasource
  without one; and `IsAzureSQLHost`, `AzureCloudOf` and `Suggest`. The first two recognise
  Azure SQL, Synapse and Fabric SQL endpoints by whole DNS suffix, and tell which cloud one
  belongs to: `AzureCloudPublic`, `AzureCloudUSGov` or `AzureCloudChina`. A host is recognised
  also when written as a connection string writes it, with `tcp:`, `,1433` or `:1433`, or
  `\instance`, and a comma-separated host list is recognised when any host in it is. `Suggest`
  is the "did you mean" matcher behind the config's own suggestions, exported so an engine can
  suggest its own vocabulary with the same threshold.

#### SQL Server: signing in with Microsoft Entra ID

- An authenticator registry for SQL Server's token sign-ins: `sqlserver.RegisterAuthenticator`,
  `RegisteredAuthMethods`, and the `Authenticator`, `AuthRequest`, `TokenSource` and
  `ExpiringTokenSource` types, with the method names as `AuthMethod*` constants. `auth.method`
  picks a registered method, and a datasource asks it for one token source, which the connection
  uses for every sign-in and whose sign-in in flight `Close` abandons. A source that is also an
  `ExpiringTokenSource` says when its tokens expire, so a connection whose token expired during
  its handshake asks again; the Entra ID package's is. The Entra ID methods register from a
  package of their own, `sqlserver.AzureADImportPath`, so an app on a SQL login links no Azure
  SDK. A built-in Entra ID `auth.method` without that import fails the boot with the import line
  and the file it goes in, `pkg/provider/bootstrap.go`. A method an app registers, under a name
  of its own or a built-in one, is used as it is. `auth.login_timeout` defaults to
  `sqlserver.DefaultInteractiveLoginTimeout`, five minutes, for `interactive` and `device_code`,
  to `sqlserver.DefaultManagedIdentityLoginTimeout`, two minutes, for `managed_identity`, and to
  `sqlserver.DefaultLoginTimeout`, one minute, for every other method. An `AuthRequest` names
  the database as the engine's errors do, in `Target` (`host:port/db`), so an authenticator's
  errors name it the same way, and the engine wraps them with the method and the database,
  which the authenticator therefore leaves out. `sqlserver.ResolveScope` and
  `sqlserver.ResolveCloud` give the token scope and the cloud a host's sign-in goes to.
- `db/sql/driver/sqlserver/azuread`, the Microsoft Entra ID sign-in for SQL Server and Azure SQL.
  Importing it, in place of `driver/sqlserver`, registers the driver and seven `auth.method`
  values: `interactive` (the system browser), `device_code`, `azure_cli`, `azure_default`
  (azidentity's DefaultAzureCredential), `service_principal`, with a client secret or a PEM or
  PKCS#12 certificate, and `managed_identity` and `workload_identity` (next entry). Each method
  that signs in at an Entra ID authority builds its azidentity credential with the authority of
  the host's cloud, public, US Government or China, as the token scope follows the host;
  `azure_cli` signs in to the cloud `az cloud set` chose, and `managed_identity` asks the
  platform's identity endpoint. For a host that is not an Azure SQL endpoint, such as a private
  endpoint's own DNS name, an `auth.scope` naming a cloud's Azure SQL selects that cloud's
  authority too; on an Azure SQL host, one naming another cloud is refused at boot. A
  certificate that cannot be read is named by its path, and the error says what is wrong with
  it: a PEM file given a password, an encrypted PEM key, or a PKCS#12 file in the AES and
  SHA-256 profile OpenSSL 3 and current Windows export by default, which azidentity cannot read
  (re-export it with `openssl pkcs12 -export -legacy`). Its content is never quoted.

  Each datasource has one credential and one token source, and shares neither with another
  datasource. The source hands every connection the same token. From its `RefreshOn` it renews
  the token in the background while connections keep using it, trying a failed renewal again
  after 30 seconds rather than on every connection; only within five minutes of the expiry do
  connections wait for the renewal, and if that fails while the token is still valid for a
  minute, they use the old one. Connections that open together share one request for a token,
  each waiting under its own context. That request runs under its own timeout,
  `auth.login_timeout`, and under the datasource's lifetime, which `Close` ends. `interactive`
  and `device_code` ask the person once per datasource: at boot, or on the first connection
  with `lazy_connect`, so an app with two such datasources asks twice. A token that cannot be
  renewed without them after that fails with an error naming the likely causes, after which
  the next connection tries again, and never opens a second prompt. No error contains a token.
  The package does not link go-mssqldb's own `azuread` package, which builds a credential, and
  so prompts, for every connection, nor azidentity's persistent cache, which links the operating
  system's keychain. The manual test against a real Azure SQL Database, behind the `azuresql`
  build tag, is compiled in CI by `go vet -tags=azuresql`.
- `auth.method: managed_identity` and `auth.method: workload_identity`, registered by
  `driver/sqlserver/azuread` as `sqlserver.AuthMethodManagedIdentity` and
  `sqlserver.AuthMethodWorkloadIdentity`, for deployed apps that should store no secret.
  `managed_identity` signs in as the managed identity of the Azure resource the app runs on: its
  default identity, usually the system-assigned one, or the user-assigned one that
  `auth.client_id`, `auth.resource_id` or `auth.object_id` selects. Setting two of those is
  refused, and so are a secret, a certificate, `redirect_url`, `tenant_id` and `token_file_path`.
  Unlike `azure_default`'s managed identity, it never reads `AZURE_CLIENT_ID`, so in a pod the
  workload identity webhook mutated it still signs in as the identity the config names. A
  platform that cannot select a user-assigned identity the requested way, such as Cloud Shell or
  Azure Arc, refuses it at boot. It asks the platform's identity endpoint, so it has no authority
  to choose, and only its token scope follows the host. Its `auth.login_timeout` default of two
  minutes covers the hundred or so seconds azidentity spends retrying an instance metadata
  service that answers 410 while it updates. MSAL caches its tokens for the whole process, so
  datasources on the same identity and scope may be handed the same token.
  `workload_identity` exchanges the Kubernetes service-account token projected into the pod.
  `auth.tenant_id`, `auth.client_id` and `auth.token_file_path` are each optional: one left empty
  comes from `AZURE_TENANT_ID`, `AZURE_CLIENT_ID` or `AZURE_FEDERATED_TOKEN_FILE`, which the AKS
  webhook sets, so `method: workload_identity` alone is enough there. One that neither the config
  nor the environment supplies fails the boot with an error naming the key and the variable;
  every other key is refused. It signs in at the authority of the host's cloud, and its
  `auth.login_timeout` defaults to one minute. Both renew their token as `service_principal` does
  and never ask a person. Under any other method, `sql` and an empty `auth.method` included, the
  refusal of `resource_id`, `object_id` or `token_file_path` names the method that takes it, and
  `azure_default`'s refusal of `client_id` names `managed_identity`. The go-mssqldb and ADO.NET
  spellings, such as `activedirectorymsi` and `activedirectoryworkloadidentity`, get a suggestion
  naming the gorgany method. docs/SQLSERVER.md says which variables each deployed method reads
  by itself.
- `auth.token_cache` (`memory`, the default, or `persistent`) and `auth.authentication_record_path`
  for `interactive` and `device_code`, and `db/sql/driver/sqlserver/azuread/persistentcache`, so
  that on a development machine a restarted process signs in without asking the person again.
  `token_cache` is folded like `method`, and `DataSource.Validate` refuses any other value
  (`config.TokenCacheMemory`, `config.TokenCachePersistent`). Every other method, `sql` included,
  refuses both keys, naming the methods that take them, and `authentication_record_path` is
  refused without `token_cache: persistent`. With `persistent`, the tokens go to the operating
  system's credential store, through azidentity's persistent cache: the keychain on macOS, which
  needs cgo, a file encrypted with a key in the kernel keyring on Linux, and a DPAPI-encrypted
  file on Windows. The first start asks the person, as `memory` does, and writes an authentication
  record, account metadata with no token in it, to `authentication_record_path` or under the
  user's cache directory as `gorgany/azuread/<hash>.json`. The file is written for its owner alone
  (0600, in a 0700 directory it creates) and replaced by a rename, never rewritten in place. On
  Unix, a record another user owns, or others can write, is ignored with a warning. A later start
  with a record for the account the config names, and the application and tenant where it names
  them as IDs, signs in from the cache without `Authenticate`, bounded like a renewal (the shorter
  of `login_timeout` and 60 seconds). A record for another account is ignored, so the datasource
  never signs in silently as someone the config does not name. If the cache cannot answer, the
  start asks the person once; if the silent sign-in runs out of time, or the datasource closes
  first, it asks nobody. A sign-in as an account other than `username`, which is only a login
  hint, is not remembered, and a warning says so; a record that cannot be written leaves the
  sign-in standing with a warning. The store links the keychain, so it registers from
  `azuread/persistentcache`, the only package that links azidentity's cache, the MSAL extensions
  or `github.com/keybase/go-keychain`. Without that import, `token_cache: persistent` fails the
  boot with the import line (`azuread.PersistentCacheImportPath`). `azuread.RegisterPersistentCache`
  is the seam it registers through, and panics on nil or a second registration. Built for macOS
  without cgo, or for a system azidentity keeps no cache on, the package still compiles and fails
  the boot with the reason. It is for development: the production image is built without cgo for
  `scratch`. docs/SQLSERVER.md, "Remembering the sign-in across restarts (development)", covers it.

#### ORM on tables another system owns

- `orm.TableWithTriggers`, `interface{ TableHasTriggers() bool }`. A model whose table has an
  enabled DML trigger that blocks `RETURNING` returns true, and `Create` and `Update` then read
  generated columns back without it. SQL Server refuses the `OUTPUT` clause `RETURNING` becomes
  on a table with a trigger on the statement's own action (Msg 334): a trigger on INSERT refuses
  every `Create`, one on UPDATE every `Update` of a model with `grgorm:"readback"` fields, and
  one on DELETE nothing the ORM sends. The hint Msg 334 carries names this interface for an ORM
  model, and `ExecInsert` for the builder. `Create` then inserts through the executor's
  `ExecInsert`, which on SQL Server reads the key with `SCOPE_IDENTITY()` in the same batch, the
  INSERT's own key and never one a trigger's INSERT made, and reads any other generated column
  with a `SELECT` keyed on it; `Update` re-reads the read-back fields with a `SELECT`.
  `SCOPE_IDENTITY()` reports only an `IDENTITY` key, so on such a table a key from a default or
  a sequence, a `NEWSEQUENTIALID()` key, and any key under an `INSTEAD OF INSERT` trigger has to
  be assigned by the entity; `VerifyModel` says so. It is asked only where the dialect reports
  that triggers block its `RETURNING` (`core.ReturningBlockedByTriggers`), so a model shared with
  Postgres keeps `RETURNING` there.
- `grgorm:"readback"` (`core.GorganyORMReadBack`, in `app/core`) marks a field whose column the
  server sets, such as a rowversion, a computed column or a default the app never writes.
  `Create` reads it back with the generated key, and `Update` reads it back after a write that
  succeeded, so the entity holds the row's value and the next update guarded on it matches.
  Where the dialect's `RETURNING` can be used, it is read in the statement itself:
  `UPDATE … RETURNING` on Postgres, and on SQL Server
  `UPDATE … SET … OUTPUT INSERTED.… WHERE …`, whose rows are the rows the UPDATE matched, so a
  guard still tells a lost write from a row that is gone. On MySQL, and on a table whose model
  implements `TableWithTriggers`, it is a `SELECT` by every key column after the INSERT or
  UPDATE, a statement of its own: a write another session commits between the two is what it
  reads, so the entity can take that write's rowversion without its values, and a guard on the
  rowversion then matches over it. On such a table, `Refresh` the entity before a guarded
  update that must not overwrite a write it has not seen. The tag does not stop a field being
  written, so a server-set column is usually tagged `gorm:"->"` too. It is matched as one whole
  comma-separated value.
- `orm.VerifyModel(ctx, session, model)`, which compares a hand-written model with the table
  it maps and returns an `orm.ModelProblem` (`Table`, `Column`, `Kind`, `Detail`) for each
  disagreement: a mapped column the table does not have, a NULLable column mapped to a Go type
  that cannot hold NULL (which a full-row `Update` overwrites with the zero value), a computed
  column a write would send, an IDENTITY column `Create` would send, an `autoIncrement` key
  nothing on the server generates (gorm makes every single integer key one unless it is tagged
  `autoIncrement:false`), a server default `Create` overrides (`grgorm:"readback"` is no
  exemption, since it does not stop the write), triggers that block the `RETURNING` of a
  statement the ORM sends without `TableHasTriggers`, a server-generated key `Create` cannot
  read back without `RETURNING`, and a primary key that is not the table's. The kinds are the
  `orm.Problem*` constants. It only reads, generates nothing and runs on a `read_only` and an
  `external_schema` datasource. On a datasource that reports its table traits (next entry),
  which the SQL Server one does, every check reads that one catalog query, which finds the
  table as the server resolves the name in the ORM's own statements: gorm's migrator is not
  asked, since for an unqualified name gorm.io/driver/sqlserver mixes in the columns of every
  schema's table of that name, and it cannot read a bracketed name. On one that does not, the
  column checks use gorm's migrator, and the trigger, computed-column and key-generation checks
  are skipped. It is meant to be run once per model mapped onto a schema another system owns,
  before the first write; docs/SQLSERVER.md, "Mapping EF Core tables", has a worked model and
  the authoring rules.
- `core.TableTraits` (the columns and which allow NULL, the enabled triggers that fire on INSERT,
  those of them that are `INSTEAD OF`, and those that fire on UPDATE, the IDENTITY column, the
  computed, rowversion and `GENERATED ALWAYS` columns, the defaulted columns, the primary key)
  and `core.TableTraitsReporter`, an optional datasource interface that reads them from the
  catalog. The SQL Server datasource implements it with one read-only `SELECT` over
  `sys.columns`, `sys.triggers` and `sys.trigger_events`, `sys.identity_columns`,
  `sys.default_constraints` and the primary key index, keyed by `OBJECT_ID` of the name
  bracketed as the dialect writes it, so `dbo.2024Orders`, `[dbo].[2024Orders]` and an
  unqualified `Orders2024`, in the login's default schema, resolve to the table the ORM writes;
  a three- or four-part name, another database's table, is refused. Postgres and MySQL do not
  implement it.

#### SQL Server as the owned `default`

SQL Server can be the `default` gorgany owns: it migrates up and down, seeds, diffs, stores and
sweeps database sessions, and runs under testsupport. docs/SQLSERVER.md, "SQL Server as the
owned `default`", covers each.

- `auth.BatchedExpiredDeleteSQLServer`,
  `DELETE TOP (?) FROM [sessions] WHERE [expiry] < SYSDATETIMEOFFSET()`, and
  `auth.BatchedExpiredDeleteSQLFor(dialect)`, which returns it for `"sqlserver"` and
  `auth.BatchedExpiredDeleteSQL` for any other name. `DbSessionRepository.DeleteExpired` runs
  the statement for the dialect the `default` datasource reports, and a datasource that
  reports none gets `BatchedExpiredDeleteSQL`, which is unchanged. SQL Server has neither
  `LIMIT` nor `NOW()`, and `SYSDATETIMEOFFSET()` compares instants against the
  `datetimeoffset` expiry, whatever the server's time zone. `AttributesMap` declares the
  attribute bag `nvarchar(max)` on SQL Server, where `text` is deprecated and not Unicode,
  and `text` elsewhere, as before.
- `migration.SessionsTableModelFor(dialect)`, the model the sessions migration uses on a
  dialect: on SQL Server `id` and `user_id` are `nvarchar(255)` and `attributes`
  `nvarchar(max)`, and elsewhere it is `SessionsTableModel()`, unchanged. The migration picks
  the model by the connection's dialect. On SQL Server the version migration's `Down` drops the
  column's DEFAULT constraint, which SQL Server names itself, before the column, which SQL
  Server otherwise refuses (Msg 5074). It runs in the transaction `db:migrate down` opens, so a
  failure takes both back. On SQL Server both migrations look `sessions` and its `version`
  column up where the unqualified name resolves, the login's default schema and then `dbo`, and
  so do `db:migrate` and `db:seed` for `migrations` and `seeders`. gorm's SQL Server migrator
  finds a table or column of that name in any schema, so a same-named table in another schema
  of the database, such as an externally owned one's, would otherwise be taken for gorgany's.
- `dbCmd.TransactionalDDLDialects` gains `"sqlserver"`, so `db:diff` runs on a SQL Server
  datasource. A live test runs `CREATE TABLE`, `CREATE INDEX`, `ALTER TABLE … ADD`, a foreign
  key and a column comment in a transaction and finds them gone after its rollback, and
  another runs the real `db:diff` on SQL Server, finds nothing it ran left behind, and then
  runs its draft there. On SQL Server the draft adds an extended domain's struct column as
  ``ALTER TABLE [<table>] ADD [<column>] nvarchar(255) NULL``; the Postgres statement is
  unchanged. A statement the diff runs with bound arguments, which on SQL Server is the
  `sp_addextendedproperty` call that stores a column comment, is drafted with its string
  arguments written in as literals, since the draft runs statements without arguments; one
  that binds anything else stops the diff before it writes a draft, with an error naming the
  statement. No statement the diff runs on Postgres binds an argument, so the statements in a
  Postgres draft are byte for byte what they were. The comment on the drafted migration's `Up`
  now says that `db:diff` drafts only for PostgreSQL and SQL Server, whose DDL a transaction
  rolls back, so a new draft differs from an older one in that comment.
- testsupport runs against SQL Server: `testsupport.DriverSQLServer` (`sqlserver_gorm`) and
  `Database.IsSQLServer()`. With `GORGANY_TEST_DRIVER=sqlserver_gorm` the environment's
  defaults follow the driver: port 14330, user `sa`, password `Gorgany-Test-1` and `SSL`
  `true`. A SQL Server database gets `options.trust_server_certificate: true` for a host that
  is not Azure SQL's and an `SSL` other than `strict`; `DatabaseConfig.TrustServerCertificate`
  and `GORGANY_TEST_TRUST_SERVER_CERT` override that, and a value other than true or false is
  a config error. So is an `SSL` the engine does not accept, such as a Postgres `require`
  left in `GORGANY_TEST_SSL`. A `Databases` list set in code gets no defaults: its `Password`
  is used as written, an empty `SSL` means the engine's default, encrypted, and an
  `SSL: "disable"` copied from the Postgres example turns encryption off. The harness creates
  the test database through `master` when it is missing, with `READ_COMMITTED_SNAPSHOT ON`,
  and only for a name of letters, digits and underscores and a host that is not Azure SQL's. A
  database with any other name that does not exist fails the test at once, saying so. It
  empties tables by switching their constraints off, deleting their rows in reverse order,
  reseeding each identity that has issued a value so that the next row gets the identity's
  seed, and switching the constraints back on `WITH CHECK`, reporting a failure of that last
  step even after an earlier one. SQL Server truncations on one engine run one at a time, since
  two could deadlock. testsupport still links no SQL Server code: a suite imports
  `driver/sqlserver`, and without it the harness fails the test naming that import. Postgres
  and MySQL get the settings and the statements they got before. docs/TESTING.md, "SQL Server",
  has the details.

#### Tests and CI

- `testsupport.Config.AllowAnyTarget` and `GORGANY_TEST_ALLOW_ANY_TARGET`, which switch off the
  harness's new target guard (see Changed). Like `KeepData`, the variable switches it on, never
  off.
- A live SQL Server for the framework's own tests: an `mssql-live` service under the
  `sqlserver` profile of `e2e/docker-compose.yml`, which `E2E_REQUIRE_SQLSERVER=1 sh e2e/run.sh`
  starts, and an `mssql` service in the CI live-db job. Both run the same pinned image,
  `mcr.microsoft.com/mssql/server:2022-CU27-ubuntu-22.04`, which is amd64-only.
  `E2E_REQUIRE_SQLSERVER=1` makes the SQL Server cases fail rather than skip when the server is
  unreachable, and fails a run in which none of them executed; `E2E_REQUIRE_LIVE` keeps meaning
  Postgres and MySQL, so a run without SQL Server is unaffected. The cases are in
  `e2e/tests/live_sqlserver*_test.go`, and the ORM cases that run on every engine gain a
  `sqlserver` subtest; docs/TESTING.md says how to run them, under Rosetta on Apple Silicon.

### Changed

#### db commands, the provider and session storage

- `db:migrate`, `db:seed` and `db:diff` refuse a datasource with `external_schema: true` or
  `read_only: true` before they send any SQL, their own `migrations` or `seeders` table
  included, and exit 2, as for a datasource that is not configured. The error names the flag
  and the key to change, and wraps `core.ErrExternalSchema` or `core.ErrReadOnly`;
  `external_schema` is named when both are set. `db:diff` checks this ahead of its dialect, so
  an external MySQL datasource is told about its schema, not about DDL that commits. A
  registered migration aimed at such a datasource makes every `db:migrate` run exit 2, and a
  registered seeder every `db:seed` run, whichever datasource it selects, rather than being
  skipped, since it can never run.

  **Upgrade note:** both flags are new in this release, so nothing that booted on 2.4.3 is
  refused. Delete or retarget any migration or seeder aimed at a datasource you mark
  `external_schema`.

  **Deployment note:** when you set `external_schema: true` on a datasource that has a
  `migrate-<name>` or `seed-<name>` service, remove the service in the same release, or the
  migrate or seed step exits 2 (DEPLOYMENT.md, "More than one datasource").
- `db:migrate up` and `db:seed` create their `migrations` or `seeders` table only when a
  migration or seeder targets the selected datasource. Otherwise they log that none does and
  send nothing. `db:migrate down` never creates the table: when no migration targets the
  datasource, or it has no `migrations` table, it logs that there is nothing to roll back and
  exits 0. A lookup of the table that fails, such as on an unreachable server, exits 2, as a
  failed read of the table does.

  **Upgrade note:** a datasource that nothing targets no longer gets an empty `migrations` or
  `seeders` table. `db:migrate down` on a datasource that no registered migration targets now
  exits 0 without reading `migrations`. It used to exit 2 when the newest row there had no
  registered code, which still happens once any migration targets the datasource; register
  the migration to roll it back. A run with nothing to do logs different lines, with the same
  exit status: `db:migrate up` logs `No migrations target datasource "<name>"` instead of
  `Migrating datasource "<name>"` and `Success`, `db:seed` logs `No seeders target datasource
  "<name>"` instead of `Seeding datasource "<name>"` and `Seeding finished.`, and `db:migrate
  down` logs `Nothing to roll back on datasource "<name>"` followed by `: no migrations target
  it` or ``: it has no `migrations` table``. A pipeline that looks for the old lines has to
  look for these as well.
- `db:diff` diffs only the domains of the selected datasource. A domain belongs to the
  datasource its `DbConnectionName()` (`core.DbConnectionNamer`) names, else its
  `DataSourceName()`, else `default`, and each one skipped is listed. In an app with no
  `default`, a domain that names none is diffed against the selected datasource, as before,
  and the run says how many were. Every registered domain used to be diffed, so a second
  datasource's tables were drafted as new tables for the first. Nor does it draft a
  constraint of a relation to another datasource's domain, or the struct column of another
  datasource's table that a domain extends; it lists each one, and a foreign key between two
  datasources that share a database is written by hand. Such a constraint sat on, or
  referenced, the other datasource's table: where that is another database the diff failed
  with the driver's error, and where it is the same one the draft altered a table whose
  schema may be another system's. Domains are diffed in the order of their registration keys,
  so one schema drafts one migration. A domain naming a datasource that is not configured
  exits 2, and so does one whose `DbConnectionName()` or `DataSourceName()` panics when
  asked, with an error naming the domain. Every domain in `./pkg/domain` must still be
  registered, whichever datasource it belongs to.

  **Upgrade note:** give each domain of a datasource other than `default` a
  `DbConnectionName()` that returns its name. Without one it counts as `default`'s: `db:diff`
  keeps drafting its table for `default`, and never for the datasource it is on. In an app
  with no `default`, `db:diff --datasource=<name>` diffs such a domain against `<name>`, as
  2.4.3 did, whichever `<name>` is selected.
- `db:diff`'s refusal of a dialect it does not run on says that the dialect commits DDL
  immediately only for MySQL, which does. Any other dialect missing from
  `TransactionalDDLDialects`, such as an app's own driver's, is told that its DDL is not known
  to roll back, rather than something that may not be true of it. Both name the dialects
  `db:diff` supports, now Postgres and SQL Server.

  **Upgrade note:** the MySQL refusal keeps its wording, with `sqlserver` added to the dialects
  it lists. A script that matches the refusal of another dialect by its text has to match the
  new wording.
- `db:migrate` runs the two sessions migrations only on a `default` configured without
  `external_schema` or `read_only`. Otherwise it leaves them out of the run, whichever
  datasource it selects, and logs why at info level: their DDL would create a table in
  another system's schema, or be refused. `DbProvider.Boot` still adds them to every app,
  wrapped with `OnOwnedDefault`, and `db:migrate` asks when it runs, so a `default` an app
  registers on the DBContext after `DbProvider.Boot` counts.

  **Upgrade note:** a `default` without either flag gets both migrations, as before. With no
  `default`, see Fixed. The two entries `DataContext.Migrations()` holds for them are
  wrappers now, so a type assertion to `*migration.SessionsMigration` no longer matches them;
  their names are unchanged.
- `auth.session.storage: database` refuses a `default` with `external_schema` or `read_only`.
  `DbProvider.Register` panics, so the boot exits 2, with an error that wraps the sentinel and
  names the alternatives. `auth.DbSessionRepository` refuses the same by itself, before it
  opens a session: every operation on an `external_schema` default, whose `sessions` table
  would be the schema owner's, and `Save` and the deletes on a `read_only` one, where
  `FindById` still reads.

  **Upgrade note:** the flags are new in this release, so nothing that booted on 2.4.3 is
  refused.

  **Deployment note:** before you mark `default` `external_schema` or `read_only` with
  database sessions, configure the database gorgany owns as `default` and this one under its
  own name, or switch to `memory`, which is only correct for a single instance
  (DEPLOYMENT.md, "More than one instance").

#### Configuration and boot

- An unresolved placeholder in `databases.<name>.auth.client_secret` or
  `databases.<name>.auth.certificate_password` stops the boot, as one in `auth.jwt.secret`
  does. It is not blanked, and `KeepUnresolvedLiterals()` does not change that. A blank
  credential sends whoever debugs the sign-in failure to the wrong place: an empty secret reads
  as "none configured", an empty certificate password as "not encrypted". With `lazy_connect`,
  that failure would also arrive on the first request instead of at deploy. The error names the
  key and the variable, and is reported together with any unresolved security key.
  Only an unresolved placeholder stops it: a variable that is set but empty boots with the
  empty value. `databases.<name>.password` still blanks with a warning. `docs/DEPLOYMENT.md`,
  `docs/PROJECT_STRUCTURE.md` and `MIGRATE_TO_V2_PROMPT.md` now list these keys among those
  that stop the boot.

  **Upgrade note:** up to and including 2.4.3, a datasource with an `auth` key failed to boot
  as an unknown key. So this affects only an app that reads `databases` itself and keeps one of
  these two keys there under a placeholder. Set the variable in every environment, or move the
  key.
- The unknown-driver error names the one import that registers a framework driver, and says
  that `driver/builtin` does not include SQL Server, and where the import goes:
  `pkg/provider/bootstrap.go`, next to the other driver import. For `sqlserver_gorm` it also
  names `driver/sqlserver/azuread`, which registers the driver with the Entra ID sign-in. The
  empty-registry hint lists `driver/sqlserver` and `driver/sqlserver/azuread` as well.

  **Upgrade note:** the text of both messages changed after their first sentence, which is
  unchanged. MIGRATION_v2.md §21 quotes the new empty-registry message.

#### ORM

- `orm.Find` returns the error of a query that failed. It checked the error from rendering the
  query where it meant the result of running it, so a lost connection, a missing table or a
  column the driver could not scan came back as a nil entity and no error, which reads as "not
  found". A row that is not there is still not an error: `Find` returns nil for it. `Find` also
  refuses a model with a composite primary key, with `orm: Find(id) cannot address the
  composite primary key of <table> (<columns>); query by every key column`, and sends nothing.
  One id cannot address one row there: it queried the first key column alone and returned
  whichever row the server produced first. Query such a model with `FirstByQuery` and a
  condition per key column.

  **Upgrade note:** code that maps every `Find` error to "not found", as `docs/app-template`'s
  `note_service.go` does, answers as before, but a real failure such as a lost connection now
  hides behind that answer instead of never being seen. Code that treats an error as a failure
  and a nil entity as a missing row now sees those errors. On Postgres that includes an id the
  key column cannot hold, such as a non-numeric id for an integer key or a malformed one for a
  `uuid` key (SQLSTATE 22P02): it used to read as "not found" and is now an error, so such a
  handler answers a URL with a bad id with a 500 where it answered 404. MySQL still finds no row
  for a non-numeric id, with a warning, and returns nil and no error. Parse or validate an id
  taken from a request before passing it to `Find`.
- On an `external_schema` datasource, `Save`, `Create`, `Update` and `UpdateExisting` refuse to
  cascade into related entities unless the model implements `orm.CascadingSaves` and returns
  true. The error is `orm: refusing to cascade Save into relation "<path>" on an
  external_schema datasource; save related entities explicitly or implement CascadeSaves()`,
  and it wraps `core.ErrExternalSchema`. Another system owns the related tables there too, and a
  cascade writes into tables the caller never named. Before writing anything, `Save` walks every
  related entity the cascade would save, however deep, and asks each one that holds a relation
  the cascade would write whether it opts in. So a refused `Save` writes nothing, neither the
  entity's own row nor a related entity's, also when the entity opted in and a related entity
  did not. `<path>` names the relation from the saved entity, as `Items`, or `Items.Tags` for a
  relation of a related entity. Only a relation the cascade would write counts: a nil has-one
  or belongs-to, and an empty has-many, pass. A many-to-many slice that is set but empty, or
  loaded and then set to nil, counts, because saving it deletes the entity's join rows. A
  many-to-many element that the cascade would find already stored, and so not save, is checked
  all the same. `SaveRelations` refuses the same way. A datasource gorgany owns cascades as
  before.

  **Upgrade note:** `external_schema` is new in this release, so nothing that saved on 2.4.3
  is refused. A model on an `external_schema` datasource whose `Save` relies on the cascade
  gets the refusal: save the related entities with their own ORM, or implement
  `CascadeSaves()` returning true once the related tables are known to be safe to write.
- The ORM writes what gorm's permission tags allow. An INSERT leaves out a field gorm will not
  create and an UPDATE one it will not update: `gorm:"->"` (and `->:false`), `<-:false`,
  `<-:create` on an update, `<-:update` on an insert, and `-:all`. The walks read only the
  column name from the schema before, so a model could not map a column the server refuses to
  be written, such as a rowversion (Msg 272). A field without a permission tag is written as
  before: `TestExistingFixturesKeepTheirColumnLists` pins the INSERT and UPDATE lists of every
  model the ORM's tests use. A zero primary key is left to the server when gorm's schema calls
  it auto-increment — an `autoIncrement` tag, or the single integer key gorm makes one by
  default — rather than by the tag heuristic that took every integer `primaryKey` for one.

  **Upgrade note:** a field tagged `->` or `<-:…` is no longer written where the tag says it is
  not; drop the tag if the column has to be written. Three zero keys are written differently:
  an integer `ID` field without a `primaryKey` or `autoIncrement` tag (gorm's default
  auto-increment key), whatever other tag it has, such as `gorm:"column:id"`, is left to the
  server, where it was written as `0`; a key tagged `autoIncrement:false`, and the first column
  of a composite integer key, are written even when zero, where they were left out; and a nil
  pointer key gorm calls auto-increment is left out, where it was written as NULL. Tag a key the
  server generates `autoIncrement`, and one the caller assigns `autoIncrement:false`.
- A generated key `Create` cannot read back is an error: `orm: the INSERT into <table> succeeded
  but the generated key could not be read back ([<columns>]); the row exists: the INSERT left
  primary key column "<column>" to the server, which did not report the value it generated`. It
  was a warning in the log and a nil error, which left the entity with a zero key that every
  relation saved against it then stored, and a retry wrote the row twice. The read-back is
  keyed by every key column; for the value of a key column the INSERT wrote, see Fixed. A model
  with several auto-increment key columns is refused before its INSERT is sent rather than
  after. A model without a primary key has nothing to select its row by and no key to lose, so
  its defaulted columns are still only warned about, and its `Create` succeeds.

  **Upgrade note:** the error says the row was written; do not retry the `Create`. It is
  reached only where `RETURNING` is not used — MySQL, and a SQL Server table with
  `TableHasTriggers` — and only for a key column the INSERT left to the server, an
  auto-increment key left zero or a `gorm:"->"` key, that the server did not report: a table
  whose key is not its auto-increment column behind a model that says it is, or on SQL Server
  one of the keys the `orm.TableWithTriggers` entry lists as ones `SCOPE_IDENTITY()` cannot
  report. `VerifyModel` reports each of these before the first write.
- `Create` of a model gorm cannot parse is refused with `cannot create domain: orm: cannot read
  the primary key of <type>: <gorm's error>` before its `BeforeSave` and `BeforeCreate` hooks
  run and before anything is sent, as `Update` and `Delete` already were. It used to be inserted
  all the same, with the Go field names standing in for the columns the schema could not name,
  and the server's refusal of that INSERT was the only error.

  **Upgrade note:** such a model's hooks no longer run on `Create`; fix what gorm's error names.
- A many-to-many load joins the related table on the column the join row references, its
  primary key or the column a `references:` tag names, where it compared the join column with a
  column called `id`. The `ON` is still built from `?.` identifier placeholders, now four, so
  Postgres and MySQL send the names as written, a digit-leading or non-ASCII table name
  included, and for a related table keyed by `id` send the SQL they did; SQL Server's rendering
  brackets each name. The batch load's select list is two items instead of one string.

  **Upgrade note:** a many-to-many relation to a table keyed by anything but `id` loads now,
  where it failed on an unknown column or joined the wrong rows.
- The batch relation loads behind `Preload`/`With` split an `IN` list that does not fit the
  dialect's bind-parameter limit (`core.BindParameterLimit`) into several queries and merge
  their rows, and order a preload condition map's columns by name. Postgres and MySQL declare
  no limit, so there it is one query, as before. `Preload` does not reach these loads today for
  a model whose key field is not named like its column, such as `ID` for `id`: it reads the
  parent's key through `meta.PrimaryKey`, a column name, as a Go field name, finds nothing and
  loads nothing. That defect predates this release and is not changed by it; the split takes
  effect once it is fixed. The stale-row `DELETE` of a many-to-many `Save` cannot be split,
  since each statement would delete what the others keep, so a relation that keeps more related
  rows than one statement can bind beside the owner's key is refused, before anything is
  written: on SQL Server, more than 2097.

  **Upgrade note:** only SQL Server declares a limit, so nothing that worked on Postgres or
  MySQL changes.

#### testsupport and CI

- testsupport refuses a target it must not empty, since it empties every table its migrations
  create: an Azure SQL, Azure Database for PostgreSQL or Azure Database for MySQL host on any
  driver, a driver other than `postgres_gorm`, `mysql_gorm` and `sqlserver_gorm`, and a
  `sqlserver_gorm` database without `test`, `tests` or `testing` as a word of its name (so
  `gorgany_test` passes and `LatestOrders` does not) or that is `master`, `model`, `msdb` or
  `tempdb`. The refusal is a config error, so it fails the test whether `RequireDatabase` or
  `MustDatabase` asked, and it covers a `Databases` list set in code as well as the
  environment. A driver that is not registered in the test binary now fails at once, naming
  the import that registers it; it used to be retried for the whole engine wait and then
  skipped, as though the engine were down. So does a setting the driver refuses. The harness
  truncates Postgres and MySQL as before, and SQL Server with a sequence of its own (see
  Added); any other driver is an error, where it used to be emptied as though it were MySQL.

  **Upgrade note:** a Postgres or MySQL suite on a local engine is unaffected. A suite pointed at
  an Azure database host, or at an app's own driver, now fails; set
  `GORGANY_TEST_ALLOW_ANY_TARGET=1` for a target known to be disposable, and use
  `IsolateByRollback` with an app's own driver. A suite whose driver is not imported into the
  test binary now fails where it skipped; add the import the error names.
- The CI live-db job is named `live PostgreSQL, MySQL and SQL Server`, and proves each engine
  ran by the PASS lines of cases pinned by name rather than by a case-insensitive grep for the
  engine's name, which any case named for the engine satisfied whether it passed or not, and
  it fails when a live case skipped. Its testsupport step requires a SQL Server pass as well as
  a Postgres and a MySQL one, and the testsupport live suite finds each engine through the
  same `E2E_*_HOST` and `E2E_*_PORT` variables as the e2e live suite, where it used to
  hard-code the ports.

  **Upgrade note:** a branch protection rule that requires the check `live PostgreSQL and
  MySQL` has to require the new name instead.

#### Dependencies

- `go.mod` requires `github.com/microsoft/go-mssqldb v1.11.2` and
  `gorm.io/driver/sqlserver v1.6.4`, linked only through `driver/sqlserver`. go-mssqldb is
  required at v1.11.2 by name: without it, module selection picks v1.9.6, which lacks two
  v1.10.0 fixes the engine relies on: reading a table with triggers, and refusing a statement
  after the server has rolled back a transaction under `XACT_ABORT`, which v1.9.6 ran as its
  own auto-committed statement. It brings `github.com/golang-sql/civil`,
  `github.com/golang-sql/sqlexp` and `github.com/shopspring/decimal` as indirect requirements.
- `go.mod` requires `github.com/Azure/azure-sdk-for-go/sdk/azidentity v1.14.1` and
  `github.com/Azure/azure-sdk-for-go/sdk/azcore v1.23.1`, with
  `github.com/Azure/azure-sdk-for-go/sdk/internal v1.12.0`,
  `github.com/AzureAD/microsoft-authentication-library-for-go v1.8.0`, `github.com/pkg/browser`
  and `github.com/kylelemons/godebug` as indirect requirements, linked only through
  `driver/sqlserver/azuread`; and `github.com/Azure/azure-sdk-for-go/sdk/azidentity/cache
  v0.4.0`, with `github.com/AzureAD/microsoft-authentication-extensions-for-go/cache v0.1.1` and
  `github.com/keybase/go-keychain v0.0.1` as indirect requirements, linked only through
  `driver/sqlserver/azuread/persistentcache`. `db/sql/driver/builtin/split_test.go` pins
  which package links what.
- Module selection moves `github.com/stretchr/testify` to v1.12.1 (with
  `github.com/stretchr/objx` v0.5.3), `golang.org/x/crypto` to v0.55.0, `golang.org/x/text` to
  v0.41.0 and `golang.org/x/net` to v0.58.0. testify 1.12 no longer requires
  `github.com/davecgh/go-spew` and `github.com/pmezard/go-difflib`, and `go mod tidy` drops them
  and two other indirect requirements nothing needs any more, `github.com/rogpeppe/go-internal`
  and `github.com/sourcegraph/conc`. The go and toolchain directives are unchanged.

  **Upgrade note:** run `go mod tidy` after upgrading. The modules gorgany now requires enter
  your module graph, and `go.sum` grows with them, although your app links none of the SQL
  Server or Azure code unless it imports `driver/sqlserver`, `driver/sqlserver/azuread` or
  `persistentcache`. Your own module's testify, x/crypto, x/text and x/net move up with it.

### Fixed

#### Query builder

- `core.RawCondition` consumed its own `Args` while expanding `"?."` placeholders, so it
  rendered correctly once. Rendering it again — a builder rendered twice, or a builder and its
  `Clone()`, which share their conditions — found the identifier args gone and sent the SQL
  with `"?."` as written, or substituted whatever args were left. A placeholder that ran short
  of args fell back to the SQL as written with only the args not yet consumed, and the path
  for SQL without `"?."` returned the condition's own `Args` slice, so appending to the result
  could write into the condition. A render now leaves the condition alone and returns args of
  its own: every render is the same, and the fallback returns every arg as given.

  **Upgrade note:** Postgres and MySQL output changes in two cases. A `"?."` RawCondition
  rendered more than once now expands on every render. One whose placeholders run short of
  args now falls back with all of its args: `? = ?.id` with `[5]` was sent with no args and is
  now sent with `[5]`. In both, 2.4.3 left the `"?."` in the SQL it sent, where the server
  reads it as a value placeholder followed by `.<column>`. A second render that failed that
  way now runs. A placeholder that is short of args still fails, now with every arg bound, so
  supply the one it is missing.
- `Builder.Clone()` dropped `OrderByField.Raw` from ORDER BY and from a window's ORDER BY. Every
  clause method clones, so `OrderByRaw(expr, dir)` followed by any other builder call rendered
  `expr` as untrusted data: quoted when it looked like a column, bound as a value otherwise.
  `OrderByRaw("RANDOM()", "desc").Limit(5)` ordered by a bound constant, `ORDER BY ? DESC`. The
  same happened to an `OrderByRaw` inside a subquery an outer builder copied. `OrderByRaw` is
  now emitted verbatim wherever it sits in the chain, as it always was when called last.

  **Upgrade note:** on Postgres and MySQL an `OrderByRaw` followed by another call now reaches
  the server as written. A mixed-case column name passed to it loses the quoting 2.4.3 added
  by accident: `OrderByRaw("CreatedAt", …)` rendered ``"CreatedAt"`` on Postgres and
  `` `CreatedAt` `` on MySQL, and now renders `CreatedAt`, which Postgres folds to
  `createdat`. Pass a column to `OrderBy`, or quote it yourself. Text passed to `OrderByRaw`
  is SQL and is no longer bound, so request-derived input must never reach it, as its
  documentation has always said.

#### Executors and db commands

- The Postgres and MySQL executors' `ExecInsert` sent its INSERT on the handle's pool,
  `db.ConnPool`, which gorm keeps as the `*sql.DB` even inside a transaction. On a
  transaction's executor the INSERT therefore ran on another pooled connection, outside the
  transaction, and survived its rollback. On MySQL that is the path the ORM's `Create` takes.
  It now goes to the statement's pool, which is the transaction there.

  **Upgrade note:** an `ExecInsert` inside a transaction now commits or rolls back with it.
  Code that relied on the INSERT surviving a rollback has to run it outside the transaction.
- `db:migrate --datasource=<name>` failed in an app with no `default` datasource, whichever
  datasource it named, with `migration "create_sessions_table" targets datasource "default",
  which is not configured`. `DbProvider.Boot` attaches the sessions migrations, which run on
  `default`, whatever is configured. `db:migrate` now leaves them out when there is no
  `default` (see Changed), so an app with only named datasources, and its sessions in memory,
  can migrate them.
- `db:diff` recorded into its draft every statement sent through gorm's `Exec` on the
  datasource while it ran, another session's on the pool included, since gorm keeps callbacks
  on the handle every session of the datasource shares rather than on the diff's transaction,
  and it left the recorder registered after it returned. It now records only what runs on its
  own transaction's connection, and removes the recorder when it returns. The CLI exits after
  the command, so what met this was a test, an embedding tool or anything else sharing the
  pool in the same process.

#### ORM

- `orm.All`, `orm.Count` and `Preload`'s loads read a model whose `TableName()` differs from
  its type's default name from the default-named table. They have no entity to ask, so they
  asked `var sample T`, a nil `*T` for a pointer model, and `GetTableName` answered a nil
  pointer or a zero value from the naming strategy without calling `TableName()`. `Find` and
  the `*ByQuery` methods asked gorm's schema and read the right table. `All` and `Count` now
  ask the schema too, and `GetTableName` calls `TableName()` on a zero value of the type for a
  nil pointer or a zero value, whichever receiver it has, as gorm does. A non-zero value whose
  `TableName()` has a pointer receiver is now answered by it as well.

  **Upgrade note:** on a model whose `TableName()` differs from the default name, `All`,
  `Count` and `Preload` now return the rows of the table it names, not of the default-named one,
  and `GetTableName` names that table.
- `orm.CountByQuery` counted the wrong thing in most shapes. It called
  `Select("COUNT(*)").From(<model table>)` on the caller's builder, so:
  - ORDER BY, LIMIT and OFFSET stayed, and a page's total was at most the page size;
  - `Select` appends, so a builder that had selected columns counted with
    `SELECT a, b, COUNT(*)`: a DISTINCT or UNION query, or a grouped one with a select list,
    failed;
  - `From` replaces the FROM clause, so the caller's own table or subquery was swapped for the
    model's table.

  A grouped query without a select list came out right only because gorm counts the rows a
  count query returns when there is more than one, so one group was counted as the number of
  rows in it.

  It now works from a copy of `qb.Build()`, so the builder is unchanged, and renders through
  the builder's dialect. ORDER BY, LIMIT and OFFSET are dropped, the select list is replaced
  by `COUNT(*)`, and the model's table is used only when the builder has no FROM. A grouped,
  DISTINCT or UNION query is counted as a derived table, `SELECT COUNT(*) FROM (…) AS
  gorgany_count`, with any WITH moved to the outer query. A DISTINCT, including one written as
  `Select("DISTINCT …")` or `Select("DISTINCT(…)")`, or a UNION keeps its columns, since they
  are what make rows distinct. A grouped query keeps its columns when every one is named once,
  since its GROUP BY may name a column by alias or position and a HAVING may name an alias on
  MySQL. Otherwise, with no select list, a star, or an unnamed column such as a bare
  `COUNT(*)`, they become `1 AS gorgany_one`, since the number of groups does not depend on
  them; a star under GROUP BY is an error on Postgres and on MySQL's `ONLY_FULL_GROUP_BY`.

  **Upgrade note:** a derived table needs every column named once, and MySQL refuses a
  repeated name with error 1060. So a DISTINCT or UNION count whose columns are not all plain
  or dotted identifiers, one in parentheses, or `expr AS alias`, or that repeat a name (the last
  part or the alias, case-insensitively), is refused with `orm: CountByQuery cannot wrap a
  DISTINCT/UNION query with unnamed or duplicate columns (…); alias them`. So is a star beside
  a JOIN or another column. Alias the columns it names. A grouped count whose columns become
  `1 AS gorgany_one` while its GROUP BY names a select-list alias or position is refused too,
  with `orm: CountByQuery cannot wrap a grouped query whose GROUP BY refers to its select list
  (…) while that list cannot be kept (…); alias its columns`, since the alias would be gone and
  the position would group by the constant. A HAVING that names an alias beside such columns is
  not detected, and fails on the server. A builder holding an INSERT, UPDATE or DELETE is
  refused too; it used to be executed.

  **Upgrade note:** `AllByQuery` and `FirstByQuery` still replace the builder's FROM with the
  model's table. A builder whose FROM names another table or a subquery is now counted from
  that source while its page is read from the model's table, so the two disagree. Leave the
  FROM unset, or set it to the model's table, on a builder passed to both.
- `orm.Delete` addressed the row by its primary key's Go field name, `WHERE UserID = ?` for a
  column called `user_id`, and wrote that name into `meta.PrimaryKey`. It now uses the column
  name for both.

  **Upgrade note:** after `Delete`, `meta.PrimaryKey` holds the column name, `user_id`, where it
  held the Go field name, `UserID`, as after the other operations.
- On a composite primary key, `Update`, `UpdateExisting`, `Delete` and `Refresh` addressed the
  row by the first key column only. `Update` rewrote, and `Delete` removed, every row sharing
  that column, and `Update` wrote the other key columns back into the row.
  `UpdateExisting`'s check for a row that is gone asked the first column only, so a sibling row
  answered "still there". `Refresh` reloaded whichever row shared the first column. Every key
  column is now in the WHERE, by column name, and none is in the SET list. A key column whose
  value is zero is refused with `orm: primary key column "<column>" of <table> is zero`, as a
  zero single key always was, and errors that name the key name every column. `Refresh` also
  found the key field by comparing lowercased Go names with the column name, so a key such as
  `UserID`/`user_id` was "not found", and a row that was gone panicked. It now returns
  `orm.ErrRowGone` for that. A pointer key column is judged by the value it points at, so `&0`
  is refused like `0` rather than sent, and messages print the value, not the pointer.

  **Upgrade note:** `Update`, `UpdateExisting` and `Refresh` refuse an entity whose schema gorm
  cannot parse, as `Delete` already did, instead of addressing it through a column called `id`.
  A composite key with a zero part, or a pointer key pointing at a zero value, is now refused by
  `Update`, `UpdateExisting`, `Delete` and `Refresh`, where it was sent; address such a row with
  the query builder.
- `orm.Update`, `UpdateExisting` and `Save` wrote to the wrong row when a key column was changed
  in memory and named in `meta.DirtyColumns`. The ORM does not remember the key a row was
  loaded with, so the WHERE read the new key, and the key column was left out of the SET list:
  the row holding the new key had its other columns overwritten with this entity's, the row the
  entity was loaded from was left untouched, and no error was returned. On a composite key such
  an update rewrote every row that shared the first key column instead. A dirty set that names
  a key column is now refused before anything is sent, with `orm: cannot change primary key
  column "<column>" of <table> through Update; delete the row and create it again`. A key
  changed in memory without being named in `DirtyColumns` still addresses the row that holds
  the new key, as it always has.

  **Upgrade note:** code that moved a row to a new key this way, on purpose, now gets the
  refusal. Delete the row and create it under the new key, or run an UPDATE of the key column
  with the query builder.
- `orm.UpdateExisting`, and an `Update` guarded by `meta.UpdateGuard`, reported success without
  checking the row for a model whose every column is a key column, such as a join row. Its
  SET list is empty, so no statement is sent, and the check that follows the statement was
  skipped with it. The check now runs without the statement, as a read of the key and any
  guard, and when a guard misses, a second read of the key alone: a row that is gone is
  `orm.ErrRowGone`, and one whose guard does not match is `orm.ErrRowConflict`.

  **Upgrade note:** on such a model, a missing row is now `orm.ErrRowGone` and a guard that does
  not match `orm.ErrRowConflict`, where both returned nil; handle them as for any other model.
- `orm.Refresh` overwrote every relation field with nil, since it reads the row and not its
  relations, while the meta still recorded the relations as loaded. The next `Save` read a
  loaded many-to-many relation as cleared and deleted all of the entity's join rows. `Refresh`
  now leaves relation fields as they were.

  **Upgrade note:** code that relied on `Refresh` to clear relation fields finds them as they
  were; clear them itself, or load them again with `LoadRelation`.
- Saving a many-to-many relation addressed its join rows by one owner column and one related
  column, picked by overwriting a variable in a loop over the relation's references. On a
  composite key the stale-row DELETE for an owner keyed by (tenant, id) removed its join rows in
  every tenant, and for a related entity keyed by (tenant, code) the tenant was written into the
  code column and every join row of the owner was deleted, the one being kept included. Such a
  relation is now refused on every datasource, before anything is written, with `orm: Save
  cannot write many-to-many relation "<path>": its join table <table> links a composite key
  (<columns>), which Save would address by one column; write its join rows explicitly`. The
  join row's related column also stored the related entity's first key column whatever the
  relation referenced. It now stores the referenced column, such as `Code` for a relation
  tagged `references:Code`.

  **Upgrade note:** a model with a many-to-many relation keyed by more than one column on
  either side can no longer be saved with that relation set, or loaded and cleared. Write its
  join rows with the query builder, and leave the relation nil and unloaded on the entity you
  save.
- A field tagged `gorm:"-:all"` was written by `Create` and `Update` under an empty column name,
  which no engine parses. It is left out, as `gorm:"-"` always was.
- `Create` matched the generated columns an engine reported to the model's columns by exact
  name only, so a column Postgres folds, such as `RETURNING Id` coming back as `id`, was silently
  left unset. A name that differs only in case now matches when no exact one does.
- Where `Create` reads generated columns without `RETURNING` — MySQL, and a SQL Server table
  with `TableHasTriggers` — the generated key the executor reported replaced the key column the
  INSERT had just written. The reported value is the table's auto-increment or `IDENTITY`
  column's, which need not be the key: on a table keyed by a caller-assigned column beside a
  separate `IDENTITY`, the read-back selected another row, and the entity came back with that
  row's key and rowversion, so its next guarded `Update` overwrote that row. The reported value
  now keys only an auto-increment key column the INSERT left out; a key the INSERT wrote stays
  the entity's. `VerifyModel` reports such a key as `autoincrement_without_identity`: tag it
  `autoIncrement:false`.

### Security

- A type error in `databases.<name>.password`, or in a value under `options`, put the value
  into the boot error, as in `key 'password' must be a string, got float64 (1234.5678)`. The
  error lands in the deploy log, and options are where a driver's own credentials go. Both
  errors now name the key and the type only, and so do those for the new `auth` secrets. An
  unquoted int or bool is still read as the password it spells, as before.

### Verification

- `go build ./...`, `go vet ./...`, `go vet -tags=azuresql ./db/sql/driver/sqlserver/azuread`
  and `go test -race -count=1 ./...` pass. `db/sql/core/testdata/conditions.golden` and
  `db/sql/builder/testdata/pg_mysql.golden` were generated from 2.4.3 and have not been
  regenerated since, so every Postgres and MySQL rendering they pin is 2.4.3's, byte for byte.
- The live e2e suite, run as the CI live-db job runs it (`go test -tags=livedb ./e2e/tests`
  under `E2E_REQUIRE_LIVE=1` and `E2E_REQUIRE_SQLSERVER=1`, with the cases that compile without
  the tag left out by `-skip`; docs/TESTING.md, "The framework's live suite"), passes against
  SQL Server 2022 CU27 (`mcr.microsoft.com/mssql/server:2022-CU27-ubuntu-22.04`), PostgreSQL 16
  and MySQL 8, with no case skipped. The testsupport live suite
  (`go test -tags=livedb ./testsupport`) passes on all three; its one skip is the subtest that
  proves an unreachable engine skips. `E2E_REQUIRE_SQLSERVER=1 sh e2e/run.sh`, which builds the
  images and runs the fixture and live suites inside the compose network, passes too; its two
  skips are the SQL Server gate's own tests of skipping. All of these ran on Apple Silicon,
  with the amd64-only SQL Server image under Rosetta, which Microsoft does not support. The CI
  live-db job runs the same suites on amd64, with the new SQL Server cases it requires and its
  check that no live case skipped. It had not run on this branch when these notes were written;
  its first run is the push of this release.
- Microsoft Entra ID: every `auth.method` is tested with stand-in credentials, and the
  datasource end to end, through the engine, the token source and go-mssqldb's connector,
  against an in-test server that speaks just enough TDS to take or refuse a login and answer a
  batch, over TLS from the first byte (`ssl: strict`) or negotiated in prelogin (`ssl: true`),
  and that can drop a connection left idle before its login as the Azure SQL gateway does
  (`azuread/data_source_test.go`). One method has connected to a real Azure SQL Database for
  this release, from an application built on this branch, as a principal that may only read:
  `interactive` under `lazy_connect`. Before every connection took its token before it dials, a
  run that asked the person lost its first connection to the gateway while they signed in, and
  a later one with `auth.token_cache: persistent` connected by resuming that sign-in from the
  operating system's credential store. Since, a first run with the in-memory token cache has
  asked the person, who took about three minutes over the sign-in, and then connected; the
  in-test server reproduces the lost connection under the old order. No other method has
  connected. The manual test against a real database,
  `go test -tags=azuresql ./db/sql/driver/sqlserver/azuread -run AzureSQL -v` with the
  `GORGANY_AZURESQL_*` variables, is compiled by CI and has not been run. The persistent token
  cache's other paths are tested with a stand-in cache.
- `govulncheck ./...` (govulncheck v1.8.0, vulnerability database of 2026-09-24, Go 1.26.6)
  reports no vulnerability in code gorgany calls or in a package it imports. It lists five in
  modules gorgany requires, in packages it does not import: GO-2026-6354 and GO-2026-6355 in
  `golang.org/x/crypto/ssh` (x/crypto v0.55.0, fixed in v0.56.0), GO-2026-6179 and
  GO-2026-6180 in `golang.org/x/mod/sumdb` (x/mod v0.38.0, as in 2.4.3, fixed in v0.40.0), and
  GO-2026-5932, `golang.org/x/crypto/openpgp`, which is unmaintained and has no fix.

---

## [2.4.3] - 2026-09-26

### Fixed

- `testsupport`'s default harness (`Main`, `RequireDatabase`, `MustDatabase`, and any
  `New(Config{})`) read only the connection variables. `GORGANY_TEST_ISOLATION`,
  `GORGANY_TEST_ENGINE_WAIT`, `GORGANY_TEST_KEEP_DATA` and `GORGANY_TEST_MIGRATE_DOWN` were
  ignored, so `GORGANY_TEST_ENGINE_WAIT=2s` still waited 30s for an absent engine. Now every
  field left zero in a `Config` takes its variable, then its default, and fields set in code
  keep their values. Two behaviours change as a result:
  - an unknown `GORGANY_TEST_ISOLATION` now fails the test instead of being ignored;
  - `GORGANY_TEST_KEEP_DATA` and `GORGANY_TEST_MIGRATE_DOWN` also switch on a harness
    configured in code that left those fields false.

---

## [2.4.2] - 2026-09-26

### Fixed

- `db:seed` could leave a seeder half-applied, or applied but unrecorded, and in the second case
  exit `0`. It opened a transaction for the run, then saved every model, and wrote the `seeders`
  row, on the connection pool instead. A model that failed to save left the seeder's earlier
  models committed and the seeder unrecorded, and the run panicked (exit `2`). A row that could
  not be written was not checked, so the seeder stayed applied but unrecorded and the run exited
  `0`. Either way the next `db:seed` saved the models again, duplicating them or failing on a
  unique constraint. A failed read of the `seeders` table counted as "not seeded", and the
  commit's error was discarded. The idle transaction also held a connection for the whole run,
  so on a datasource with `properties.maxOpenConnections: 1` the command hung at its first read.
  Each seeder's models and its `seeders` row are now saved in one transaction, a failed save,
  insert, commit or read fails the run with exit `1`, and the seeders after it do not run. A
  seeder only writes rows, which PostgreSQL and InnoDB both roll back, so a failed seeder leaves
  nothing behind on either engine. `docs/PROJECT_STRUCTURE.md` no longer says seeders are not
  atomic.
- `sh e2e/run.sh` in one checkout or git worktree tore down a run in progress in another.
  The script named no compose project, so Compose derived `e2e` from the compose file's
  directory for all of them, and each run's opening `down -v` and its exit trap deleted the
  other run's containers and volumes mid-test. A run now defaults to a project of its own,
  `gorgany-e2e-<pid>`, which also keeps two runs in one checkout apart; an explicitly set
  `COMPOSE_PROJECT_NAME` is still used. Because the name is new every run:
  - the teardown adds `--rmi local`, so the four images each run builds do not pile up;
  - `INT` and `TERM` now exit through the trap, so an interrupted run is still torn down under
    dash, which skips an `EXIT` trap on a signal. The next run's opening `down` used to clear
    up after an interrupted run, but it no longer shares the name.

---

## [2.4.1] - 2026-09-26

### Added

- `TransactionalDDLDialects` in `command/db`: the GORM dialects `db:diff` runs on, `postgres`
  by default.

### Fixed

- `db:diff` on a MySQL datasource applied the schema changes it was meant to report. It finds
  differences by running the migrator's `CREATE TABLE` and `ALTER TABLE` inside a transaction
  and rolling back. MySQL commits DDL implicitly, so the rollback discarded nothing. The tables
  and columns were created in the database being compared, and the migration `db:diff` wrote
  then failed there with `Error 1050: Table '…' already exists`. When a domain failed partway,
  the earlier tables stayed and no migration was written. Verified against MySQL 8.4.
  - `db:diff` now refuses any datasource whose dialect is not in `TransactionalDDLDialects`,
    before it runs anything, and says to write that datasource's migrations by hand.
  - A GORM `DryRun` session is not a substitute. The diff's later steps read back what its
    earlier ones created, so a dry run emits UNIQUE and CHECK constraints that the
    `CREATE TABLE` before them already declares, and that migration fails too.

  **Upgrade note:** if `db:diff` ever ran against a MySQL database, the tables it created are
  there with no migration recorded. Compare `SHOW TABLES` with your migrations before
  deploying one that creates them.
- `db:diff`'s check for the struct-model column of an `extends` table queried
  `information_schema` through `db.Builder()`, which is always `default`, and did not filter
  by schema. A diff of another datasource checked the wrong database, and on Postgres a table
  of the same name in another schema could satisfy the check. It now asks the selected
  datasource's migrator, which looks in the current schema. It also checked for the configured
  column (`gorm.model.embed.structColumn`) and then added `model_struct`, so a configured name
  was never added. It now adds the configured name.

---

## [2.4.0] - 2026-09-26

### Fixed

- `cli db:seed --datasource=<name>` and `cli db:diff --datasource=<name>` exited 2 with
  `flag provided but not defined: -datasource`, although 2.0.0 listed `--datasource` for both.
  A seeder that declares `DataSourceName()` for a datasource other than `default` could
  therefore never run. The console's flag parser rejects every flag a command does not declare,
  and neither command declared it; `db:migrate` escaped only because the parser stops at its
  positional `up`. `SeedCommand` and `DiffCommand` now declare `--datasource`, and a
  resolver-level test covers the db commands. `db:migrate` still takes the flag only after `up`
  or `down`.
- `db:migrate up` could record a migration that had not committed, and exit 0. It discarded the
  commit's error, then wrote the `migrations` row on the connection pool, outside the
  transaction, without checking that error either. A migration whose COMMIT failed (a deferred
  constraint, or a transaction that a swallowed error had aborted) was recorded as applied with
  its schema change rolled back. One whose row could not be written stayed applied but
  unrecorded, and ran again on the next deploy. The row is now written in the migration's own
  transaction, a failed commit or insert fails the run with exit `1`, and a failed read of the
  `migrations` table no longer counts as "not applied". MySQL commits DDL implicitly, so there a
  migration that fails part-way still keeps the statements before the failure.
- `db:diff` generated migrations that did not run in `db:migrate`'s transaction. `Up()` called
  `dbGorm.DB()`, which on that transaction returns the underlying pool, so a failing statement
  left the earlier ones applied and the migration unrecorded. `Down()` returned `nil`, so
  `db:migrate down` recorded a rollback that changed nothing. Every `"` was stripped from the
  statements, which broke identifiers that need quoting. The draft now:
  - runs each statement with `dbGorm.Exec(…).Error` on the transaction, verbatim;
  - returns a "not reversible" error from `Down()`;
  - declares `DataSourceName()` for the datasource it diffed, so a `--datasource=<name>` draft
    is not applied to `default`;
  - is gofmt'd and written `0644`, not `os.ModePerm`. `db/migration` is created with its parents
    when missing.

  Drafts generated earlier keep their old shape. `docs/PROJECT_STRUCTURE.md` lists what to
  change in them.

---

## [2.3.2] — 2026-09-26

### Added

- `app.server.timeout.shutdown` (`app.ConfigShutdownTimeout`, default `30s`) bounds a
  graceful shutdown. `app.ShutdownTimeout()` returns the value in effect.
- `db.DBContext.Close()` closes every registered datasource and reports each failure.

### Changed

- On `SIGTERM` or `SIGINT`, `ServerApp` now drains in order: in-flight requests,
  `JobProvider`'s scheduler, then the async subscribers of the bound `core.IEventBus`. After
  that it closes `DbProvider`'s datasources, all within the shutdown timeout.
  - Stopping the scheduler cancels the context each running job was given, which
    `core.IJob.Run` documented and nothing did.
  - At the deadline the server closes the connections still open and leaves the datasources
    open. It logs what it stopped waiting for and exits `1`. A clean shutdown exits `0`.
  - A second signal ends the process at once.
  - Before, `Shutdown` had no deadline and nothing stopped the scheduler or waited for the
    bus.

  **Deployment note:** give the orchestrator a grace period longer than the timeout.
  Compose and `docker stop` default to 10 seconds, so set `stop_grace_period` on the app
  service. The template's `deploy/compose.prod.yml` now sets `40s`.
- `ServerApp.Shutdown` can be called more than once, and concurrently. Later callers wait
  for the first drain and return its result. When application code calls it, `Run` waits
  for that drain before returning.
- `ConsoleApp` with no command now exits `2`, and says so on stderr, before booting. It
  printed a message and exited `0`, so a deploy step that lost its arguments passed.

### Fixed

- Every shutdown logged `Error while the http server is running: http: Server closed`
  through `Panicf`. `ListenAndServe` returns `http.ErrServerClosed` as soon as `Shutdown`
  begins, and the serving goroutine treated it as fatal. With a request in flight the panic
  won the race: the process exited with status 2 and the request got no response.
  `ErrServerClosed` is now the normal end of serving. `app/shutdown_signal_test.go` sends a
  real `SIGTERM` mid-request to a child process to pin this down.
- `ServerApp.Run` assigned `httpServer` on the serving goroutine and `Shutdown` read it on
  the main one. That was a data race, and a signal that arrived before the goroutine ran
  would have found nil. The server is now built before serving starts. A port that cannot be bound is reported from `Run`, not from a
  goroutine.

---

## [2.3.1] — 2026-09-26

### Security

- The e2e image no longer carries the working tree. `e2e/docker-compose.yml` (and CI's
  `docker build -f e2e/Dockerfile .`) build with the repository root as the context and
  `COPY . .`, and there was no root `.dockerignore`, so a local `sh e2e/run.sh` sent the
  whole checkout to the daemon and baked it into the image: `.git`, IDE and agent state
  (`.claude` worktrees are whole copies of the tree), `.env` files, and git-ignored private
  keys at the root. A root `.dockerignore` now excludes version-control, editor and agent
  state, anything key-like (`id_*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `.netrc`,
  `.git-credentials`), every `.env` except the tracked `e2e/fixture-app/.env`, patches,
  `docs/app-template` (its own module, which the image never builds), and the `*/resource`
  output unit tests leave behind. What reaches the daemon is now the tracked tree, less the
  patch and `docs/app-template`. It is a denylist rather than the allowlist
  `docs/DEPLOYMENT.md` recommends for applications, because the image compiles every
  framework package and an allowlist would go stale with each new one. Images and build cache from earlier local runs still hold what
  was in the tree then: remove the `e2e-*` images and run `docker builder prune`, and rotate
  any key that was in the checkout if such an image ever left the machine.

---

## [2.3.0] — 2026-09-26

### Added

- `docs/PROJECT_STRUCTURE.md`: the recommended application layout, which until now was
  written down nowhere. It covers:
  - one directory per binary, `cmd/app` and `cmd/cli`;
  - a composition root in `pkg/provider` with separate server and console bootstrappers,
    so `cli db:migrate` no longer starts the job scheduler;
  - a `deferred` bootstrapper, so provider constructors run after `.env` and the config
    are loaded;
  - what goes where, the import policy, generated-code ownership, and the ordered
    `db/migration.All()` list shared by the provider and the tests;
  - the event bus's constraints, CSRF and same-origin wiring, and the documentation an
    application keeps.
- `docs/APP_TESTING.md`: test tiers selected by build tags; route-contract tests (a golden
  route inventory, handler resolvability, sign-in coverage, spec parity); the integration
  tier on `testsupport`; and an e2e harness that runs the production image, not `go run`.
- `docs/API_CONTRACT.md`: `api/openapi.yaml` and `api/routes.txt`, the tests and the spec
  linter that keep them true, the envelope and what each status means, and versioning.
- `docs/DEPLOYMENT.md`: the image (scratch, non-root, `MODE=prod`, `CMD` rather than
  `ENTRYPOINT`, a HEALTHCHECK that boots nothing), allowlist ignore files, configuration
  rules, the Makefile, the pipeline, and releasing with a backup, migrations and seeders
  before the roll. It also covers several datasources and several replicas, upgrades, and
  observability.
- `docs/app-template/`: a working application in that layout, as its own Go module outside
  `./...`. It builds, lints clean, passes its unit and integration tiers, and its e2e suite
  passes against its own production image.

### Changed

- The e2e fixture app's server entry point moved from `e2e/fixture-app/cmd/server` to
  `e2e/fixture-app/cmd/app`. Its entry points now follow the recommended layout (`cmd/app`,
  `cmd/cli`).
- `db:diff`'s "new domain detected" hint named a v1 registrar path (`registrar/models.go`)
  and a single-file command (`go run cmd/cli.go`). It now names
  `go run ./cmd/cli domains:register`, which rewrites `pkg/provider/domains.go`, and
  `IDomainContext.RegisterDomain`. The comment in the `domains:register` template matches.

### Fixed

- `domains:register` wrote `pkg/provider/domains.go` unformatted, which failed any `gofmt -l`
  gate the moment it ran, and created it with `os.ModePerm` (0777 before the umask, usually
  0755). It now gofmts the output and creates the file `0644`. An existing file keeps its
  mode: run `chmod 644 pkg/provider/domains.go` once.

---

## [2.2.0] — 2026-08-02

> **This supersedes 2.0.0, which is burned.** A second security audit of the tree that
> resulted from the 2.0.0 remediation found thirteen further release blockers and no
> confirmed Critical. All thirteen are closed here, together with three Medium findings
> that live in the same functions and would otherwise have been re-opened immediately.
> `v2.0.0` was tagged and never released; anyone who pulled it should read
> `MIGRATION_v2.md` §35–§49 as well as the rest.

### Security — release blockers closed

| ID | What it was |
|---|---|
| SEC-H01 | A stale replica restored revoked session state. The cache won over the row for everything but a *later* expiry, and every write re-sent the whole struct — so a routine heartbeat put back an MFA flag, an identity or a long expiry another replica had just cleared. |
| SEC-H02 | Database-backed session mutations discarded persistence failures. `/csrf` handed out tokens the store never received. |
| SEC-H03 | Login could fail after issuing a live authenticated session: the cookie went out at session creation, and nothing rolled back. The user was told the login failed and was signed in on the next request. |
| SEC-H04 | `ISessionRevoker` was optional, and the fallback reported every successful delete as "the session was live" — which is the one answer that turns the rotation guard off. |
| SEC-H05 | A failed logout was recorded as a tombstone, so the next request minted a replacement and overwrote the client's only handle on the still-live session. |
| SEC-H06 | "Nobody is logged in" and "we could not find out" were one value, so a store that blinked served everyone as a guest — and guests were exempt from `RequiredRoles`, so a rule requiring `admin` admitted anonymous visitors. |
| SEC-H07 | `GetAccessibleEntitiesWithFields` returned its input unfiltered after one type-level check. |
| SEC-H08 | **Authorization SQL injection.** User attributes were substituted into `DBFilter.Field`, which is emitted as SQL. A username of `x' OR 'a'='a` produced a predicate true for every row. |
| SEC-H09 | Owner and access-level rules read `Allowed` and ignored `RequiredRoles`, and the access level is a free-form string the application's own entity returns. |
| SEC-H10 | `/public/*` served the whole `resource/` tree — temp uploads, template sources, translations, configuration. |
| SEC-H11 | A multipart part naming an incompatible DTO field panicked *after* writing the upload, orphaning it. Unauthenticated, repeatable disk fill. |
| SEC-H12 | The built-in browser login accepted an unprotected form POST. |
| SEC-H13 | Seventeen reachable vulnerabilities, a dead chi v1 module path, and no CI of any kind. |

Riding along, because they are the same functions: **SEC-M02** (multipart limits counted
map keys, and `FormFile`/`GetFiles` enforced neither the total nor the count cap),
**SEC-M05** (tombstone lifetime, session-id length cap, cardinality bounds) and
**SEC-M11** (`MaxFilters`/`MaxSorts` were configuration nothing read).

### Also fixed — found while implementing, not in the audit

- `ResponseWriterWrapper`'s promoted `ReadFrom`/`WriteString`/`Flush`/`Hijack` were in the
  method set while their embedded interface fields were nil, so a type assertion succeeded
  and the call dereferenced nil. `http.ServeContent` reaches `ReadFrom`.
- `DBJoin` bound its right key as a *value*, so every join-based RBAC filter compared a
  column to the name of the other column.
- `CustomFilters` role keys were looked up lower-cased against maps every shipped example
  keys upper-case, so those filters never matched at all.
- `getUserContextValue` defaulted an unknown key to the caller's user id — a mistyped
  `tenant_id` compared the tenant column to a user id.
- `newSessionWithoutUser` created the row and then generated the CSRF token, orphaning the
  row if that failed.
- `isOwner` passed `context.Background()` into application code, and inferred ownership
  from an entity id that happened to equal the caller's.
- `AccessControlConfig.DefaultRoles` was written by the builder and read by nothing.

### Corrections to the audit

Three findings were overstated and one was wrong; the fixes are shaped accordingly.

- **SEC-H01** — row *deletion* was already authoritative. The defect was in-row state.
- **SEC-H03** — the "pre-login CSRF token crosses the boundary" claim was already handled
  on the success path. The load-bearing defect is cookie ordering and the absent rollback.
- **SEC-H08** — only `Field` was exploitable; `Value`, `Values` and `Pattern` were already
  bound. Conversely the audit understated the operator problem: an unrecognised operator
  *dropped* the filter, and a dropped restriction is no restriction.
- **SEC-H12** — the claim that `CSRFMiddleware` fails open with no session is **false**. It
  rejects, and an existing test pins that. Nothing was changed there.

### Breaking

Every one of these has a section in `MIGRATION_v2.md`.

| Change | Kind |
|---|---|
| `core.ISessionStorage` embeds `ISessionRevoker` | source |
| `sessions` table gains a `version` column (`add_sessions_version_column`) | schema |
| `DBFilter.Field` is an identifier; raw SQL moves to `RawSQL`/`RawArgs` | source, config |
| `ApplyDBFiltersToQueryBuilder` and the `PaginationParams.Apply*` family return errors | source |
| `/public/*` serves only `resource/public`; `resource/assets` must move | behaviour |
| `MultipartFile.PublicPath()` is a rooted single-segment URL | behaviour |
| `POST /login` and `POST /logout` require a same-origin request | behaviour |
| Guests are no longer exempt from `required_roles`; a failed identity lookup denies | behaviour |
| Ownership and access-level rules are role-checked and can deny | behaviour |
| Upload limits apply uniformly across DTO parsing, `FormFile` and `GetFiles` | behaviour |
| chi import path is `github.com/go-chi/chi/v5` | source |
| An expression in a condition's identifier slot must be `dbCore.Raw` | source |

### Added

- `core.ISessionWriteStatus`, `core.ISessionRevocationStatus`, `model.ComplexityLimiter`,
  `model.IdentityResolutionReporter` — all optional interfaces, so nothing downstream breaks.
- `dbCore.Raw`, `dbCore.Identifier`, `dbCore.IsSimpleIdentifier`, `dbCore.ValidatingCondition`.
- `orm.EntityMeta.DirtyColumns`, `orm.EntityMeta.UpdateGuard`, `orm.ErrRowConflict`.
- `middleware.SameOriginMiddleware` and `RouteProvider.EnableSameOriginProtection`.
- A `csrf` view helper, and `core.CSRFFormFieldName`.
- `controller.NewPublicControllerAt`, `core.HEAD`.
- CI: `.github/workflows/ci.yml` and `.github/workflows/govulncheck.yml`. There was none.

### Verification

`go build ./...`, `go vet ./...`, `go test ./...` and `govulncheck ./...` all pass;
govulncheck reports **zero** reachable vulnerabilities, down from seventeen, with no
exception file. `go test -race` passes on every package this work touched. The live
PostgreSQL and MySQL suites are wired into CI but **have not been executed here** — see
the note in `SECURITY_RELEASE_BLOCKERS.md`; that criterion is still outstanding.

---

## [2.0.0] — 2026-08-02

> **The `v2.0.0` tag predates this entry and must be re-cut.**
>
> A `v2.0.0` tag was created locally on `fd0d31e` and never pushed — `git ls-remote
> --tags` shows `v1.5.2` and earlier and no `v2.0.0`. Everything in the security round
> below landed *after* that tag, so the tag does not point at the tree this entry
> describes. Delete it and re-tag the release commit. Because the tag was never
> published, no consumer can have resolved `v2.0.0` to the older tree, and this stays
> one 2.0.0 release rather than becoming a 2.0.1: there is nothing to be compatible
> with. `constants.go` still reads `FrameworkVersion = "2.0.0"` and is correct.

### Why 2.0.0 and not 1.6.0

This release contains source-breaking changes, so a major bump is required:

- `dbCore.IQueryBuilder.ToSQL()` returns `(string, []any, error)` instead of
  `(string, []any)`, and the interface gained a `Dialect()` method.
- Every `dbCore.SQLDialect` method returns an `error`; `FormatGroupBy` takes the
  whole `*GroupByClause`; and the interface gained `Name()` and
  `QuoteIdentifier()`.
- `v2.NewDataSource(map[string]any)` returns `(IDataSource, error)` instead of
  panicking.
- `provider.EventProvider.Boot` no longer returns an `error` (it previously did
  not satisfy `core.IProvider` at all).

The security round added a second wave of source breaks, all in the session and auth
layer: every `core.ISessionStorage` mutator returns an `error`, `GetSessionById`
returns `(ISession, error)`, `core.IAuthStrategy.Logout` returns an `error`,
`core.SessionCookieName` is gone, and `core.HttpAccessCommand` /
`core.HttpFilterCommand` / `middleware.AccessCheckerMiddleware` are deleted. See
**Security** below and MIGRATION_v2.md §24–§34.

There are also five **behaviour** changes that no compiler will catch — a memoized
query builder, `json:"-"`, a role-mismatch status code, `OPTIONS` routing, and
connection-pool limits that start being enforced. Those are the ones most likely to
surprise, and they are why [`MIGRATION_v2.md`](MIGRATION_v2.md) leads with them.

`e2e/fixture-app`, the only v1.5.1-compatible sample app in this repo, needed **no
source changes** for the database and routing work, which was a useful signal about
that part's blast radius. The security round changed that: the fixture needed three
edits — `grghttp.PublishSession` after `Login`, a `Logout` that reports the error it
now receives, and a `JWT_SECRET` long enough to boot with. Those three are a fair
sample of what a real app has to do. An app that calls `builder.ToSQL()` directly,
implements `SQLDialect`, implements `core.ISessionStorage`, has its own login
handler, or relies on any of the behaviour changes will need work.

### Security

This section is first because it is the reason the tag has to be re-cut, and because
most of what is in it also breaks source or behaviour — the entries below are the ones
to read before the `Breaking` list, not after it.

A pre-release audit (`SECURITY_RELEASE_BLOCKERS.md`, rev 2) produced eight
release-gating findings. All eight are fixed here, together with the defects the fix
work itself turned up: a login handler that donated accounts, a second dead
authorization interface, a session middleware that never told the request its session
had been rotated, a CSRF regression introduced by the first version of the rotation
fix, and an identity-resolution amplification introduced by the first version of the
RBAC fix. `SECURITY_RELEASE_BLOCKERS.md` carries the per-finding status and the
regression test that fences each one.

Two of these are, by a distance, the most likely to be noticed on upgrade:

1. **The session cookie is renamed, which logs every signed-in user out.** See below.
2. **`/public/*` no longer renders SVG.** An `<img src="/public/logo.svg">` breaks.
   See below.

#### The session cookie is `__Host-` prefixed by default, logging every session out

`core.SessionCookieName` (the constant, `"GRG_SESSION_ID"`) is **gone**. The cookie is
now named `__Host-GRG_SESSION_ID` unless the app opts out. A browser holding the old
cookie sends a name the framework no longer reads, so on the first request after the
upgrade every signed-in user starts a fresh anonymous session. There is deliberately no
fallback to the old name: reading the unprefixed cookie when the prefixed one is absent
reopens exactly the hole the prefix closes.

The prefix is the load-bearing part of the session-fixation fix. An unprefixed name is a
token *any* host under the registrable domain can write, even when the app's own cookie
is host-only: `sibling.example.com` sends
`Set-Cookie: GRG_SESSION_ID=chosen; Domain=example.com; Path=/login`, RFC 6265
serialises the more specific path first, `http.Request.Cookie` returns the first match,
and the framework reads the identifier the sibling chose. A browser refuses to let any
other host set a `__Host-` cookie for yours.

| Configuration | Cookie name | Why |
|---|---|---|
| default (nothing set) | `__Host-GRG_SESSION_ID` | Secure, `Path=/`, no `Domain` |
| `auth.session.cookie.secure: false` | `GRG_SESSION_ID` | a `__Host-` cookie is only accepted when Secure |
| `auth.session.cookie.domain: example.com` | `GRG_SESSION_ID` | a `__Host-` cookie may not carry a `Domain` |

Both fallbacks are explicit opt-outs, keep the pre-upgrade cookie name, log nobody out —
and keep the exposure. The form in use is logged once, with its reason, on the first
resolution. New API: `core.SessionCookieBaseName`,
`core.HostPrefixedSessionCookieName`, `auth.SessionCookieName()`,
`auth.SessionCookieDomain()`, `auth.ConfigSessionCookieDomain` and
`auth.NewSessionCookie(value, maxAge, sameSite)` — the only correct way to build the
cookie, since the name, `Secure` and `Domain` are one decision and a `__Host-` name
paired with a `Domain` is a cookie no browser keeps. The old constant was **not** kept
as a deprecated alias: code reading the cookie under a hard-coded name would still
compile and would silently read the wrong cookie. See MIGRATION_v2.md §24.

#### `Login` rotates the session identifier, and callers must republish

`StandardAuthStrategy.Login` used to assign the user id to whatever session the client
presented. A party who can plant a session cookie in someone's browser therefore held a
live cookie for the victim's authenticated session from the moment the victim signed in;
neither existing rotation trigger helped, because both fire on idleness and age and the
victim's own page loads keep the activity stamp fresh. `Login` now revokes the presented
session, mints a fresh identifier, carries over only the user id and last-activity
stamp, and issues a **new** CSRF token. It fails closed: if the old session cannot be
revoked or the new one cannot be persisted, it returns an error and no session.

Because the identifier changes, the session the request resolved on the way in no longer
exists when `Login` returns, and two places cache it for the life of the request — the
message's session scope, and the message context, which the strategy consults *before*
the cookie. New helper `http.PublishSession(message, session)` updates both, drops the
per-request identity memo, and rewrites `X-CSRF-Token` on the response. **Any app with
its own login handler has to call it.** See MIGRATION_v2.md §25.

Two consequences worth knowing: a login response now carries two `Set-Cookie` headers
for the session when the request arrived without one (middleware starts a session, login
rotates it) — a hand-written client that takes the *first* match picks up an identifier
that has just been revoked; and every login creates and immediately revokes one extra
session.

#### Session revocation fails closed, and works across replicas

Revocation was fail-open and raceable. Storage failures were discarded, so a logout that
could not delete the server-side session still expired the browser's cookie and reported
success. The mediator's cache decided whether a session existed and was never
revalidated, so a logout handled by one replica left the session authenticating on every
other replica indefinitely. A concurrent request could re-publish a session a logout had
just removed, and rotation then laundered it into a new durable row. The attribute map
was marshalled for the database under no lock, which is `fatal error: concurrent map
iteration and map write` — a runtime fatal `RecoveryMiddleware` cannot contain.

- `core.ISessionStorage`'s four mutators return `error`; `GetSessionById` returns
  `(ISession, error)`, distinguishing "no such session" from "the store could not
  answer". `core.IAuthStrategy.Logout` returns `error`.
- `core.ISession` and `core.ISimpleStorage` are **deliberately unchanged and stay
  void.** See MIGRATION_v2.md §26 for what that means if you implement one.
- New optional `core.ISessionRevoker` (`RevokeSession(id) (bool, error)`), so rotation
  can refuse to carry a user id over from a session somebody already revoked.
- `DbSessionMediator.GetSession` consults the row on every call. The cache still
  guarantees one session object per identifier per process, but no longer decides
  whether the session exists.
- Every accessor on `auth.Session` and `auth.DbSessionEntity` takes the session's mutex,
  `GetUserId` included. The mediator persists a detached `Snapshot()` rather than the
  live entity.
- `auth.ISessionRepository.DeleteById` returns `(bool, error)`;
  `DbSessionRepository.DeleteById` is one `DELETE` rather than find-then-delete, so
  revoking twice is no longer an error that left the cache entry alive.
- `LoginController.Logout` redirects with a flash naming the failure instead of
  pretending the logout happened.
- `StandardAuthStrategy.Logout` invalidates the request's identity memo. Without it the
  memo key (session id plus user id) is unchanged across a logout and the revoked
  session is still on the message context, so anything access-controlled rendered later
  in the same request would be filtered for the user who just logged out. A logout that
  *failed* to revoke deliberately keeps the memo, because the caller is still
  authenticated.

See MIGRATION_v2.md §26.

#### `POST /login` always verifies the credentials it is given

`LoginController.Login` answered an already-authenticated request with a redirect home,
so the posted credentials were never compared to anything. Turned around, that is an
account donation: a party who can plant a cookie plants their own **signed-in** session,
the victim's login bounces off the guard, and the victim spends the visit inside the
planted account while the planter holds a live cookie for it. The guard is removed.
Authenticating over a live session is safe precisely because `Login` now replaces the
session rather than reusing it. `GET /login` keeps its redirect — a GET carries no
credentials. A failed attempt deliberately changes nothing: ending the live session on a
failed attempt would be a remote logout for anyone able to make a browser post the form.
Both handlers now `return` after redirecting; `ShowLogin` used to render the login form
into a response that already carried the 301.

#### JWT configuration fails closed

Nothing validated `auth.jwt.secret` anywhere. An app could boot — server or CLI, dev or
prod — with the key absent, empty, a YAML null, whitespace, an unresolved
`${JWT_SECRET}` literal, or short enough to guess, and then sign and accept tokens with
it. `GenerateJwt(user, "")` returned a working token and a `nil` error. Four boundaries
now refuse an unusable key: `AppProvider.Boot` (panics, via `provider.ValidateJwtConfig`),
`config.ResolveEnvPlaceholders` (registers the placeholder default so an absent key
becomes visible to the security-relevant guard at all), the exported `JwtService`
methods, and `JwtAuthStrategy.IsRequestMadeWithStrategy` — which matters most, because
the strategy is registered under `"api"` for *every* app, so an unusable key let any
request carrying a self-signed bearer token capture strategy resolution even in an app
that only ever configured session auth. `auth.MinJwtSecretLength` is 32 bytes, and a
value that reaches the length with fewer than eight distinct bytes is rejected as
padding. An app that declares no `auth.jwt` section is not made to invent a secret. See
MIGRATION_v2.md §28.

`jwt.Parse` is pinned to HS256 at all three call sites. To be precise about what that
buys: golang-jwt/jwt v5 already refuses `alg: none`, its case variants and cross-family
substitution. What was accepted before is substitution *within* the HMAC family — a
token re-signed as HS384 or HS512 against the same secret verified.

The boot error for an unresolved security-relevant placeholder no longer gives dangerous
advice. It used to end "remove the placeholder so the framework's secure default
applies" for every key in `SecurityRelevantKeys`. True for
`auth.session.cookie.secure`; false for `auth.jwt.secret`, which has no default at all,
so an operator following the framework's own instruction converted a caught boot failure
into a silent authentication bypass. Keys in the new `config.KeysWithoutSecureFallback`
get advice that fits them.

#### Uploads are stored by sniffed content, not by the client's filename

Three behaviours combined into same-origin script execution:

- **The stored extension now comes from the content.** `model.NewMultipartFile` sniffs
  the first 512 bytes with `http.DetectContentType`, looks the media type up in an
  allowlist, and stores the file under the extension that allowlist gives. A type with
  no entry is refused. Previously `filepath.Ext(originalFileName)` was appended verbatim
  while only the base name was sanitised, so a part named `payload.html` was stored as
  `…-payload.html`. `text/html`, `image/svg+xml` and the XML types are deliberately
  absent from the allowlist — they are script hosts, and there is no extension that
  makes them safe to serve back. `application/octet-stream` **is** present, mapped to
  `.bin`, so a binary format Go has no signature for is stored rather than rejected.
- **The allowlist is applied to the sniffed type, on every path.** `FormFile` and
  `GetFiles` checked `fh.Header.Get("Content-Type")` — a value the uploading client
  writes — so declaring `image/png` on a part full of HTML satisfied it. The
  DTO-binding path (`decoder/multipart.DecodeFiles`, a `core.IFile` field on a DTO, the
  documented way to receive an upload) had **no** content check at all.
- **`PublicController` never names a script-capable type.** See the next entry.

New config key `http.upload.allowedTypes`, a map from sniffed media type to stored
extension. Setting it **replaces the built-in table wholesale**, so an app that needs one
extra type has to restate the ones it still wants. See MIGRATION_v2.md §30.

The strongest mitigation is one this change cannot make for you: serve user uploads from
a separate origin.

#### `/public/*` is `nosniff` + `attachment`, and SVG stops rendering

Every `/public/*` response now carries `X-Content-Type-Options: nosniff` and
`Content-Disposition: attachment`, and the `Content-Type` is passed through only for a
render-safe allowlist: `image/*` **except SVG**, `audio/*`, `video/*`, `font/*`,
`text/plain`, `text/css`, `text/csv`, JavaScript, `application/json` and
`application/pdf`. Everything else — `text/html` and `image/svg+xml` included — is
served as `application/octet-stream`.

**The SVG change is the breakage most likely to be noticed.** `Content-Disposition`
does not apply to a subresource load, so stylesheets, scripts, raster images and fonts
served from `/public/*` keep working. The retyping *does* apply to them, and SVG is the
casualty: an SVG answered as `application/octet-stream` under `nosniff` is one the
browser refuses to render, so `<img src="/public/logo.svg">`, an SVG `background-image`
and an SVG `<use>` reference all break. There is no way to keep them that does not also
serve an *uploaded* SVG as `image/svg+xml`, which is a document that runs script on this
origin. SVG icons are a common static asset, so check for them before deploying — serve
them from a route of your own, or from somewhere that is not also the upload root. See
MIGRATION_v2.md §31.

Also fixed here: the containment check compared against the resource root with a bare
string prefix, which a sibling directory named `resources` or `resource-backups` would
have satisfied.

#### Security headers are emitted by default

`middleware.SecurityHeadersMiddleware` is new, and `RouteProvider` registers it as a
`/**` filter immediately after the recovery filter. The framework emitted no security
headers anywhere before.

| Header | Default | Notes |
|---|---|---|
| `X-Content-Type-Options` | `nosniff` | not configurable |
| `X-Frame-Options` | `SAMEORIGIN` | `DENY` is stronger; set it if the app frames none of its own pages |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | |
| `Strict-Transport-Security` | `max-age=31536000`, **TLS responses only** | no `includeSubDomains`, no `preload` |
| `Content-Security-Policy` | **not sent** | see below |

**There is no default CSP, on purpose.** A policy worth having forbids inline script and
inline style, and a server-rendered app built on this framework's view engines routinely
has both — so a default strict enough to be worth the bytes would break working pages on
upgrade, and one loose enough not to (`unsafe-inline`, `unsafe-eval`) buys close to
nothing. Adopt one explicitly, measuring with `ContentSecurityPolicyReportOnly` first;
`middleware.RecommendedContentSecurityPolicy` is a starting point. HSTS is decided from
the request (`r.TLS`, or `X-Forwarded-Proto: https` for a TLS-terminating proxy; set
`TrustForwardedProto: false` for a server facing the internet directly). Any header
other than `nosniff` can be suppressed with `"off"` (`HSTSMaxAge: -1` for HSTS), and the
whole filter with `RouteProvider.DisableSecurityHeadersMiddleware()`.

One consequence of shipping `nosniff` everywhere: `HTTPViewScope.Render` now sets
`Content-Type: text/html; charset=utf-8` when nothing has chosen one. It used to write
the rendered template with no type at all and let net/http's sniffer guess, which
browsers forgave; under `nosniff` they do not, and `http.DetectContentType` recognises
only a fixed list of opening tags, so a fragment beginning `<ul>`, `<span>`, `<section>`,
`<form>` or `<tr>` was answered `text/plain` and shown as source. An app that renders
something that is not HTML — a sitemap, a feed, a plain-text mail body — sets the type
before calling `Render` and that choice still wins.

#### Request bodies are capped before they are read

Nothing capped a request body before. The server was built with `ReadTimeout`,
`WriteTimeout` and `MaxHeaderBytes` and no body limit, `http.MaxBytesReader` appeared
nowhere in the tree, and the multipart parser read the whole form and consulted its size
limits afterwards — the argument to `ParseMultipartForm` is only the *in-memory* budget,
so a single unauthenticated POST could write as many bytes to the OS temp directory as
it cared to send and the 10 MB per-file check ran once they were on disk.

- `app.MaxRequestBodyBytes()` resolves a ceiling; `http.MaxBytesReader` applies it at the
  server boundary in `ServerApp.Run` **and** per request in `Message.Init`, before any
  middleware, handler or parser sees the body. The second is what protects an app that
  mounts the router in a server of its own.
- The ceiling **derives from the upload budget** so the two cannot disagree:
  `max(32 MB, http.upload.maxMultipartSize) + 1 MB` of framing allowance. Override it
  outright with the new `http.security.body.maxRequestBytes` (bytes).
- `ParseMultipartForm` is now called with the body already capped at
  `http.upload.maxMultipartSize` plus the framing allowance, so the total upload budget
  is enforced *while* the parse runs. The in-memory budget is the smaller of
  `http.security.body.maxSizeMB` (default 10 MB) and the total upload budget; `FormFile`
  and `GetFiles` used to pass `http.security.file.maxSizeMB`, default **100 MB**, per
  concurrent request.

**Breaking:** a body larger than the resolved ceiling now fails at the reader. An app
that streams large bodies by hand must raise `http.security.body.maxRequestBytes`. See
MIGRATION_v2.md §29.

#### A malformed multipart body is a 400, not a panic

`GetMultipartFormValues` returns nil when the form cannot be parsed, and
`MultipartParser.Parse` ranged straight over `form.File` on that nil pointer — so any
client could panic any multipart endpoint with a truncated body, unauthenticated, with
no valid input needed. `Parse` now returns `err.InputBodyParseError` (400) and
`validateFormSize` nil-guards.

#### Email header injection via `Subject`, `To`, `Cc` and attachment names

Message headers were assembled with `fmt.Sprintf` and no CRLF filtering, so a CR or LF
in the subject, a recipient, a CC entry, the sender or an attachment file name did not
produce a header containing a newline — it produced *extra headers* and, after a blank
line, an entire replacement body. `smtp.SendMail` validates only the envelope, so the
attacker could not add envelope recipients or speak SMTP, but a subject of
`hi\r\nReply-To: attacker@evil\r\nContent-Type: text/html\r\n\r\n<phishing>` sent a
message they authored in full from the application's authenticated SMTP identity, with
the application's own SPF and DKIM vouching for it. Any app that puts user-supplied text
in a subject — a contact form, a "new message from ⟨name⟩" notification, a password
reset that greets the user by name — was a vector.

`MailService.buildBody` now **rejects** such a value with an error rather than stripping
it, so `Send` fails before the SMTP conversation and the operator sees the probe in the
log instead of a plausible-looking delivered message. The check covers the sender, every
recipient, every CC entry, the subject, every attachment file name and content id, and
(in `Send`) every BCC entry. See MIGRATION_v2.md §32.

#### `AccessCheckerMiddleware` and two dead authorization interfaces are deleted

`middleware.AccessCheckerMiddleware` was an authorization filter that enforced nothing.
The only code that could supply it an access decision was commented out, so its "no
decision available" branch fired on every request: it logged a warning and called the
next handler. **Any route it was mounted on had no authorization applied** — not weak
authorization, none, including for unauthenticated requests. A second fail-open sat
behind it: even with a decision, a denial produced a `403` only when the `namespace`
path parameter was `api`.

`core.HttpAccessCommand` is deleted with it. `core.HttpFilterCommand` — its twin,
`AllowFilterFields(ctx) []string` — is deleted too: it had no implementations and no
callers anywhere, so nothing ever invoked `AllowFilterFields` and an app that
implemented it in the belief filtering was restricted to the fields it named was
filtering on anything a request asked for. Removing it changes no enforcement;
request-derived filters are validated in `model.NewFilter`, and restricting them beyond
"must be a real column" is `model.AccessControl.ValidateFilterAccess`, reached through
`model.NewFilterWithAccess`. See MIGRATION_v2.md §27.

#### `RoleBasedAccessControl` is safe to share across requests

The user/role lookup was memoised in a plain `map[context.Context]*UserContextCache`
field with **no mutex**. Because the key was the per-request `context.Context`, no entry
was ever reused: every request was a miss and therefore a map *write*. An app naturally
shares one access-control object across every request, so two concurrent requests
through any RBAC entry point raced on that map — a DATA RACE under `-race`, and without
it `fatal error: concurrent map writes`, a runtime fatal `RecoveryMiddleware` cannot
contain, taking the process down together with every request in flight. The same map was
an unbounded leak: nothing pruned it on the normal path (`ClearUserCache` had no call
site), so it grew by one entry per request served and held each request's
`context.Context` and the `core.Authenticable` behind it alive forever.

The identity is now resolved once per exported call, threaded through private helpers,
and memoised for the length of one request on the **request's own context** — see
`core.IRequestIdentityMemo` under Added. Authorization decisions are unchanged. No API
signature changed; `ClearUserCache(ctx)` drops the request's memo, and
`ClearAllUserCache()` is a deliberate no-op because there is no longer any state
spanning requests. See MIGRATION_v2.md §33.

#### What these fixes cost, and what is still open

None of this is free, and an app author deciding when to upgrade should have the bill.

- **Database session storage is chattier.** The mediator's cache no longer decides
  whether a session exists, so resolving a session is a `SELECT` on every request rather
  than a map read after the first. Creating one costs `SELECT` (uniqueness check) +
  `SELECT` (does the store already hold it) + `INSERT` + `UPDATE` (the CSRF token,
  written through `SetItem`). That is the price of a logout on one replica taking effect
  on the others, and there is no version of cross-process revocation that reads only
  local memory. **It is not benchmarked.** If your session table is hot, measure before
  you deploy.
- **Every login creates and immediately revokes one extra session** — one extra `INSERT`
  and `DELETE` on database storage — because rotation mints the new identifier through
  the same `NewSessionWithoutUser` path everything else uses.
- **`db/orm/fields.go` still copies an entity through `reflect` under no lock.** Any
  entity shared between goroutines can therefore race inside the ORM, whatever locking
  its own accessors do. The session layer is safe only because
  `DbSessionMediator.persist` hands the ORM a detached `Snapshot()`; anything else in an
  app that persists a shared entity has the same problem and needs the same treatment.
  This is a known open defect, not a closed one.
- **The live e2e suite has not been run against the fixed tree.** The Docker registry was
  unreachable in the audit environment, so `sh e2e/run.sh` could not execute — which is
  also how the harness's own "green means nothing" faults were found by reading rather
  than by running. Everything above is verified by `go build ./...`, `go vet ./...`,
  `go test ./...` and `go test -race ./auth ./event ./http/... ./job ./model
  ./provider`; the live cross-engine exit criterion is **unverified, not passed.**
- **`RB-10` … `RB-15` from the audit are untouched** and remain open follow-ups:
  `RecoveryMiddleware` echoing the panic value in production, `AllowedProtectedFields()`
  collapsing the protected-field boundary, filter-pattern matching normalising
  differently from chi routing, RBAC `DBFilter.Field` taking user-controlled
  substitution into documented raw SQL, `buildSubquerySQL` rendering `ORDER BY` without
  the dialect hardening, and `MemoryRateLimitStore` sweeping at most every ten minutes.
  So is RB-2 (dependency and toolchain floor).

### Breaking

- **`IQueryBuilder.ToSQL()` now returns an error.** This is what allows a dialect
  to refuse a construct its engine cannot express instead of emitting SQL the
  server will reject. Mechanical to adopt.
- **`SQLDialect` reshaped.** All methods return `(string, []any, error)`;
  `FormatGroupBy(*GroupByClause)` replaces `FormatGroupBy([]string)` so ROLLUP,
  CUBE and GROUPING SETS can be rendered per engine; `Name()` and
  `QuoteIdentifier()` are new. Nothing outside the framework could have
  implemented this interface before, because there was no way to inject a dialect.
- **`session.Query()` and `transaction.Query()` return a fresh builder on every
  call.** Previously one builder was memoized per session and handed back
  repeatedly, so a second `Query()` arrived carrying the first query's `WHERE`
  and `ORDER BY`. **Behaviour change, no compiler error.**
- **`json:"-"` is now honoured inside `dto.ReturnObject` bodies**, along with
  `omitempty` and `encoding/json`-style inlining of anonymous embedded structs.
  Response shapes change for any DTO using those. **Behaviour change, no compiler
  error.**
- **A role mismatch in `AuthMiddleware` returns 403, not 401.** **Behaviour
  change, no compiler error.**
- **`OPTIONS` no longer invokes the route handler.** The router registers a `204`
  preflight responder with an `Allow` header instead of the route's own handler,
  and `CSRFMiddleware` answers `OPTIONS` itself. **Behaviour change, no compiler
  error.**
- **Connection-pool limits under `properties` now actually apply.** Viper
  lowercases config keys, so the camelCase lookups
  (`props["maxOpenConnections"]`) never matched and all four settings were
  silently ignored on every version up to v1.5.1. **Behaviour change, no compiler
  error** — and the only one here that can slow a working app rather than break a
  build, if the configured cap is a stale guess. See MIGRATION_v2.md §4a.
- **`v2.NewDataSource` returns `(IDataSource, error)`** rather than panicking on a
  missing or mistyped config key.
- **The duplicate condition family in `db/sql/gorm/postgres/v2` is removed.**
  `SimpleCondition`, `InCondition`, `BetweenCondition`, `RawCondition`,
  `CompositeCondition` and the `Equal` / `NotEqual` / `GreaterThan` / `LessThan` /
  `In` / `Between` / `And` / `Or` / `Raw` constructors were an engine-agnostic copy
  of `db/sql/core` — `?` placeholders, no quoting — left behind when the builder
  moved out of the Postgres package. Use the `dbCore` types directly. They are
  **not** drop-in replacements: field names differ (`BetweenCondition.Start`/`End`
  → `Lower`/`Upper`, `SimpleCondition` → `BinaryCondition{Left, Right}`) and there are
  no constructor helpers. See MIGRATION_v2.md §10.
- **`EventProvider.Boot(core.IContainer)`** no longer returns an error, so
  `*EventProvider` finally satisfies `core.IProvider`.
- **`RecoveryMiddleware` is registered automatically** as the first `/**` filter
  by `RouteProvider`. An app that already installs its own recovery filter should
  call `RouteProvider.DisableRecoveryMiddleware()`.
- **Unnamed transient `dbCore.ISession` / `IQueryExecutor` / `IQueryBuilder`
  bindings resolve against the `default` connection only**, and are not registered
  at all when there is no `default`. Previously they resolved to whichever
  connection registered last, nondeterministically.
- **`db:migrate`, `db:seed` and `db:diff` respect `--datasource`.** A migration
  that declares a target datasource is skipped when a different one is selected.
- **Route-scoped middleware is no longer published into the shared
  `webCtx` middleware list.** It now attaches to its own route only.
- **`core.IJob` reshaped: `Schedule() JobSchedule` and `Run(ctx) error`** replace
  `GetJob()`/`GetInterval()`/`GetUnit()`, and `gocron` is gone from the module
  entirely. Scheduled jobs never ran on any prior version — `JobProvider.Boot`
  called `c.Make(&job.Scheduler{})`, which field-injected a zero value instead of
  resolving the registered one, so the scheduler that was started was always
  empty. Compile break; see MIGRATION_v2.md §13.
- **`err.ValidationError` carries `Rule`, `Param` and `Path`, and `Field`/`Err`
  changed meaning.** `Field` is now the wire name (the `json`/`scheme` tag) rather
  than the Go field name, and `Err` is a readable message rather than
  go-playground's raw `Key: 'Dto.Email' Error:Field validation for 'Email' failed
  on the 'email' tag`. The new keys are `omitempty`, so the JSON shape is additive.
  **Behaviour change, no compiler error** — a client matching on the old field name
  or parsing the old message will notice. See MIGRATION_v2.md §14.
- **`Container.Make` errors when handed a pointer-to-struct whose type has a
  registered binding holding a different instance.** That call silently
  field-injected a zero value where the caller expected the registered singleton,
  which is how the job scheduler came to tick empty. Use `Resolve` instead. See
  MIGRATION_v2.md §15.
- **A malformed request body is `400` with `err.InputBodyParseError`, not a `301`
  redirect.** `err.NewInputBodyParseError` had zero call sites while
  `http/error.go` registered a handler for it, so every parse failure arrived as an
  *empty* `ValidationErrors` and `processValidationErrors` redirected to the
  `Referer`. **Behaviour change, no compiler error.**
- **MySQL `ON CONFLICT … DO UPDATE` is refused by default.** It translated to `ON
  DUPLICATE KEY UPDATE`, silently dropping the conflict-target columns — valid but
  wrong SQL, which is the failure mode the dialect rule exists to prevent. Opt in
  with `databases.<name>.allow_unfaithful_upsert: true`. `DO NOTHING` is unaffected.
  See MIGRATION_v2.md §16.
- **`NewCorsMiddleware` refuses `AllowCredentials` together with a wildcard
  origin.** Browsers reject that pair, so it was a silent failure with no
  diagnostic. Use `NewCorsMiddlewareChecked` for an error instead of a panic. Note
  that an *empty* `AllowedOrigins` with no `AllowOriginFunc` also means "all
  origins". See MIGRATION_v2.md §17.
- **`core.MongoDb` removed.** It was a `DbType` constant with no driver behind it,
  so `driver: mongo` failed at boot while the exported constant advertised support.
- **`X-CSRF-Token` is now set on every session-carrying response**, and
  `GET /csrf` is registered by default. **Behaviour change, no compiler error.**
  Call `RouteProvider.DisableCsrfController()` to opt out. See MIGRATION_v2.md §18.
- **404, 405 and the framework's error handlers are content-negotiated.** An API
  client gets the standard envelope where it previously got an empty body or
  `text/plain`. `405` is answered at all now — chi's bare default was in place.
  **Behaviour change, no compiler error.**
- **A DTO whose `ContentType()` has no body parser now panics at route
  registration** rather than serving 500s. Compile-clean, boot-time break.
- **The module path is `github.com/osbits/gorgany/v2`.** Go requires a `/vN`
  suffix for major version 2 and above, so `require github.com/osbits/gorgany
  v2.0.0` failed with *"version v2.0.0 invalid: should be v0 or v1, not v2"* —
  v2.0.0 could not be required as v2.0.0 at all. `+incompatible` does not apply,
  because the module has a `go.mod`. Every import path gains `/v2`; see
  MIGRATION_v2.md §20.
- **`DbProvider` no longer registers a database driver.** It blank-imported
  `db/sql/driver/builtin`, which registers both engines, so a Postgres-only app
  linked `gorm.io/driver/mysql`, `go-sql-driver/mysql` and
  `filippo.io/edwards25519` with no way to opt out. Add one blank import —
  `_ ".../db/sql/driver/postgres"`, `.../mysql`, or `.../builtin` for both.
  Compile-clean, boot-time break; `driver.New`'s message names the import. See
  MIGRATION_v2.md §21.
- **A DTO validation failure is `422` for an API client and `303` for a browser**,
  not a `301` redirect for everyone. **Behaviour change, no compiler error.** This
  is what makes the reshaped payload above observable; see MIGRATION_v2.md §22.
- **`err.InputBodyParseError.Error()` no longer contains the request body.** The
  body is still on the `Body` field. **Behaviour change**, and a security fix: the
  framework's own handler logs the error, so every malformed body was written
  verbatim to the log at Error level.
- **`omitempty` now uses `encoding/json`'s emptiness rule.** A non-nil empty slice
  or map is omitted where it used to be emitted; a zero `time.Time` or nested
  struct is emitted where it used to be omitted. **Behaviour change, no compiler
  error** — response shapes move in both directions. See MIGRATION_v2.md §23.
- **An embed/outer wire-name collision resolves to the outer field**, regardless
  of declaration order. **Behaviour change, no compiler error.**
- **An unresolved `${VAR}` is blanked rather than left as the literal.** A
  correction to the first version of this fix: an unresolved
  `auth.session.cookie.domain` became `Domain: "${COOKIE_DOMAIN}"`, an invalid
  cookie attribute, so the browser dropped `Set-Cookie` and login failed
  silently. `config.KeepUnresolvedLiterals()` opts out. **Behaviour change, no
  compiler error.**

The security round's breaks, each detailed under **Security** above:

- **`core.SessionCookieName` is deleted** and the session cookie is renamed to
  `__Host-GRG_SESSION_ID`. **This logs every existing session out on upgrade.**
  MIGRATION_v2.md §24.
- **`core.ISessionStorage` reshaped.** `ClearExpiredSessions`, `AddSession`,
  `DeleteSession` and `DeleteSessionById` return `error`; `GetSessionById` returns
  `(ISession, error)`. `core.ISession` and `core.ISimpleStorage` are unchanged.
  MIGRATION_v2.md §26.
- **`core.IAuthStrategy.Logout` returns `error`.** MIGRATION_v2.md §26.
- **`auth.ISessionRepository.DeleteById` returns `(bool, error)`**, and
  `auth.DbSessionMediator.DeleteSession` with it.
- **`StandardAuthStrategy.Login` rotates the session identifier and mints a fresh CSRF
  token**, so a caller must republish with `http.PublishSession`. **Behaviour change
  for the framework's own `LoginController`, compile-clean break for an app's own login
  handler** — it will build and quietly log nobody in. MIGRATION_v2.md §25.
- **`LoginController.Login` no longer short-circuits an authenticated request**, so a
  `POST /login` with valid credentials switches user instead of being ignored.
  **Behaviour change, no compiler error.**
- **`middleware.AccessCheckerMiddleware`, `core.HttpAccessCommand` and
  `core.HttpFilterCommand` are deleted.** MIGRATION_v2.md §27.
- **Boot fails for an absent, empty, placeholder or weak `auth.jwt.secret`** (32-byte
  floor), and the exported `JwtService` methods refuse an unusable key. Compile-clean,
  boot-time break. MIGRATION_v2.md §28.
- **Request bodies are capped by `MaxBytesReader`.** New
  `http.security.body.maxRequestBytes`. **Behaviour change, no compiler error.**
  MIGRATION_v2.md §29.
- **An upload is stored under the extension its *content* sniffs to, and a type outside
  the allowlist is refused.** New `http.upload.allowedTypes` replaces the built-in table
  wholesale. **Behaviour change, no compiler error.** MIGRATION_v2.md §30.
- **`/public/*` sends `nosniff` and `Content-Disposition: attachment`, and retypes
  everything outside a render-safe allowlist to `application/octet-stream` —
  including SVG.** An `<img src="/public/logo.svg">` stops rendering. **Behaviour
  change, no compiler error.** MIGRATION_v2.md §31.
- **`MultipartFile.Close()` no longer deletes a file `Write` has published.** Use
  `Delete()`. It also became idempotent, and now deletes the recorded *temp* path rather
  than resolving through the public one. **Behaviour change, no compiler error.**
- **`MailService.Send` fails for a value it previously accepted**: a CR or LF in the
  sender, subject, a recipient, a CC or BCC entry, or an attachment name or content id.
  The generated message also uses CRLF throughout and RFC 2047-encodes non-ASCII header
  text. **Behaviour change, no compiler error.** MIGRATION_v2.md §32.
- **`mail`'s internal `bodyBuilder.String()` is `Build() ([]byte, error)`**, and
  `boundaryContent.FormatEmail` returns `(*bytes.Buffer, error)`. Unexported; listed
  because a fork or a vendored copy will see it.
- **Security headers are on by default** as a `/**` filter. `X-Frame-Options:
  SAMEORIGIN` is the one that can break a working page (an app framed by a third party).
  `RouteProvider.DisableSecurityHeadersMiddleware()` opts out.
- **`HTTPViewScope.Render` sets `Content-Type: text/html; charset=utf-8`** when nothing
  has chosen one. **Behaviour change, no compiler error.**
- **`CsrfController.Token` no longer writes to session storage.** The
  `SessionStorage` field is still injected and is now unused.

### Added

- **MySQL support** (`db/sql/gorm/mysql/v2`): `MySQLDialect` and a MySQL
  datasource over `gorm.io/driver/mysql`, targeting MySQL 8.0+ with `utf8mb4` /
  `utf8mb4_unicode_ci` and `ONLY_FULL_GROUP_BY`-safe SQL. Every construct MySQL
  cannot express returns an explicit `dbCore.UnsupportedError` — see
  [`docs/DIALECTS.md`](docs/DIALECTS.md) for the full table.
- **An injectable dialect seam.** `builder.New(dialect)`,
  `builder.NewFromConfig(Config)` and `v2.NewBuilderWithDialect(dialect)`. The
  dialect is threaded datasource → session → builder, so `session.Query()` returns
  a builder already speaking the right dialect.
- **`db/sql/builder`**: the engine-agnostic query builder, moved out of
  `db/sql/gorm/postgres/v2`. `v2.Builder` and `v2.Config` are type *aliases*, so
  existing imports and `*v2.Builder` type assertions keep working.
- **`db/sql/driver`**: a driver registry mapping a config driver name to a
  constructor, plus `db/sql/driver/builtin` which registers `postgres_gorm` and
  `mysql_gorm`. An unknown driver name is now a boot error listing the names that
  do exist.
- **`db/sql/config`**: a typed `DataSource` config struct with `Validate()`, and a
  strict `Parse(map[string]any)` that names the offending key and expected type.
- **`dbCore.UnsupportedError`** and `dbCore.IsUnsupported(err)`.
- **`search_path` and arbitrary `options`** in the Postgres DSN, which is what
  makes schema-per-test isolation possible.
- **`RecoveryMiddleware`** (`http/middleware/recovery_middleware.go`). A recovered
  `error` is re-dispatched through the registered error handlers, so a registered
  `JwtAuthError` handler finally fires.
- **`db:migrate down`**, with `--steps=<n>` (default 1).
- **`--datasource=<name>`** on `db:migrate`, `db:seed` and `db:diff`.
- **`db.DatasourceScoped`**: an optional interface a migration or seeder
  implements to declare its target datasource.
- **`DbProvider.AddConnectionE`** for connection constructors that can fail.
- **Config keys**: `auth.session.cookie.secure` (default `true`),
  `http.upload.maxMultipartSize`, `http.upload.maxFiles`,
  `http.upload.maxFileSize`.
- **`provider/provider_assertions.go`**: a compile-time
  `var _ core.IProvider = (*X)(nil)` for every provider the framework ships.
- **`dbCore.SortedKeys`** for deterministic map-driven SQL generation.
- **`i18n.Manager.FallbackTag`** and locale fallback in `GetConfig`.
- **`core.GormMySQL`** (`"mysql_gorm"`) alongside `core.GormPostgreSQL`.
- **`testsupport`**: a database test harness — throwaway-per-run connection,
  migrate once per package, truncate-between-tests or transaction-rollback-per-test,
  Postgres and MySQL, skip-or-fail when no engine is reachable. See
  [`docs/TESTING.md`](docs/TESTING.md).
- **`middleware.RateLimitMiddleware`**: an in-memory token bucket keyed by IP plus
  route, with a `RateLimitStore` seam for a distributed backend. Nothing in the
  framework rate-limited anything before. See
  [`docs/RATE_LIMITING.md`](docs/RATE_LIMITING.md).
- **`controller.SpaController`**: static files with an `index.html` fallback, so
  client-side routing works. `no-store` on the entry document, immutable caching on
  hashed assets, API prefixes excluded from the fallback, and a path-traversal
  guard. See [`docs/SPA.md`](docs/SPA.md).
- **`controller.CsrfController`** at `GET /csrf`, registered by default, backed by
  `CsrfService.GetCSRFToken` — which existed with zero call sites. See
  [`docs/CSRF.md`](docs/CSRF.md).
- **`job.Scheduler`**: the framework's own interval scheduler, replacing `gocron`.
  `Add`, `Start(ctx)`, `Stop`, `Jobs`, `Stats`, with per-job overlap protection and
  panic recovery.
- **A per-rule validation message catalog**, localised through `i18n` under
  `validation.<rule>` with English defaults and a rule-naming catch-all.
  `validator.DefaultMessages()` exposes what an app is overriding. See
  [`docs/VALIDATION.md`](docs/VALIDATION.md).
- **`core.ILocalizedValidator`** (`ValidateStructForLocale`), an optional interface
  the HTTP input resolver uses to render messages in the request's locale.
- **`model.ParseStructTag` / `model.WireFieldName`**: the shared `json`/`scheme`
  tag handling, so the response marshaller and the validator cannot drift.
- **`i18n.Interpolate`** and **`i18n.HasManager`**.
- **`http.WantsJSON`**: the content-negotiation decision, exported so the auth
  middleware, the router's 404/405 and the error handlers cannot answer
  differently for the same request.
- **`auth.RoleFromClaims`** and a `role` claim on generated JWTs — informational
  only; the user-service lookup remains the authority so a role change takes
  effect immediately.
- **`dbCore.LastInsertIDExecutor`** and `dbCore.SupportsReturning`, so `orm.Create`
  reads a generated key back on an engine without `RETURNING`.
- **`config.ResolveEnvPlaceholders`**, and `${VAR}` substitution that distinguishes
  an unset variable from an empty one. An unresolved security-relevant key
  (`auth.jwt.secret`, `auth.session.cookie.secure`) now stops the boot.
- **`core.MethodNotAllowedHttpStatus`**, `core.CSRFSessionKey`,
  `core.DefaultCSRFTokenPath`.
- **`RouteProvider.DisableCsrfController()`**.
- **A build-failing guard test** (`db/sql/builder/no_hardcoded_dialect_test.go`)
  against any new hard-coded-Postgres builder outside the dialect packages.
- **`db/sql/driver/postgres` and `db/sql/driver/mysql`**: single-engine
  registration packages, so an app links only the engine it uses. `driver/builtin`
  still registers both.
- **`dbCore.CompositeCondition`**, moved from the Postgres driver package where it
  was keeping `gorm.io/driver/postgres` on `model`'s dependency path.
- **`model.IsEmptyValue`**: `encoding/json`'s emptiness rule, beside the tag
  parsing that reads `omitempty`.
- **`config.KeepUnresolvedLiterals()`** and `config.ParseWithOptions`.
- **`err.InputBodyParseError.Body`** is documented as deliberately excluded from
  `Error()`, since an error string reaches a log by default.
- Test coverage went from 14 `_test.go` files to 47. Measured with no database
  running: `db/sql/builder` 96.6%, MySQL dialect 95.3%, Postgres dialect 96.6%.
  A `livedb`-tagged suite additionally verifies the Tier-1 fixes against real
  MySQL 8 and Postgres 16.

From the security round:

- **`http.PublishSession(message core.HttpMessage, session core.ISession)`**: installs a
  session as the one the rest of the request sees — the session scope, the message
  context, the identity memo and the `X-CSRF-Token` header, which the open-coded
  `message.Session().(core.IEditableSessionScope).Set(...)` dance did not cover.
- **`core.IRequestIdentityMemo`** (`LoadIdentity`, `StoreIdentity`,
  `InvalidateIdentity`): an optional interface a per-request context may implement so
  the caller's identity is resolved once per request rather than once per question. The
  framework's own message context implements it. An app that supplies its own message
  context can implement it and get the same memoisation; a context that does not — a
  CLI command, a background job, a unit test — resolves every time, as before. The
  memoised value is an `any` because `app/core` sits underneath the package that owns
  the resolved type; a carrier stores it and hands it back, keyed, and never inspects
  it.
- **`core.ISessionRevoker`** (`RevokeSession(id) (bool, error)`), optional and additive.
  Both shipped storages implement it; one that does not gets the previous
  (unconditional) rotation behaviour.
- **`middleware.SecurityHeadersMiddleware`**, `middleware.SecurityHeadersOptions`,
  `middleware.RecommendedContentSecurityPolicy`,
  `middleware.DefaultReferrerPolicy` / `DefaultFrameOptions` / `DefaultHSTSMaxAge`, and
  `RouteProvider.ConfigureSecurityHeaders` / `DisableSecurityHeadersMiddleware`.
- **`core.SessionCookieBaseName`**, `core.HostPrefixedSessionCookieName`,
  `auth.SessionCookieName()`, `auth.SessionCookieDomain()`,
  `auth.ConfigSessionCookieDomain` and `auth.NewSessionCookie`.
- **`auth.ValidateJwtSecret`**, `auth.MinJwtSecretLength`, `provider.ValidateJwtConfig`,
  `config.JwtIsConfigured`, `config.JwtSecretKey` and
  `config.KeysWithoutSecureFallback`.
- **`auth.NewDbSessionStorageWithRepository`**: builds a storage over a repository given
  directly. `NewDbSessionStorage` leaves the mediator to be injected, so nothing outside
  the container could build a working storage — including a test that wants to prove a
  revoked session stops authenticating, or an app whose sessions live in a table its own
  repository owns.
- **`auth.DbSessionEntity.Snapshot` / `AdoptPersistedMeta` / `IsPersisted`**, and
  `auth.SessionTombstoneRetention` (25 h).
- **`orm.UpdateExisting` and `orm.ErrRowGone`.** `Save`, `Create`, `Update` and `Delete`
  are unchanged, and `Update` still does not treat zero matched rows as an error:
  Postgres reports matched rows, but MySQL reports *changed* rows unless the DSN carries
  `clientFoundRows`, so a no-op update of a live row legitimately reports zero there.
  `UpdateExisting` resolves the ambiguity by checking for the row only when the statement
  matched none. `updateEntity` now records the statement result on
  `EntityMeta.QueryResult` unconditionally.
- **`model.MultipartFile.MediaType()`**, `model.UploadTypePolicy`,
  `model.ResolveUploadTypePolicy`, `model.DetectUploadMediaType`,
  `model.UploadTypeError` and `model.ConfigAllowedUploadTypes`.
- **`Message.RegisterCloser(io.Closer)`** and `HTTPRequestScope.CapBody(int64)`.
- **`app.MaxRequestBodyBytes()`**, `app.ConfigMaxRequestBytes`,
  `app.DefaultMaxRequestBytes`.
- **Config keys**: `http.upload.allowedTypes` and
  `http.security.body.maxRequestBytes` are new.
  `auth.session.cookie.domain` is not new but now has a named constant, a resolver and a
  documented consequence — setting it opts the app out of the `__Host-` cookie name.
- Another 29 test files, all of them regression tests for the audit findings; they are
  named per finding in `SECURITY_RELEASE_BLOCKERS.md`.

### Fixed

#### Datasource and DB core

- **Only one datasource could be configured, and which one was random**
  (`provider/db_provider.go`). The constructor returned from inside its loop over
  the `databases` map, so two configured databases registered exactly one — and
  Go randomises map iteration order, so which one changed on every boot. Every
  configured datasource is now registered, in sorted-name order.
- **The transient session binding was last-writer-wins.** With no `databases` key
  at all, the constructor returned `("", nil)` and the three transient closures
  were registered anyway over a nil connection, panicking if ever resolved.
- **`NewDataSource` panicked on a missing or mistyped config key** — unchecked
  type assertions on `prefer_simple_protocol`, `maxOpenConnections`, `log` and
  others.
- **The DSN was built by raw string interpolation**, so a password containing a
  space silently truncated it and one containing a quote corrupted it. Values are
  now escaped per libpq rules.
- **Config keys are matched case-insensitively.** Viper lowercases every key it
  reads, so camelCase lookups such as `props["maxOpenConnections"]` never matched
  a config-file value. Two consequences, both fixed: the pool settings were
  silently ignored (see Breaking), and MySQL DSN options written in camelCase —
  `readTimeout`, `parseTime`, `multiStatements` — arrived lowercased at a driver
  whose parameter names are case-sensitive, which would have made them unusable
  from YAML. The MySQL DSN builder restores the canonical spelling.
- **The `sessions` migration could not run on MySQL.**
  `CREATE INDEX IF NOT EXISTS` has no MySQL equivalent, and `Up()` passed three
  `;`-separated statements to one `db.Exec`, which `go-sql-driver/mysql` rejects
  unless `multiStatements=true`. `DbProvider.Boot` adds this migration
  unconditionally, so `db:migrate up` failed before an app's own migrations ran.
  It now goes through GORM's `Migrator`.
- **`db:migrate`, `db:seed`, `db:diff` could only touch `default`**, so a
  migration written for a second database executed against the first.
- **`db:migrate down` was an empty stub** that reported success and did nothing.
- **The ORM ignored the session's dialect entirely.** Thirteen sites called
  `v2.NewBuilder()`, which hard-codes Postgres, so every ORM query against a MySQL
  datasource emitted Postgres SQL — double-quoted identifiers, `$1` placeholders, a
  `RETURNING` clause. The MySQL driver shipped in v2 with a green test suite while
  being unable to insert a row, because every dialect test asserts strings and no
  test drove the ORM against a real engine. All thirteen now route through
  `o.db.Query()`, and a build-failing guard test rejects any new one.
- **`orm.Create` required `RETURNING`.** On an engine without it, the generated key
  was never read back, so a created entity came away with a zero id. It now uses
  `sql.Result.LastInsertId()` through GORM's `ConnPool` — which avoids the
  connection-affinity race a separate `LAST_INSERT_ID()` query would have — and
  refuses, rather than guessing, on a table with more than one auto-increment key.
- **`${VAR}` substitution wiped its siblings.** Writing each resolved key with
  `viper.Set` puts it in the *override* layer, and a map fetch resolves against the
  highest layer holding the key without deep-merging the ones below — so after
  substituting `databases.default.host`, `GetStringMap("databases")` returned only
  that key and `driver`, `log` and `properties` were gone. The app died at boot with
  "datasource config: 'driver' is required". Substitutions now go through
  `MergeConfigMap`, which deep-merges into the config layer.

#### Query builder and dialect

- **`Builder.Insert` mutated the receiver** and returned it, the single hole in
  the builder's copy-on-write contract: an `INSERT` on a shared builder
  contaminated every query built from it afterwards.
- **`Rollup()`, `Cube()` and `GroupingSets()` were silently dropped.** The dialect
  only ever read `GroupByClause.Fields`, so with no plain `GroupBy()` fields it
  emitted a bare `GROUP BY ` — a syntax error.
- **`Builder.Subquery()` in the `FROM` position emitted `FROM  AS alias`.**
  `formatSelect` passed only `From.Table` and `From.Alias` to `FormatFrom` and
  never looked at `From.IsSubquery`, so the subquery was dropped.
- **`ORM[T].Count()` emitted `SELECT COUNT(*)` with no `FROM` clause**, because it
  applied its `FROM` with the result discarded.
- **`UPDATE ... SET` and `ON CONFLICT DO UPDATE SET` column order was
  nondeterministic**, being generated by ranging a Go map. Results were never
  wrong, but the SQL was untestable and no statement cache keyed on query text
  could hit.

#### Query builder and dialect (continued)

- **`dbCore.BetweenCondition` interpolated a string bound into the SQL text** instead
  of binding it, which made it the only member of the condition family to read a
  string in a *value* position as SQL. `Builder.Between` passes its arguments straight
  through, so an app filtering a date range from the query string produced
  `created_at BETWEEN 1 OR 1=1 -- AND 2` — SQL injection through the framework's own
  builder. Every sibling already bound: `BinaryCondition.Right`, `InCondition.Values`
  and `LikeCondition.Pattern` all parameterise a string. A `*Query` bound still renders
  as a subquery; use a `RawCondition` for an identifier in a bound.

#### HTTP and security

- **Nothing in the HTTP pipeline recovered from a panic.** A panic dropped the
  connection, and a registered error handler could never fire for a middleware
  that reports failure by panicking — which `JwtMiddleware` does, by design.
- **CSRF was bypassable on every mutating endpoint, two independent ways.**
  `OPTIONS` was exempt while the router registered every route under `OPTIONS`
  with its own handler, so `OPTIONS /widgets/1` ran the `DELETE` handler; and the
  check was skipped entirely when no session cookie was present, which is exactly
  the shape a cross-site forgery has.
- **CSRF rejections emitted a bare `{"error": "..."}`** instead of the standard
  envelope, and compared tokens with `!=` rather than `crypto/subtle`.
- **`JwtMiddleware` panicked whenever `Roles` was set**, because it constructed
  its `JwtService` outside the container and the service's own `userService` field
  was never filled. The documented way to use the middleware was the way that
  crashed.
- **`AuthMiddleware` dereferenced a nil user.** `CurrentUser` can return
  `(nil, nil)` and only `err` was checked.
- **`AuthMiddleware`'s JSON-vs-HTML decision keyed only on `Content-Type` or an
  `api` namespace path param.** A GET carries no `Content-Type`, so apps were
  pushed into an `api` namespace purely to get a JSON 401. `Accept` and an
  `/api/` path prefix are now honoured.
- **`json:"-"` leaked through the API envelope** — see Breaking.
- **The session cookie hard-coded `Secure: true`**, so plain-HTTP local
  development silently failed to authenticate.
- **Upload limits were compile-time constants**, and the total-form-size
  accumulator summed `int(file.Size)` in an `int`, which on a 32-bit build could
  wrap a large upload to a small positive total and pass the check.
- **`ChiRouterAdapter.Init` built the `ResponseWriterWrapper` with four unchecked
  type assertions** (`http.Flusher`, `http.Hijacker`, `io.ReaderFrom`,
  `io.StringWriter`). Any `ResponseWriter` not implementing all four panicked —
  including `httptest.ResponseRecorder` and any writer wrapped by an upstream
  middleware, so a compression or metrics middleware in front of the router took
  every request down.
- **There was no way for a client to obtain a CSRF token.** `X-CSRF-Token` was set
  on exactly one response per session — the one that created it — so a reload, a
  second tab, or a pre-existing session left a client permanently unable to make a
  mutating request. Closing the two bypasses above made that reliably fatal.
- **`CsrfService.ValidateCSRFToken` used `strings.Compare`** under a comment
  claiming constant-time comparison. It short-circuits on the first differing byte,
  so the timing leaked the length of the matching prefix.
- **`csrfTokenKey` was declared twice under the same literal**, once in `auth` and
  once in `http/middleware`. Renaming either would have left the middleware
  comparing against a key nothing wrote.
- **Eight unchecked type assertions on request paths.** Two in `auth/jwt_service.go`
  — anything able to produce a valid signature chooses the claim set, so a token
  with `username` absent or of the wrong JSON type panicked inside `GetUser` on
  every role-guarded route. Three in `decoder/query.go`, reachable straight from the
  query string: `?items[0][name]=a&items[0][name]=b` panicked the handler, and
  `?items=x&items[0][name]=y` panicked depending on which key Go's randomised map
  iteration yielded first. One of them had carried a `// todo: Test it` since it was
  written.
- **A DTO embedding two self-marshalling types panicked in the response
  marshaller**, because `buildBodyElement` returns a `json.RawMessage` where a map
  was asserted.
- **The JSON parser's error classification was entirely dead code.**
  `errors.Is(err, &json.SyntaxError{})` compares with `==` for a type implementing
  no `Is` method, and both operands were freshly allocated pointers, so no case
  could ever match. Every malformed body fell to the default branch and produced an
  empty `ValidationErrors`.
- **Two guaranteed panics in the input resolver**: an unresolvable body parser was
  warned about and then dereferenced on the next line, and a non-primitive
  non-`HttpCommand` handler parameter reached `reflect.Call` with too few arguments.
  Both are now boot-time errors at route registration.
- **`getOverriddenFields` had five silent faults**, four of them verified by running
  the old code: an accumulating namespace made the exclusion nondeterministic across
  embedded structs; embedded pointers were keyed by `reflect.Type.Name()`, which is
  `""` for a pointer; `field.Addr()` panicked for a struct passed by value, so
  `ValidateStruct(SomeDto{})` went down outright; and a nil embedded pointer
  panicked on `reflect.Value.Type`. The exclusions also never worked at all — the
  namespaces were built from wire names while `StructExcept` matches Go names.
- **`ValidateStruct(nil)` panicked** inside `util.IndirectType`.
- **Two fields of one struct sharing a wire name is now an error.** The body parser
  can bind only one of them, so the other silently stayed zero and validation
  reported a name matching neither.
- **A malformed request body was written verbatim to the log.**
  `InputBodyParseError.Error()` included it and `processBodyParsingError` logs the
  error, so a truncated `POST /auth/login` put a cleartext password in `docker logs`
  and any aggregator. New exposure from the same release that introduced the error
  type. The log now carries the request line instead — `URL.Path`, not
  `RequestURI`, because a query string routinely carries a token.
- **Validation errors never reached an API client.** `processValidationErrors` was
  the one default handler the negotiation work missed, and it answered every caller
  with a `301` to the `Referer`. Two further defects in the same four lines: a `301`
  is permanently cacheable and browsers rewrite it to a `GET`, and an empty
  `Referer` produced `Location: ""`.
- **Two more unchecked type assertions**, in `processValidationErrors` and
  `processValidationError`. `Catch` dispatches on the error's *bare type name*, so a
  type called `ValidationErrors` from any package reached them and panicked.
- **Query-string and multipart parse errors lost the field name.**
  `checkAndAddIfValidationError` guarded on `errors.Is(err, &err.ValidationError{})`,
  which is always false — no `Is` method, freshly allocated target — and tested the
  singular type where the parsers produce the plural one; the assertion behind it
  would have panicked had the branch been reachable. Both parsers also wrapped with
  `fmt.Errorf("failed to process field %s: %w", …)`, putting the name in prose at the
  one place it was known. So every such failure came back as `field: "GeneralError"`,
  and the reshaped payload above did not reach two of the three input paths.
- **The framework's own JWT login endpoint crashed on bad input.** `panic(err)` on a
  malformed body (a 500 where every other body path is a 400), a discarded body-read
  error, an unread error from `Login` followed by a nil dereference, and a nil
  dereference when no `jwt` strategy is registered. It also served a Forbidden-coded
  envelope under HTTP 200, and put its error message in the envelope's `body` rather
  than `errors` — **response shape change** for anyone using it.

#### Jobs

- **Scheduled jobs now run.** `JobProvider.Boot` called `c.Make(&job.Scheduler{})`,
  which field-injected a zero value rather than resolving the registered scheduler,
  so every job was registered against one object and a different, empty one was
  started. Nothing in the repo noticed, on any version.
- The scheduler dispatches each tick on its own goroutine. A blocking job used to
  stop the ticker being read, and `time.Ticker` buffers exactly one tick — so
  `AllowOverlap` could never take effect and a skipped run was never recorded.
- A job that panics no longer takes the scheduler down with it.
- Job dependencies are injected: a pointer job goes through `Make`, and a *value*
  job carrying `container:"inject"` tags is a loud error rather than a silently
  unfilled struct.

#### The event bus

- **`Publish` read the subscriber map with no lock held**, while every write took one.
  The race detector reports it. On a Go map that can escalate to `fatal error:
  concurrent map read and map write` — a runtime fatal, so `RecoveryMiddleware` cannot
  catch it and it takes the process down rather than the request. The lock is now an
  RWMutex and is released before the subscriber runs, so a slow handler cannot
  serialise other publishes and a handler may subscribe from inside `Handle`.
- **`Subscribe` and `SubscribeAsync` returned while holding the mutex** on the
  non-pointer path, so one bad subscriber wedged every later `Subscribe`,
  `SubscribeAsync` and `Unsubscribe` permanently. Validation now happens before the
  lock is taken.
- **`Subscribe(event, nil)` panicked**: `reflect.TypeOf(nil)` is nil and `Kind()` was
  called on it.
- `doPublishAsync` called `waitGroup.Done()` before recovering, so `WaitAsync` could
  return while a panicking handler was still unwinding.

  Note the contract, since "bus" invites the opposite assumption: there is **one
  subscriber per event name** and subscribing twice replaces the first. Documented and
  pinned by a test rather than changed.

#### The IoC container

- **Rebinding a core interface deadlocked the process.** `bind` took the write lock
  with a deferred unlock and then logged the rebind warning while still holding it;
  `log.Log()` goes through the factory `LoggerProvider` installs, which resolves
  `core.Logger` back out of the same container, and `sync.RWMutex` is not reentrant.
  Unconditional, and triggered by the ordering the warning itself recommends. A real
  app's boot printed four warnings and then hung forever.
- The container's own diagnostics can no longer re-enter it. Releasing the lock
  stops the deadlock but not the recursion: the logger factory's fallback branch
  *binds* a logger when resolution fails, so a warning from `bind` could reach `bind`
  again.

#### Providers, routing, ergonomics

- **`EventProvider` could not be registered at all**, so the whole events
  subsystem was unreachable — its `Boot` signature did not satisfy
  `core.IProvider`.
- **`I18nProvider` panicked on a missing locale file**, taking down boot over one
  absent translation.
- **`i18n.Manager.GetConfig` returned nil for an unconfigured locale**, and
  `Translation` dereferenced it immediately.
- **Route middleware was attached more than once.** Route-scoped configs were
  published into the shared list keyed by pattern, so registering `GET /x` then
  `PUT /x` fired a side-effecting middleware twice on one request — and leaked
  GET's middleware onto PUT.
- **`Container.bind` overwrote silently.** Rebinding still works, but replacing a
  core interface now warns.

#### Sessions and uploads (from the security round)

Bugs found alongside the security work, none of them exploitable on their own:

- **A request that rotated its session was anonymous.** `CurrentSession` rotates once a
  session is idle past the activity timeout or older than the rotation interval, and the
  rotation deletes the identifier the request resolved on — but `SessionMiddleware` never
  told the request. Both of the request's caches named the deleted identifier, so
  `IsLoggedIn` and `CurrentUser` found nothing: a returning visitor was bounced through
  the login page once per idle period, on a request carrying a perfectly good cookie. It
  also orphaned a row — a login arriving past the activity timeout took `Login`'s "no
  existing session" branch and minted a third session while the live one was never
  revoked, leaving three `Set-Cookie` headers, two rows, and an `X-CSRF-Token` bound to
  neither. `SessionMiddleware` now publishes the session it resolved; when nothing
  rotated it is a no-op.
- **A CSRF token now survives an idle or age rotation** and is deliberately *replaced* by
  a login. Rotation used to mint a fresh token and leave the client holding one the next
  request rejects — a spurious 403 at the activity threshold and the rotation interval,
  on a request the client did not ask to rotate anything on, which it has no way to
  learn about. `docs/CSRF.md` is corrected: a session keeps one token for as long as it
  is the same session **and the same principal**, and re-reading `X-CSRF-Token` from
  every response is required rather than merely tidy.
- **`Request().Body()`'s "body too large" error reported the wrong limit** —
  `maxFileBytes`, a much larger number than the `maxBodyBytes` actually applied, so the
  message told an operator the body was under the limit it had just been rejected for.
- **Temp copies of uploads were never removed.** The cleanup sat commented out behind a
  `// todo: need to fix the closing (removing) of temp files`, so every upload received
  through a DTO stayed in `resource/temp` for good. The todo was warranted:
  `MultipartFile.Close` resolved the file to delete through the *public* path as soon as
  `Write` had published the upload, so a request-scoped cleanup would have deleted the
  stored file — and it closed the handle before asking for the path, so the temp copy
  was in fact never removed either. Whoever wrote the cleanup had to choose between
  leaking every upload and destroying every upload. `Close` now deletes the recorded temp
  path only and is idempotent; `Message.RegisterCloser` releases the copies when the
  request ends.
- **`Message.Close` deleted no spilled multipart parts.** It looped over the parts
  opening each one and closing the *new* handle, which removes nothing, so every part the
  parser spilled past its in-memory budget stayed in the OS temp directory for the life
  of the process. It calls `request.MultipartForm.RemoveAll()` now.
- **`decoder/multipart.DecodeFiles` discarded the error from `NewMultipartFile`** and
  bound the nil result onto the DTO anyway, producing a non-nil `core.IFile` holding a
  nil pointer, so the handler's first call on it panicked somewhere unrelated to the
  upload.
- **`MultipartFile.Write(path, nil)` on a released file dereferenced a nil reader**
  inside `io.Copy` instead of reporting that the upload was gone.
- **An upload with a very long filename was refused** with "file name too long" from
  `os.Create` — an ordinary browser upload from someone with a verbose filename, not an
  attack. The base name is now bounded, and one that sanitises down to nothing is stored
  as `upload<ext>` rather than with an empty name component.
- **`DbSessionRepository.Save` called an update against a row that was gone a success.**
  An `UPDATE` keyed on a primary key that no longer exists matches nothing and succeeds,
  so a session whose row had been deleted was written "successfully" and every caller
  above believed the state was persisted. It goes through `orm.UpdateExisting` now.
- **Six dropped errors on `DbSessionEntityWithMediator`'s setters.** Each mutates the
  entity and writes it back, and each called `UpdateSession` as a bare statement, so a
  session whose store was unreachable behaved exactly like one that had been saved.
- **`session:gc` and `ClearExpiredSessionsJob` reported success for a sweep that
  failed.** The storage swallowed the error; both callers now report it, and the command
  prints "expired sessions were NOT cleared" rather than "cleared".
- **A mail with neither a body nor an attachment panicked** on a nil MIME boundary. It
  now produces a valid headers-only message.
- **A `.svg` served from `/public/*` was `image/svg+xml`** and a `.html` was
  `text/html; charset=utf-8`, both from the application's own origin. See Security.

#### The e2e harness reported success for runs that executed nothing

Three independent faults, all of which made a green harness meaningless:

- **`e2e/run.sh` exited 0 no matter what failed.** Its `EXIT` trap ends in `|| true` —
  it has to, since tearing down a stack that never came up is not an error — and on any
  shell that predates POSIX settling on `$?` being preserved across a trap, the script's
  status becomes the trap's. That was observed, not feared: a base image would not pull,
  no test executed, and the script reported success. `cleanup` now reads `$?` on its
  first line and `exit`s with it on its last, dumps `ps -a` and the container logs before
  `down` deletes them, and the `up` steps use `--wait` so a service that starts and
  immediately dies is caught rather than walked past.
- **Every case in the live suite skipped itself when its dependency was unreachable**,
  and `go test` reports a run of nothing but skips as `ok` with exit 0 — so twelve skips
  read exactly like twelve passes to anything downstream of the exit code. Skipping is
  the right default for a developer running `go test ./...`; it is the wrong default for
  the harness. `E2E_REQUIRE_LIVE=1`, set by the compose file, turns every gate fatal, and
  a `TestMain` fails a run that executed **zero** live cases at all — which is what
  catches a `-run` pattern that matched nothing or a build tag that left the file out of
  the binary.
- **MySQL was never started, and could not have been reached if it had been.** The
  harness brought up only `postgres` and ran `go test` without the `livedb` tag, so the
  whole of the MySQL coverage was compiled out; and the live suite hardcoded
  `127.0.0.1:3307`, which from inside the runner container is the runner itself. The
  compose file now starts `postgres-live` and `mysql-live` alongside the fixture's own
  database, the runner depends on all of them being healthy, the test command carries
  `-tags=livedb`, and `E2E_PG_HOST` / `E2E_PG_PORT` / `E2E_MYSQL_HOST` /
  `E2E_MYSQL_PORT` redirect the suite at the compose network. The cross-engine case
  refuses to fall back to a second Postgres database under `E2E_REQUIRE_LIVE`.
- `e2e/fixture-app/.env` carried `JWT_SECRET=fixture-secret`, 14 bytes, which the new
  validation rejects — so the fixture app panicked at boot and took the whole suite with
  it. It is a 42-byte value now. Worth naming because it is exactly the upgrade failure a
  real app will hit.

### What a real migration found

A separate round of work (`FINDINGS_v2_FROM_FLOW8.md`) came from migrating a real
application — ~150 controllers, Postgres-only, SPA frontend — to `2.0.0-edge`. Every
one of its eleven findings held up on inspection, and all of them survived the
framework's own green suites: `go test ./...`, `go test -tags=livedb ./...` and
`sh e2e/run.sh`.

That is the part worth keeping. The gaps were where the tests structurally could not
reach:

- `service/container_warning_test.go` exercises the exact line that deadlocked and
  passes, because its logger factory returns a logger directly rather than resolving
  through the container. One line's difference from the real factory.
- `http/error_negotiation_test.go` covered four of the five default error handlers,
  and the one it omitted was the broken one — not a coincidence, since it covered
  the four the negotiation work had changed.
- `e2e/fixture-app` overrode all five handlers, so the e2e harness could never reach
  a default. That override is now removed.

Also documented rather than changed:

- The `OPTIONS` preflight responder is registered without the route middleware
  chain, which is what makes it side-effect-free — but it also means route-scoped
  auth and audit middleware no longer apply, so a session-less `OPTIONS` on a
  protected route returns `204` with an `Allow` header naming the methods. It has to
  stay that way: browsers send preflight uncredentialed, so applying auth would
  break CORS entirely.
- `GET /csrf` is registered at the root with no middleware, so an app whose gates
  are scoped to `/api/**` does not apply them to it. Correct by design — a client
  needs a token before it can authenticate. Being outside those patterns also puts it
  outside the *session* middleware, which is why it now starts a session itself; see
  the section below.

### Features that were shipped unusable

A review of the migration plan found five cases where a v2 feature was documented, tested
and reachable by nobody — each one a default that could not work, an opt-in with no route
to it, or a silent skip with no diagnostic. They are grouped because they share a shape:
the tests asserted the behaviour the code had, so being green proved nothing about being
usable.

- **`GET /csrf` answered `403` forever.** No session on the request meant "the CSRF
  endpoint must be covered by the session middleware" — but the framework registers it
  at the root with no middleware, and an app's session middleware is scoped to the
  namespace it protects, so the default registration could not satisfy its own
  precondition. The first call any client makes carries no session, which is exactly
  the call the endpoint exists to answer. It now starts one itself, via the same
  `NewSessionWithoutUser` call `SessionMiddleware` makes, `Set-Cookie` included, and
  persists the token through `ISessionStorage` (`SetItem` alone does not survive the
  response on a DB-backed store). A bearer-token request gets `400` naming the reason
  instead of a `500`. `DisableCsrfController()` plus a hand-registered copy is no longer
  the only way to get a token.
- **A mounted SPA shadowed the negotiated `404`.** `SpaController` registers a `/*`
  catch-all, and chi matches a catch-all in preference to falling through to `NotFound`,
  so mounting the SPA replaced the router's negotiated `404` for every GET the app had no
  route for: `GET /api/v1/widgetz` with `Accept: application/json` returned **`200` and an
  HTML document**, while the same path under DELETE still returned the `405` envelope.
  All of `SpaController`'s refusals now go through the same negotiated writer the router
  uses (`http.WriteNegotiatedError`, moved out of `http/router` for the fourth caller), so
  an app's `404` no longer depends on whether a SPA is mounted.
- **The MySQL upsert opt-in could not be taken.** `MySQLDialect.AllowUnfaithfulUpsert`
  was documented in four places and settable from none of them by an app using the ORM:
  `Dialect()` returned a hard-coded `&MySQLDialect{}`, and `session.Query()` and
  `Transaction()` build every builder from it, so the only route was constructing a
  builder by hand with `NewBuilderWithDialect` and bypassing the ORM. The refusal message
  named a field the caller could not reach. New config key
  **`databases.<name>.allow_unfaithful_upsert`**, threaded through to the dialect; the
  message now names it. MySQL-only, ignored by Postgres, which expresses the construct
  exactly.
- **Nothing swept the `sessions` table.** `ClearExpiredSessionsJob`'s own doc comment said
  it was "registered by the standard setup for apps using `auth.session.storage:
  database`", and no such registration existed anywhere in the framework — while
  `DbProvider` adds the sessions migration unconditionally. Every database-backed app got
  the table and no sweep, and the symptom (a table that only grows) is indistinguishable
  from a sweep that runs and finds nothing. A2 had fixed the *other* half, the scheduler
  that could not have ticked it. `JobProvider.Boot` now adds the job for `database`
  storage, with `DisableSessionGc()` to opt out; an app that already added the job by hand
  keeps its own registration rather than failing to boot on the duplicate. Plus a sixth
  built-in command, **`session:gc`**, for a web tier that does not run the scheduler or for
  wall-clock scheduling that interval-only `core.JobSchedule` cannot express.

  Scheduling the sweep exposed three defects in the code it newly reaches, all fixed here:

  - `MemorySession.ClearExpiredSessions` ranged over the session map with **no lock
    held**, taking the lock only around each individual delete, while every other method
    on the type locks correctly. A concurrent map iteration and write is a runtime *fatal*
    error — `RecoveryMiddleware` cannot catch it, so it takes the process down rather than
    the request. Same failure mode as the event bus race.
  - `Session.expiry` and `DbSessionEntity.Expiry` were written unguarded by `SetExpiry`,
    which `SessionMiddleware` calls on **every request**, and read unguarded by the
    sweep's `IsExpired`. A `time.Time` is three words, so a torn read could expire a live
    session or keep a dead one. `DbSessionMediator` caches one entity pointer per session
    and hands it to every concurrent request for that session.
  - `DbSessionStorage.ClearExpiredSessions` discarded its error with `_ = err`, alone in a
    file where every other method reports through `HandleError`. A sweep failing every
    time looked exactly like one that worked.
  - `DbSessionRepository.DeleteExpired` was one unbatched
    `DELETE FROM sessions WHERE expiry < NOW()`. On an app that had been leaking for months
    the first sweep would take a long lock on the whole backlog, emit a WAL burst
    proportional to it, and leave bloat needing `VACUUM` — so the fix for the leak would
    have hit hardest exactly the apps that had leaked most. It now deletes in batches of
    `auth.SessionSweepBatchSize` (1000), each committing on its own, capped per sweep so it
    cannot run forever if rows arrive as fast as they go. `DELETE ... LIMIT` is MySQL-only
    and Postgres has no equivalent, so the statement wraps its subquery in a derived table —
    which is also what MySQL needs to avoid error 1093 on its own DELETE target. Verified
    against live Postgres 16 and MySQL 8.4.
- **Memory session storage never reclaimed anything.** `SessionMiddleware` creates a session
  for every non-OPTIONS request that arrives without one, so on a public app the store grows
  per crawler hit, scanner probe and health check. Those clients never come back, so the
  read-through eviction in `SessionMiddleware` cannot reach their sessions — and the scheduled
  sweep above was registered for `database` storage only, on the reasoning that memory sessions
  are collected when the process exits. That is not a bound for a server that runs for weeks,
  and it left `MemorySession.ClearExpiredSessions` with no caller at all: the same defect one
  entry up, on the **default** backend, since `AppProvider` treats anything that is not
  `database` as memory. `MemorySession` now evicts expired entries inside `AddSession` — the
  only method that grows the map — at most once per `auth.MemorySweepInterval`. Deliberately
  not by registering the job for memory storage: that would make an in-process bound depend on
  an app wiring `JobProvider`, and an app that does not would still leak. Note what remains
  inherent: a memory store holds every session created within one lifetime, so a long
  `auth.session.lifeTime` plus public session creation is a large heap by construction, and
  `database` storage is the answer to that rather than a shorter sweep.
- **A validator that silently ignored your `validation.*` translations.** `validator.message`
  skips the i18n lookup when no manager is installed, so every message comes back as the
  framework's English. The skip is deliberate — a CLI app validates its command DTOs without
  booting i18n, and `GetManager()` panics when none is installed, so a bad flag would become
  a crash — but nothing distinguished it from the case that looks identical and is a bug: a
  server app that ships the keys and never registers `I18nProvider`. Its catalog has no
  visible effect and there is nothing to grep for. Now warned, once per process (a validation
  failure is request-driven, so a line per rejected field would be a floodable log), naming
  the keys and the provider. Gated on `i18n` being present in the config, so an app that is
  not using the feature is not told about it.

### Corrections to the briefs

Six claims across `IMPROVEMENT_v2.md`, `IMPROVEMENT_v2.1.md` and this work did not
survive verification:

1. **`DROP TABLE ... CASCADE` is not invalid MySQL.** MySQL 8 documents
   `RESTRICT` and `CASCADE` on `DROP TABLE` as accepted no-ops "to make porting
   easier", so `sessions_migration.go`'s `Down()` already worked. The fatal
   construct was `CREATE INDEX IF NOT EXISTS` alone — plus the multi-statement
   `Exec` the brief did not mention.
2. **Ground rule 5 was stale.** The working tree was clean at `HEAD`; the edits to
   `README.md`, `http/multipart_parser.go`, `http/query_parser.go` and their tests
   had already landed in `f3557d0`, so there was nothing to preserve or confirm.
3. **A5's prescribed fix does not work as stated.** "If the variable is absent,
   leave the key alone so defaults and `IsSet` behave" cannot work: a key written
   in `config.yaml` lives in viper's *config* layer, which outranks `SetDefault`.
   `IsSet` stays true and `GetString` returns the literal `${VAR}` no matter what
   the parser does — verified with a probe, not assumed. Leaving it there would
   have left the cookie guard failing open, so the actual safety net is the
   hardened `SessionCookieSecure()`, and an unresolved security-relevant key stops
   the boot outright.
4. **B1's count of 42 is wrong.** The brief's own grep yields 11 at that HEAD, of
   which 3 are comments v2 wrote describing the code it had replaced — leaving 8
   real sites, exactly the set the brief's own table lists. The table was right and
   the total was not. The 42 corresponds to a broader all-type-assertions pattern
   (46 at that HEAD, 39 after).
5. **A2's step 3 was not deferred.** `gocron` was *removed* rather than swapped,
   so there is no third-party scheduler to replace. Cron expressions are
   deliberately not supported: they would need a parser dependency, and shipping a
   non-functional `Cron` field would repeat exactly the `core.MongoDb` problem the
   same brief asked to fix.
6. **A5's fix was wrong in its remedy as well as its reasoning.** The v2.1 round
   already recorded that "leave the key alone so its default applies" cannot work.
   What it did not follow through on is that leaving the literal in place is
   *actively worse* than blanking for an optional key, because a literal `${VAR}` is
   a value no consumer accepts. Corrected in this round; see the Breaking entry.

Four more from the security round, against `SECURITY_RELEASE_BLOCKERS.md` rev 2 and
against the fix work's own first attempts:

7. **RB-5's scope was one interface too small.** It called for deleting
   `core.HttpAccessCommand` and left `core.HttpFilterCommand` alone. The twin has the
   same defect for the same reason — no implementations, no callers, and a name that
   reads as a control — so it is deleted too. `core.IQueryBuilder` is genuinely
   unaffected.
8. **RB-4's API break did not have to reach `core.ISession`.** Giving the setters errors
   would break every request scope, view scope and test double downstream for a signal
   almost no caller can act on. They stay void; the failure surfaces at the next
   operation that *can* report one — the storage call, or `Login`/`Logout` — and
   `StandardAuthStrategy.Login` now persists through the storage after setting the user
   id, which is both a reportable step and positive confirmation the write landed.
9. **Carrying the CSRF token across a rotation was right, and then wrong.** The first
   version of the RB-3 fix carried the token onto every new identifier, including the
   one a login mints. That is a complete CSRF bypass for an app that opted out of the
   `__Host-` name: a sibling host plants a session, reads its token from `/csrf`, the
   login moves the victim onto an identifier the sibling cannot guess — and the sibling,
   being same-site, still gets the victim's `SameSite=Lax` cookie sent on its POSTs and
   presents the token it already knows. `RotateSession` still carries the token, because
   the idle and age rotations happen on requests the client did not ask to rotate
   anything on; `Login` replaces it, because a login is a request the client made and
   reads the response to.
10. **Resolving the RBAC identity per call was a real regression.** The first version of
    the RB-6 fix removed the shared map and resolved on every exported call, which for a
    session-backed strategy is a session lookup plus a user load — once per row, because
    `FieldFilteredDto.MarshalJSON` runs per DTO. A hundred-row list performed a hundred
    of each. The memo is back, on the request's own context where the data's lifetime
    actually is, keyed on the session id and user id so a login mid-request misses it.

---

## [1.5.1] and earlier

See git history.
