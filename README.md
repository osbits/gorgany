# gorgany

Gorgany is an opinionated Go framework for HTTP servers and CLI applications. It brings
dependency injection, authentication and authorisation, an ORM and query builder over
several SQL engines, validation, events, background jobs, mail, i18n and server-side views.
Applications are composed from providers in one composition root.

```bash
go get github.com/osbits/gorgany/v2@latest
```

The module is `github.com/osbits/gorgany/v2` and needs Go 1.26 or later. Build deployed
binaries with the patched toolchain named in [`go.mod`](go.mod). Releases follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html), and
[`CHANGELOG.md`](CHANGELOG.md) records every change.

## Starting an application

Start from [`docs/app-template/`](docs/app-template/). It is a working application in the
recommended layout, and its unit, integration and e2e tiers pass. The layout:

- `cmd/app` (the server) and `cmd/cli` (the console);
- one composition root in `pkg/provider`;
- migrations and seeders registered in one place;
- a Dockerfile, a Makefile and a pipeline.

[`docs/PROJECT_STRUCTURE.md`](docs/PROJECT_STRUCTURE.md) explains the layout and walks
through "Starting a new service from the template" step by step.
[`docs/APP_TESTING.md`](docs/APP_TESTING.md), [`docs/API_CONTRACT.md`](docs/API_CONTRACT.md)
and [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) cover testing, the API contract and shipping
such a service.

Coming from gorgany v1.5.1? Follow [`MIGRATION_v2.md`](MIGRATION_v2.md), or hand
[`MIGRATE_TO_V2_PROMPT.md`](MIGRATE_TO_V2_PROMPT.md) to a coding agent working in your
application's repository. Already on v2? Each release that needs action from applications
has an "Upgrading to vX.Y.Z" section at the end of the migration guide.

## What is in the box

| Area | What you get | Where |
|------|--------------|-------|
| Application lifecycle | Server and console modes, a dev and a prod run mode, `.env` and Viper configuration, providers with `Register` and `Boot` phases | `app/`, `config/`, `provider/` |
| Dependency injection | A container with singleton and transient scopes and struct-tag injection (`container:"inject"`) | `service/` |
| HTTP | A router on chi, a middleware pipeline with include and exclude patterns, request binding from JSON, query strings and multipart forms, and an API envelope with field allowlists | `http/`, `decoder/`, `model/` |
| Authentication | JWT (HS256) and session strategies, sessions in memory or in the database, and CSRF and same-origin protection | `auth/`, `http/middleware/` |
| Authorisation | Role-based and field-level access control, with access rules applied to queries | `model/access_control.go` |
| Data | An ORM over GORM, an engine-agnostic query builder that leaves all SQL to the dialects, migrations, seeders, and `VerifyModel` for tables owned by another application | `db/` |
| SQL engines | PostgreSQL and MySQL built in. SQL Server and Azure SQL are opt-in, with optional Microsoft Entra ID sign-in | `db/sql/driver/` |
| Validation | go-playground/validator with the framework's own rules, and error messages localised from a catalog | `validator/` |
| Everything else | An event bus, a job scheduler, mail, i18n, Amber and Go-template views, rate limiting, and serving a single-page app | `event/`, `job/`, `mail/`, `i18n/`, `view/` |
| Testing support | A database harness for Postgres, MySQL and SQL Server with several isolation strategies | `testsupport/` |

SQL Server and the Azure SDK stay out of your binary unless you import their driver
packages. A test (`db/sql/driver/builtin/split_test.go`) keeps it that way.

## Documentation

[`docs/README.md`](docs/README.md) is the index. The feature guides:

- [Dialects](docs/DIALECTS.md): what each engine refuses or translates.
- [SQL Server](docs/SQLSERVER.md).
- [Testing](docs/TESTING.md): the `testsupport` database harness.
- [Validation](docs/VALIDATION.md).
- [CSRF](docs/CSRF.md).
- [Rate limiting](docs/RATE_LIMITING.md).
- [Serving a single-page app](docs/SPA.md).

## Working on the framework

```bash
go build ./... && go vet ./... && go test ./...
```

- **Golden files.** [`db/sql/core/testdata/`](db/sql/core/testdata/) and
  [`db/sql/builder/testdata/`](db/sql/builder/testdata/) pin the SQL that Postgres and MySQL
  render. `go test ./db/sql/core -run Golden -update` rewrites one. A changed golden is
  changed SQL, so it needs a CHANGELOG entry.
- **Live tests.** These run against real engines, under the `livedb` build tag:
  `go test -tags=livedb ./e2e/tests ./testsupport`. `E2E_REQUIRE_LIVE=1` and
  `E2E_REQUIRE_SQLSERVER=1` make a missing engine fail the run instead of being skipped.
- **The e2e harness.** `sh e2e/run.sh` runs the whole stack in Docker: the fixture
  application and the live engines. Add `E2E_REQUIRE_SQLSERVER=1` to include SQL Server.
  [`docs/TESTING.md`](docs/TESTING.md) has the details.
- **CI.** It runs the build, vet, the unit and race tests, the live suites on all three
  engines, the e2e harness and `govulncheck` (`.github/workflows/`).

[`AGENTS.md`](AGENTS.md) (and its copy [`CLAUDE.md`](CLAUDE.md)) describes the architecture,
the conventions and the test layout for anyone, human or agent, changing the code.

## Releasing

Maintainers cut releases as described in [`docs/RELEASING.md`](docs/RELEASING.md): choosing
the version, the checks, the release commit, and publishing with `./.github/push.sh vX.Y.Z`,
which tags the release and pushes it to GitHub. Coding agents follow the `release` skill in
[`.claude/skills/release/`](.claude/skills/release/SKILL.md).

## License

Gorgany is open-source software owned by **osbits** / Gorgany contributors.

Licensed under the **Apache License, Version 2.0**. See [`LICENSE`](LICENSE).

SPDX: `Apache-2.0`
