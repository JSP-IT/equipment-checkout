# Dependency licences

Equipment Checkout is released under the [MIT licence](../LICENSE). This page records the licence review of its
dependencies for v0.1.0. `scripts/checklicenses` checks the licence of every module linked into the binary against
the allowed list in CI and verifies that [THIRD_PARTY_LICENSES.txt](../THIRD_PARTY_LICENSES.txt), which ships with
the binaries and in the Docker image (`/usr/share/doc/equipment-checkout/`), contains their licence texts, the
`NOTICE` file of the Apache-licensed modules and the licences of linked packages that have one of their own.

## Allowed licences

MIT, Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC and 0BSD. All are permissive and compatible with distributing the
register under MIT. Apache-2.0 asks that its licence and the modules' `NOTICE` files go with the binaries; they are
in `THIRD_PARTY_LICENSES.txt`.

## Linked into the binary

| Module | Version | Licence |
| --- | --- | --- |
| Go standard library | 1.27 | BSD-3-Clause |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause (includes SQLite, public domain, and sqlite-vec, MIT) |
| modernc.org/libc | v1.80.1 | BSD-3-Clause (includes parts of musl libc, MIT, and Go, BSD-3-Clause) |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause (includes parts of Go, BSD-3-Clause, and mmap-go, BSD-3-Clause) |
| golang.org/x/crypto | v0.60.0 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.38.0 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause |
| github.com/coreos/go-oidc/v3 | v3.22.0 | Apache-2.0 (with a `NOTICE` file) |
| github.com/go-jose/go-jose/v4 | v4.1.9 | Apache-2.0 (its `json` package, a fork of Go's `encoding/json`, BSD-3-Clause) |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| rsc.io/qr | v0.2.0 | BSD-3-Clause |
| github.com/dustin/go-humanize | v1.1.0 | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |

`go.mod` also lists `github.com/mattn/go-isatty` (MIT) and `github.com/ncruces/go-strftime` (MIT), which are not
linked into the register, and the test-only modules below. `rsc.io/qr` also has a package with cgo bindings to the C library libqrencode (LGPL); the
register does not import it, and only the module's pure Go encoder is linked (the binaries are built with
`CGO_ENABLED=0`).

## Embedded web assets

| Asset | Version | Licence | Licence file |
| --- | --- | --- | --- |
| [htmx](https://htmx.org/) | 2.0.11 | 0BSD | `internal/web/static/vendor/htmx.LICENSE.txt` |
| [Pico CSS](https://picocss.com/) | 2.1.1 | MIT | `internal/web/static/vendor/pico.LICENSE.md` |

The icon and styles are part of this project. No fonts are included: the pages use the system fonts.

## Used only by the tests (not linked into the binary)

| Module | Version | Licence | Use |
| --- | --- | --- | --- |
| github.com/santhosh-tekuri/jsonschema/v6 | v6.0.3 | Apache-2.0 | JSON Schema 2020-12 validation of the events, the error answers and the OpenAPI examples |
| golang.org/x/text | v0.44.0 | BSD-3-Clause | needed by the validator |

Reviewed for v0.2.0: both licences are on the allowed list.

## Build, test and CI tools (not distributed)

The Go toolchain (BSD-3-Clause), `golang.org/x/vuln` (govulncheck, BSD-3-Clause), `github.com/daveshanley/vacuum`
(the OpenAPI linter, MIT), GitHub Actions from the `actions` organisation (MIT), and for screenshots and the colour
contrast check only `playwright-core` (Apache-2.0) and `axe-core` (MPL-2.0, used as a tool and not distributed).

## Docker image

The image is based on `gcr.io/distroless/static-debian13` (Debian packages such as `ca-certificates`, `tzdata` and
`base-files` under their own licences, as distributed by the distroless project) and contains only the register's
binary and the licence files.
