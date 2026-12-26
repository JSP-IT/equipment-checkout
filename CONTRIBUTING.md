# Contributing

Thank you for helping to improve Equipment Checkout. Bug reports, translations, documentation and code are all
welcome.

## Reporting issues

- Search the existing issues first.
- For bugs, describe what you did, what you expected and what happened, and include the version, how you run the
  register (Docker, release binary or source) and the browser. For due dates and reminders, include the time zone
  (`TZ`), the due date, the reminder settings and the date when you expected the email.
- Never include real people's information in issues or screenshots; use made-up data.
- Report security problems privately as described in [SECURITY.md](SECURITY.md), not in public issues.

## Development setup

Requirements: [Go 1.27](https://go.dev/dl/). Docker is optional (for the image).

```bash
ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=local-dev-password DEMO_DATA=true go run ./cmd/equipment-checkout
```

Open http://127.0.0.1:8080. Delete the `data` folder to start over. To try reminders without a real mail server,
run a local test SMTP server (for example Mailpit) and set `SMTP_HOST=127.0.0.1`, `SMTP_PORT=1025`,
`SMTP_SECURITY=none` and `SMTP_FROM=lending@example.com`. Webhooks go only to `https://` addresses outside
this computer: to try them, use a receiver with a TLS certificate in your network and set
`WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`, or a public test receiver. The tests use `httptest` TLS servers.

## Before you open a pull request

```bash
gofmt -l .                          # prints nothing
go vet ./...
go test -race ./...
go run ./scripts/checklicenses      # after dependency changes: go run ./scripts/checklicenses -write
```

## Guidelines

The lasting rules for people and coding assistants are in [.github/copilot-instructions.md](.github/copilot-instructions.md);
[AGENTS.md](AGENTS.md) points to it.

- **Rules belong in `internal/domain`** (loan states, due dates, reminder steps, availability) and need tests there.
  Dates are calendar dates in the server's time zone; use `domain.Date`, not `time.Time`, for them.
- **Permissions** are decided in `internal/auth/policy.go` and checked in the handlers. Add a test to
  `internal/web/web_test.go` for every new action and role.
- **One open loan per item:** lend only through `store.Checkout`, which uses a transaction and the unique index.
- **Reminders must never be sent twice:** claim a delivery in the store before sending.
- **API and events:** a change to `/api/v1` must keep existing callers working; update `api/openapi.json` (a test
  checks that every route is documented) and [docs/api.md](docs/api.md). A change to an event's `data` must keep its
  schema in `docs/events` true (a test checks every event against it).
- **Texts:** add every new text to both maps in `internal/i18n/messages.go`. Tests check that the keys and
  placeholders match and that every key used in the code and templates exists.
- **No inline styles or scripts:** the Content Security Policy blocks them. Use classes in
  `internal/web/static/app.css` and `app.js`, and colours from the CSS variables, so that the dark theme works.
  Pages must keep working without JavaScript.
- **Connections to other servers** go only through `internal/outbound`, so that isolated mode stops them all. A test
  refuses HTTP clients and dialers made elsewhere.
- **Privacy:** do not log names, email addresses or record contents, and do not add external services, fonts or
  analytics. The API and the events never show borrowers' email addresses or notes.
- **Dependencies:** only permissively licensed modules (see [docs/dependency-licenses.md](docs/dependency-licenses.md));
  `scripts/checklicenses` runs in CI and keeps `THIRD_PARTY_LICENSES.txt` up to date.
- **Database changes:** add a new numbered file to `internal/store/migrations`; never edit a released migration.
- **Screenshots:** `scripts/screenshots.mjs` takes them from two demo containers and checks the colour contrast of
  the main pages in the light and dark themes with axe-core. The Finnish container also gives a Finnish version of
  every English screenshot in `docs/screenshots/fi/`, with the same file name.
- Update [CHANGELOG.md](CHANGELOG.md) under *Unreleased*.

## Releases

Maintainers release by updating `VERSION`, `CHANGELOG.md` and `.github/release-notes-vX.Y.Z.md`, merging, and pushing
an annotated tag `vX.Y.Z` on `main`. The release workflow builds the binaries, `SHA256SUMS`, the GitHub release and
the container image.
