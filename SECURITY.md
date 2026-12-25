# Security policy

## Reporting a vulnerability

Do not open a public issue or pull request for it. Use
[Report a vulnerability](https://github.com/osbits/gorgany/security/advisories/new) on the Security
tab, which only the maintainers can read. If the form is not available to you, open an issue that asks
for a private contact and says nothing about the problem itself.

Please include the version (`FrameworkVersion` in `constants.go`, or the one in your `go.mod`), what an
attacker can do, and the steps or a small program that shows it. If you have a fix, attach it to the
report.

## Supported versions

Fixes go into a new release of the latest minor version of `github.com/osbits/gorgany/v2`. Earlier ones
are not patched. A security fix is a patch release where that is possible, so
`go get -u=patch github.com/osbits/gorgany/v2` brings it.

## Where fixes are announced

Under `Security` in [CHANGELOG.md](CHANGELOG.md). What an application has to do for a release is in
[MIGRATION_v2.md](MIGRATION_v2.md). An application built on the framework needs a policy of its own; the
[app template](docs/app-template/SECURITY.md) has one to start from.
