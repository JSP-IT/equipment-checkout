# Changelog

All notable changes to this project are documented in this file. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.1] - 2026-12-11

### Security

- Built with Go 1.27.5, which fixes six vulnerabilities in the Go standard library that reach the register's code,
  among them excessive memory use when parsing forms and uploads (GO-2026-7037, GO-2026-7038, GO-2026-7039,
  GO-2026-7049, GO-2026-7051, GO-2026-7052). The CI and release builds now always use the newest Go patch release.

## [0.1.0] - 2026-12-09

First release: a self-hosted register for lending equipment free of charge, for small businesses, schools and
associations. Finnish (Lainausrekisteri) and English.

### Added

- **Equipment register** with stable IDs and asset tags, categories with their own loan periods (five example
  categories on first start), condition (new, good, fair, poor, damaged), status (in use, in maintenance, retired),
  serial number, location, notes and a reference to another system. Items with a lending history are retired, not
  deleted.
- **Borrowers** with minimal personal data: only a name is required; a member or student number, a group and an
  email address (for reminders) are optional. Borrowers without loans can be deleted, others anonymised: the
  personal data goes and the lending history stays.
- **Checkout and return**: lend from the item's page or by scanning its label, with a due date suggested from the
  category's loan period; return with the condition and a note; extend the due date. A checkout is one database
  transaction, and a unique index allows one open loan per item, so the same item is never lent twice, also when
  two people check it out at the same moment.
- **Availability overview**: available, out, overdue and due today at a glance, the overdue loans, the loans due
  today and soon, and the latest checkouts and returns. A scan or search field opens an item by its asset tag.
- **Due dates and overdue views**: loan states open, due soon, due today, overdue and returned, with days overdue,
  in the server's time zone.
- **Lending history and audit trail**: every item's and borrower's loans, and an audit trail of every change with
  who made it, for administrators.
- **Email reminders** over your own SMTP server: configurable days before the due date and days after it, to the
  borrower and to the user who lent the item; each reminder step is sent once per due date and recipient, and
  reminders to one recipient are combined into one email in their language. Overdue loans with no recipient go to
  the administrators. Failed emails are retried.
- **CSV export and import**: equipment, borrowers and loans as CSV that opens correctly in Excel with Finnish or
  English settings; import of equipment and borrowers with a preview, all or nothing.
- **QR-code labels**: a QR code on every item's page and printable label sheets for any filter.
- **Roles**: administrators and standard users.
- **Versioned API** `/api/v1` for inventory and resource booking systems: equipment, availability, categories,
  borrowers and loans, with stable UUIDs, paging, optimistic locking, RFC 9457 problem details and `Idempotency-Key`
  for writes. Read and write API tokens made by administrators. Described in OpenAPI 3.1 at
  `/api/v1/openapi.json` and in [docs/api.md](docs/api.md).
- **Webhook events** (optional, off by default): CloudEvents 1.0 JSON about equipment created, updated and deleted
  and loans checked out, returned, extended and overdue, delivered with Standard Webhooks signatures and retried
  with exponential backoff for about a day. Per-endpoint secrets, event selection, a test event and a delivery log.
  JSON schemas in [docs/events](docs/events).
- **Single sign-on** (optional) with OpenID Connect, and the JSP-IT Business Suite integration: suite summary, Today
  feed, agenda, example data, export and import endpoints, and a link back to the suite.
- **Demo data**: `DEMO_DATA=true` or the `demo` command adds a made-up organization's equipment, borrowers and
  loans in every state; demo data is marked and never sends email or events.
- **Security**: Argon2id passwords, sign-in throttling, CSRF protection, strict Content Security Policy, secure
  sessions, input validation and logs without personal data.
- Light and dark theme following the device, WCAG AA colour contrast (checked with axe-core); printed labels stay
  light. Works on phones and without JavaScript.
- One static binary or a distroless Docker image with an embedded SQLite database, migrations on start, a health
  check and an online `backup` command.

[Unreleased]: https://github.com/JSP-IT/equipment-checkout/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/JSP-IT/equipment-checkout/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/JSP-IT/equipment-checkout/releases/tag/v0.1.0
