# Changelog

All notable changes to this project are documented in this file. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- A record from the coming Customer Management, Project Management or Invoicing tells the app by its name in the
  language of the page.

## [0.6.0] - 2026-12-26

### Security

- Signing out of Business Suite or another of its apps now also signs you out here, and an open page leads to the
  sign-in. Before, the register stayed signed in for up to 7 days, also for the next person at a shared computer. The provider
  must have the back-channel logout URL, which the suite sets. Sessions from before the update end as before.

### Added

- **Isolated mode.** `ISOLATED_MODE=true` stops every connection from the register to other servers: no emails,
  webhooks, single sign-on or suite features, whatever the other settings say. Administrators see it on every page and
  in *Settings*. Lending and the register's own API work as usual, and nothing piles up to be sent later. If nobody has a
  password yet, `ADMIN_EMAIL` and `ADMIN_PASSWORD` give an administrator one at the start.
- The example problem report of Business Suite can now lead to its handover in Handover Log, when the suite gives
  the link.
- The README tells in which operating modes the register works, and what it exchanges with each JSP-IT application, also
  how the items and counts move between the register and Stock Counter.
- **Only my tasks** in the suite dashboard's Today shows the loans you recorded and those lent to you.

### Changed

- The overdue number on the suite dashboard now also counts inspections and calibrations whose day has passed, and the
  number due today also counts the inspections, calibrations and warranty ends of the day. They were in the dashboard's
  Today but not in the numbers.
- The suite dashboard's Today marks late loans, inspections and calibrations as late, and no longer shows a warranty that
  has ended as overdue.
- On narrow screens the menu opens from a **Menu** button, and no page scrolls sideways. The link back to
  the suite is always first in the header and says **Business Suite**, also on a phone. Every page calls the suite so.
- In Finnish, the other apps of Business Suite are called by their Finnish names everywhere, as this one is
  *Lainausrekisteri*. Earlier the names were partly in English.

### Fixed

- The register now follows the language chosen in Business Suite: it opens in that language, and a page opened from
  another app, a bookmark or an email changes to it, unless you have already typed something on it. A language chosen in
  the register under *Account* is now used in the whole suite.

## [0.5.5] - 2026-12-26

### Changed

- The example data that JSP-IT Business Suite adds is now that of the example company the suite's apps share: the
  borrowers are its employees, and the projector is in one of its meeting rooms.

## [0.5.4] - 2026-12-25

### Security

- A sign-in link whose return address had a tab after the first slash could send the person to another site after signing in, because browsers leave the tab out. Return addresses with control characters now lead to the start page.

### Changed

- Updated golang.org/x/crypto to 0.62.0. No visible changes.

## [0.5.3] - 2026-12-18

### Changed

- Updated golang.org/x/crypto to 0.61.0 (and golang.org/x/sys to 0.51.0 and golang.org/x/text to 0.45.0, which it
  needs). No visible changes.

## [0.5.2] - 2026-12-14

### Fixed

- The suite's example data (`POST /api/suite/demo`) is now the same in English and Finnish, with the same number of
  records. It used the register's default categories only when they were in the language of the example data, and
  otherwise added five categories of its own in the other language (49 records instead of 44 on a Finnish register
  with English example data). It now uses the default categories in either language as they are, and adds a
  category only when neither name exists. Removing the example data still removes only what it added.
- The overview's "Latest checkouts and returns" is in the order the checkouts and returns happened, the latest
  first (the return time for a return, the checkout time for a checkout). It was in the order they were recorded,
  so a return could come after an earlier checkout, as in the example data.

### Changed

- The README screenshots now also come in Finnish (`docs/screenshots/fi/`), taken by the same script run.

## [0.5.1] - 2026-12-13

### Fixed

- The overview's "Due today and soon" table no longer runs past the right edge of the page in Finnish on a screen
  about 1280 pixels wide. The overdue and due-soon tables have tighter cells and go one below the other on screens
  narrower than 1200 pixels, a long state badge such as "Erääntyy tänään" wraps inside its cell, and a table wider
  than its column on any page scrolls in its own box instead of widening the page.

## [0.5.0] - 2026-12-13

### Added

