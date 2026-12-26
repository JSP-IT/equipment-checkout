# Equipment Checkout: instructions for coding assistants

A self-hosted register for lending shared equipment: loans, due dates, email reminders, labels and inventory counts, with
a versioned API and webhooks. One Go 1.27 program with server-rendered HTML (`html/template`, htmx, Pico CSS) and an
embedded SQLite database. It is for free lending: no fees, payments or asset accounting.

## Build and test

```bash
ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=local-dev-password DEMO_DATA=true go run ./cmd/equipment-checkout
gofmt -l .                          # prints nothing
go vet ./...
go test -race ./...
go run ./scripts/checklicenses      # after dependency changes: with -write
```

## Lasting rules

- **The app works alone.** No feature may need JSP-IT Business Suite, single sign-on, email or the internet.
- **Operating modes:** standalone and server are the default; isolated and suite-integrated are supported. Do not add a
  local (browser storage), offline or headless mode, a PWA or a synchronization engine without a decision of the
  maintainers.
- **Data:** the register owns the equipment, borrowers, loans, problem reports, inventory counts and the audit trail. It
  never shares a database with another app and never synchronizes in two directions. Another app's record is kept only as
  a title and a link, or as an external reference.
- **Submissions go one way**, with stable identifiers and an idempotency key, so that repeating one never makes a second
  record: inventory counts from Stock Counter and problem reports from Handover Log are recorded once.
- **One open loan per item:** lend only through `store.Checkout`. Permissions are decided in `internal/auth/policy.go`.
- **API and events:** `/api/v1` keeps existing callers working. A change also updates `api/openapi.json`, `docs/api.md` and
  the schemas in `docs/events`.
- **Every connection to another server** goes through `internal/outbound` and is off with `ISOLATED_MODE=true`. In that
  mode emails and webhook events are neither sent nor queued. A new outbound setting also goes to `outboundSettings` in
  `cmd/equipment-checkout/main.go`.
- **Never send a reminder twice:** claim the delivery in the store first. Example data never sends anything.
- **Privacy:** no names or email addresses in logs; the API and the events never show borrowers' email addresses or notes.
- No telemetry, CDNs or web fonts. No new dependency without a good reason; only permissive licences.
- An optional integration is not advertised in the app or the documents before it exists.
- Never edit a released migration in `internal/store/migrations`; add a new one.

## User interface and documents

- Every text in English and Finnish (`internal/i18n/messages.go`). Pages work without JavaScript, with a keyboard and a
  screen reader, on a phone, and in the light and the dark theme. No inline styles or scripts.
- When a mode, a setting or an integration changes, update in the same change the README sections *Operating Modes and
  Deployment Options* and *Integrations with other JSP-IT applications*, `CHANGELOG.md`, and in
  [jsp-business-suite](https://github.com/JSP-IT/jsp-business-suite) the compatibility table and the registry
  `internal/modules`.
- Commit messages are plain English sentences, without `Co-authored-by` or lines that credit an AI tool.

## Shared documents of the suite

- [Checklist for a new app](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/new-app-checklist.md)
- [Operating modes](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/operating-modes.md)
- [Data ownership](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/data-ownership.md)
- [Integration contract](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/integration.md)