- **Inventory counts.** `GET /api/v1/inventory/items` lists the items that are not retired with the codes that
  identify them when scanned (the address in the item's QR label and its asset tag), their location, whether they are
  on loan and whether they are marked missing, filtered by `location` if asked. `POST /api/v1/inventory/counts`
  records a count: the items found, missing and on loan, and the scanned codes that matched no item. It takes an
  `Idempotency-Key`, and the count remembers the key, so a count sent again is recorded once also after the stored
  answer has expired. `GET /api/v1/inventory/counts/{id}` returns a count. The OpenAPI document is version 1.3.0.
- **Stock Counter.** The Android app counts the items by their QR labels and sends the result: with the person's
  single sign-on access token from JSP-IT Business Suite (the token of the Stock Counter client with the register in
  its audience and the person's roles in the register), or with an API token with write access.
- **Missing items.** An item that a count did not find is marked missing with a missing report linked to the count,
  unless it is on loan by now, retired or marked missing already. The mark goes away by itself when the item is found
  in a count, returned or checked out, or when an administrator resolves the report. Missing items have a badge in
  the list and on the item's page, a filter "Only items marked missing", a section on the overview and, for
  administrators, a notification (`item_missing`) in the suite's bell.
- **Inventory count pages** (`/inventory`, linked from the equipment list): the counts with their totals, and each
  count with the items missing, on loan and found and the unknown codes, in light and dark mode and in Finnish and
  English. Counts are in the audit log.
- The demo data has an inventory count from Stock Counter that marked an item missing, and the suite export and
  import keep the counts and the links of missing reports to them (`inventoryCounts`, `countId`; exports of earlier
  versions import as before).

### Changed

- The register's summary on the suite dashboard shows the items marked missing in place of the items on loan: the
  summary has room for four figures, and missing items need someone to act. The items on loan stay on the
  register's own overview.

## [0.4.0] - 2026-12-13

### Added

- `GET /api/suite/notifications`: the person's notifications for the bell of JSP-IT Business Suite, newest first:
  the person's loans due within two days (`loan_due_soon`) and late (`loan_overdue`), a loan being the person's when
  they recorded its checkout or when its borrower has their email address, and, for administrators, inspections,
  calibrations and warranty ends within 30 days and passed inspections and calibrations (`care_due`, with the
  agenda's ids `inspection:<item id>`, `calibration:<item id>` and `warranty:<item id>`). In Finnish and English,
  `since` (by default 30 days back) and at most 100 items.
- The suite's bell and the administrators' messages in the register's pages: with single sign-on and `SUITE_URL`,
  a bell with the number of unread notifications next to the link back to the suite, opening the suite's
  notification panel, and the messages as notices under the top bar with "Read more" and "Dismiss". They load
  after the page, refresh every five minutes while the page is visible, and stay away when the dashboard is down,
  slow or refuses. Keyboard and screen reader friendly, in light and dark mode.
- `SUITE_INTERNAL_URL`: the dashboard's address for the register's own calls, by default `SUITE_URL`.

### Changed

- Single sign-on keeps the person's access and refresh tokens in the server's memory (never in the browser or in
  logs) when `SUITE_URL` is set, refreshes them when they expire within 30 seconds and forgets them at sign-out.
  The bell's own refreshes do not count as activity, so an open page does not keep an idle session alive.

## [0.3.0] - 2026-12-12

### Added

- **Inspection, calibration and warranty dates** on items, all optional: on the item form, on the item's page
  (marked overdue, ended or coming up), on the overview (the dates that have passed or come within 30 days), in the
  CSV export and import (`YYYY-MM-DD`), in the suite export and import, and in the API and the equipment events as
  `inspectionDue`, `calibrationDue` and `warrantyEnds` (`null` when not set). The OpenAPI document is version 1.2.0;
  the new fields are optional in the event schemas, so existing consumers keep working.
- **The dates in JSP-IT Business Suite.** The suite agenda and the dashboard's "Today" list show the inspections,
  calibrations and warranty ends of the items that are not retired as all-day items (`inspection:<item id>`,
  `calibration:<item id>`, `warranty:<item id>`) linked to the item. They are not copied to Document Expiry Tracker,
  so the suite shows each date once.
- **Problem reports.** Anyone who lends can report an item broken or missing on its page, with a note, and take an
  item in use out of use (maintenance) with the report. An administrator marks a report resolved; putting the item
  back in use stays a change of its status. Reports and resolutions are in the item's audit trail.
- **Equipment endpoints of the suite contract** for other apps, such as Handover Log: `GET /api/suite/equipment`
  finds items that are not retired, and `POST /api/suite/equipment/{id}/problems` reports a problem with one, with
  a link back to where it was noted. They take only a person's single sign-on access token, apply the person's role,
  answer errors as the interoperability standard asks (`400 validation`), and take an `Idempotency-Key` that the item
  remembers too, so a retried report is never made twice. They answer 404 when single sign-on is off.
- The demo data has inspection, calibration and warranty dates, and two problem reports from Handover Log.

## [0.2.0] - 2026-12-11

The API and the webhook events follow the
[JSP-IT application interoperability standard](https://github.com/JSP-IT-Solutions-Group/.github/blob/main/docs/interoperability/README.md)
1.0.0. See [Interoperability](README.md#interoperability) for the areas adopted and the tests of each.

### Security

- **Webhook addresses are checked against the resolved IP at every connection.** Endpoints must use `https`; the
  `http://localhost` allowance for testing is gone. Addresses on the server itself (loopback), link-local addresses
  such as the cloud metadata address `169.254.169.254`, unspecified, multicast, broadcast, documentation and other
  special-purpose addresses are always refused, and private networks (`10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7`) unless `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`. The check runs when
  an endpoint is saved and again when each delivery connects, so a name that later resolves to a refused address is
  refused too. Redirects are still not followed, and no proxy is used. A delivery to a refused address fails at once.
  Endpoints saved with an `http://` address are kept, but their deliveries fail until the address is changed.
- **Webhook signing secrets are encrypted at rest** (AES-256-GCM) with a key in `webhook-secrets.key` next to the
  database (`WEBHOOK_SECRETS_KEY_FILE`), made at the first start, readable only by the register. Existing secrets are
  encrypted at the first start of 0.2.0. Secrets are never logged, shown again or exported. Back the key file up with
  the database.

### Changed

- **Breaking, for an unreleased integration surface:** the checkout event type is now
  `fi.jsp-it.equipment-checkout.loan.checked-out.v1` (was `loan.checked_out.v1`), as the standard's event type format
  asks, and its schema is [docs/events/loan.checked-out.v1.schema.json](docs/events/loan.checked-out.v1.schema.json).
  No consumer of the events has been built or tested yet. Endpoints that had chosen the old type are moved to the new
  one by a database migration.
- Webhook events are stored in the same database transaction as the change they report (a transactional outbox): a
  change is never saved without its events, and no event is sent for a change that was not saved. Saving an item
  without changing anything no longer sends `equipment.updated`.
- The `webhook-id` header is now the event's `id`, the same on every retry and for every endpoint.
- API request bodies may contain fields the API does not know: they are ignored, as the standard asks, instead of
  being refused with `400 invalid_json`. A body that is not one JSON object is still `400 invalid_json`.
- An invalid or revoked token now answers `error` `invalid_token` (still 401, `code` `unauthorized`); an unreachable
  single sign-on provider answers `error` `unavailable` (still 503, `code` `sso_unavailable`).

### Added

- API errors carry `error`, a stable snake_case code from the standard's list (`validation`, `invalid_json`,
  `unauthorized`, `invalid_token`, `forbidden`, `not_found`, `version_mismatch`, `too_large`,
  `idempotency_key_reused`, `unavailable`, `internal`) or the register's own (such as `not_available`), and
  `message`, a text in Finnish or English from `Accept-Language`. Validation errors also carry `issues` by field in
  that language, and stay 422.
- Cursor paging: lists accept `cursor` and answer `nextCursor` (`null` on the last page); `GET /api/v1/categories`
  answers `nextCursor: null`.
- `ETag: "<version>"` on an item's `GET`, `POST` and `PATCH` answers and on their idempotent replays;
  `If-Match: *` matches any version.
- The OpenAPI document describes all of the above, has examples for every request and answer, and is linted in CI
  with vacuum and the standard's ruleset. Tests validate its examples and real API answers against its schemas,
  every error answer against the standard's error schema, every event against the standard's envelope, and the
  signatures against the standard's test vectors.
- Settings `WEBHOOKS_ALLOW_PRIVATE_NETWORKS` and `WEBHOOK_SECRETS_KEY_FILE`.

### Deprecated

- The `after` parameter and the `nextAfter` member of lists: use `cursor` and `nextCursor`.
- The `code` and `errors` members of API errors: use `error` and `issues`.
- All keep working within `/api/v1`.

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

[Unreleased]: https://github.com/JSP-IT/equipment-checkout/compare/v0.6.0...HEAD
[0.6.0]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.5...v0.6.0
[0.5.5]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.4...v0.5.5
[0.5.4]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.3...v0.5.4
[0.5.3]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.2...v0.5.3
[0.5.2]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.1...v0.5.2
[0.5.1]: https://github.com/JSP-IT/equipment-checkout/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/JSP-IT/equipment-checkout/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/JSP-IT/equipment-checkout/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/JSP-IT/equipment-checkout/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/JSP-IT/equipment-checkout/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/JSP-IT/equipment-checkout/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/JSP-IT/equipment-checkout/releases/tag/v0.1.0
