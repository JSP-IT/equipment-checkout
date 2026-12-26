# Equipment Checkout

[![CI](https://github.com/JSP-IT/equipment-checkout/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/JSP-IT/equipment-checkout/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JSP-IT/equipment-checkout)](https://github.com/JSP-IT/equipment-checkout/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Go 1.27](https://img.shields.io/badge/Go-1.27-00add8)
![htmx](https://img.shields.io/badge/htmx-2-3d72d7)
![SQLite](https://img.shields.io/badge/SQLite-embedded-003b57)

> **Part of [JSP-IT Business Suite](https://github.com/JSP-IT/jsp-business-suite)**: JSP-IT business apps as one self-hosted suite, with single sign-on, a shared dashboard and one Docker Compose setup. Equipment Checkout also works on its own, as described below.

A self-hosted register for **lending equipment free of charge** in small businesses, schools and associations:
laptops and tablets, cameras and projectors, tools, event gear and sports equipment. It records **who has what and
until when**, shows what is **available, overdue or due today**, sends **email reminders** about due dates, keeps
the **lending history and an audit trail**, prints **QR-code labels**, and imports and exports **CSV**. Its
**versioned API** and **webhook events** let an inventory or a resource booking system work with it, but it needs
no other system. Finnish (*Lainausrekisteri*) and English.

One small binary or Docker image with an embedded SQLite database. No external services, fonts, scripts or
telemetry; email reminders use your own SMTP server.

![Overview: available, out, overdue and due today, the loans that need attention, the items marked missing and the latest checkouts and returns](docs/screenshots/dashboard.png)

> **Status: v0.5.5** (example data). Version 0.5.2 fixed the suite's example data and the order of the latest checkouts and returns. Version 0.5.0 takes [inventory counts](#inventory-counts-with-stock-counter): Stock Counter counts the items by their QR labels and sends the result back, and the items not found are marked missing until they turn up. Version 0.4 sent the register's notifications to the bell of [JSP-IT Business Suite](#single-sign-on-and-jsp-it-business-suite), and version 0.3 added inspection, calibration and warranty dates and problem reports. See the [changelog](CHANGELOG.md).

> **Free lending, not rental or asset accounting.** Equipment Checkout tracks loans of shared equipment. It has no
> rental fees, prices, invoices or payments, and it does not keep book values, depreciation or purchase records:
> use a rental or an asset management system for those. An item's *external reference* can point to its record in
> such a system.

## Contents

- [Features](#features)
- [Screenshots](#screenshots)
- [Quick start](#quick-start)
- [Operating Modes and Deployment Options](#operating-modes-and-deployment-options)
- [Integrations with other JSP-IT applications](#integrations-with-other-jsp-it-applications)
- [Practical examples](#practical-examples)
- [Loans, due dates and reminders](#loans-due-dates-and-reminders)
- [Roles](#roles)
- [CSV import and export](#csv-import-and-export)
- [API and webhooks](#api-and-webhooks)
- [Interoperability](#interoperability)
- [Single sign-on and JSP-IT Business Suite](#single-sign-on-and-jsp-it-business-suite)
- [Email (SMTP)](#email-smtp)
- [Configuration](#configuration)
- [Backup and restore](#backup-and-restore)
- [Security](#security)
- [Privacy](#privacy)
- [Architecture](#architecture)
- [Development](#development)
- [License](#license)

## Features

- **Equipment register** with stable IDs and asset tags, categories with their own loan periods, condition (new,
  good, fair, poor, damaged), status (in use, in maintenance, retired), serial number, location, internal notes and a
  reference to another system. Five example categories are created on first start. An item with a lending history
  is retired instead of deleted, so its history stays.
- **Borrowers** with minimal personal data: only a name is required. A member, student or employee number, a group
  and an email address (only for reminders) are optional.
- **Checkout and return**: lend from the item's page with a due date suggested from its category's loan period,
  return with the condition and a note, or extend the due date. A barcode or QR scanner typed into the search field
  on the overview opens the item at once.
- **No double checkout**: one transaction and a unique index allow one open loan per item, also when two people
  lend the same item at the same moment.
- **Availability overview** with the overdue loans, the loans due today and soon, and the latest checkouts and
  returns; **filters** by availability, category, condition and loan state that stay in the address.
- **Inspection, calibration and warranty dates** on items, optional: the overview lists the ones that have passed or
  come within 30 days, and the item's page marks them overdue or coming up.
- **Problem reports**: anyone who lends can report an item broken or missing on its page, with a note, and take it
  out of use (maintenance) with the report; an administrator marks the report resolved and puts the item back in
  use. With JSP-IT Business Suite, Handover Log can send the report from a handover, with a link back to it.
- **Inventory counts**: count the items with Stock Counter by scanning their QR labels, offline, and send the result
  back. An item that was not found is **marked missing**, with a badge, a filter and a place on the overview, until
  it is found, returned or checked out. See [Inventory counts with Stock Counter](#inventory-counts-with-stock-counter).
- **Lending history** for every item and borrower, and an **audit trail** of every change with who made it.
- **Email reminders**, configurable: days before the due date and days after it, to the borrower and to the user who
  lent the item, combined into one email per person. See [Loans, due dates and reminders](#loans-due-dates-and-reminders).
- **QR-code labels**: every item's page has its QR code, and label sheets print for any filter.
- **CSV export and import** that open correctly in Excel with Finnish or English settings, with an import preview.
- **Roles**: administrators and standard users.
- **Versioned API and webhook events** for inventory and resource booking systems: OpenAPI 3.1, API tokens,
  idempotent writes, CloudEvents with Standard Webhooks signatures. Optional; off until an administrator sets
  them up.
- **Finnish and English** user interface and emails; each user chooses their language.
- Works **without JavaScript**; htmx makes the filters faster where JavaScript is on. Works on phones; light and
  dark mode follow the device, and printed labels stay light.

## Screenshots

| | |
| --- | --- |
| ![Equipment list with filters, including items marked missing, and a Missing badge on the laser level](docs/screenshots/equipment.png) | ![An item with its checkout form, lending history and QR code](docs/screenshots/equipment-item.png) |
| Equipment with search, filters, labels and CSV download; an item marked missing has a badge. | An item: details, checkout, lending history, audit trail and QR code. |
| ![Loans that are out](docs/screenshots/loans.png) | ![An overdue loan with the return and extend forms](docs/screenshots/loan.png) |
| Loans that are out, with their states. | An overdue loan: return or extend it. |
| ![Finnish overview](docs/screenshots/dashboard-fi.png) | ![The overview in dark mode, with the items marked missing](docs/screenshots/dashboard-dark.png) |
| The overview in Finnish (*Lainausrekisteri*). | Dark mode. |
| ![Overdue loans in Finnish](docs/screenshots/loans-fi.png) | ![An item on loan in dark mode](docs/screenshots/equipment-item-dark.png) |
| Overdue loans in Finnish. | An item on loan, in dark mode. |
| ![QR-code labels](docs/screenshots/labels.png) | ![Settings](docs/screenshots/settings.png) |
| QR-code labels to print. | Lending and reminder settings. |
| ![Inventory counts: one Stock Counter count of the storage room with the numbers found, missing, on loan and unknown codes](docs/screenshots/inventory.png) | ![Inventory counts in dark mode](docs/screenshots/inventory-dark.png) |
| Inventory counts sent by Stock Counter. | Inventory counts, in dark mode. |
| ![An inventory count: two items found, one missing, two on loan and one unknown code, with the missing laser level marked missing](docs/screenshots/inventory-count.png) | ![An inventory count in dark mode](docs/screenshots/inventory-count-dark.png) |
| A count: the items missing, on loan and found, and the codes that matched no item. | A count, in dark mode. |
| ![An item marked missing: the Missing badge and the open missing report with a link to the inventory count that did not find it](docs/screenshots/equipment-missing.png) | ![An item marked missing in dark mode](docs/screenshots/equipment-missing-dark.png) |
| An item marked missing by a count, until it is found, returned or checked out. | An item marked missing, in dark mode. |
| ![Phone](docs/screenshots/mobile.png) | |
| On a phone. | |

## Quick start

### Docker (recommended)

```bash
git clone https://github.com/JSP-IT/equipment-checkout.git
cd equipment-checkout
# Edit ADMIN_EMAIL and ADMIN_PASSWORD in compose.yaml first.
docker compose up -d
```

Open http://localhost:8080 and sign in with `ADMIN_EMAIL` and `ADMIN_PASSWORD`. The first start creates the
administrator and the five example categories in the language of `DEFAULT_LANGUAGE`. After that the password
setting is ignored; remove it from `compose.yaml` (or use `ADMIN_PASSWORD_FILE` with a Docker secret).

The database is in the `checkout-data` volume (`/data/checkout.db` in the container). The image runs as a non-root
user, has no shell and reports its health to Docker. Database migrations run automatically on start.

Ready-made images for `linux/amd64` and `linux/arm64` are published with each release as
`ghcr.io/jsp-it/equipment-checkout:<version>` (for example `0.5.5`, or `0.5` for the latest 0.5 release).

### Demo data

Start with `DEMO_DATA=true` to add a made-up organization's equipment (18 items in five categories), seven
borrowers and loans in every state: overdue, due today, due soon, out and returned, with history, inspection,
calibration and warranty dates, and two problem reports from Handover Log, one open and one resolved. Demo data is
added only when there is none, it is marked in the database, and it never causes reminder emails or webhook events.
The demo staff (`maija.virtanen@demo.invalid`, `juha.nieminen@demo.invalid`) are inactive and cannot sign in. In
[JSP-IT Business Suite](#single-sign-on-and-jsp-it-business-suite) an administrator adds and removes example data
from the suite instead.

```bash
docker run --rm -p 127.0.0.1:8080:8080 -e ADMIN_EMAIL=admin@example.com -e ADMIN_PASSWORD=try-it-out-2026 \
  -e DEMO_DATA=true -e DEFAULT_LANGUAGE=fi equipment-checkout:local
```

Build `equipment-checkout:local` first with `docker build -t equipment-checkout:local .`, or use the published
image.

### From a release

Download the archive for your system from the [releases](https://github.com/JSP-IT/equipment-checkout/releases)
(Linux x64 and Arm64, Windows x64, macOS Apple silicon), check it against `SHA256SUMS`, unpack it and run:

```bash
ADMIN_EMAIL=you@example.com ADMIN_PASSWORD='a long password' ./equipment-checkout
```

On Windows PowerShell:

```powershell
$env:ADMIN_EMAIL = "you@example.com"; $env:ADMIN_PASSWORD = "a long password"; .\equipment-checkout.exe
```

It listens on http://127.0.0.1:8080 and keeps its database in `data/checkout.db` next to where you start it. The
binaries have no dependencies.

### From source

Requires [Go 1.27](https://go.dev/dl/).

```bash
ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=local-dev-password DEMO_DATA=true go run ./cmd/equipment-checkout
```

### Commands

| Command | |
| --- | --- |
| `equipment-checkout` or `serve` | Run the web server. |
| `equipment-checkout backup FILE` | Write a consistent copy of the database to `FILE` while the server runs. |
| `equipment-checkout demo` | Add (or renew) the demo data. Real data is not touched. |
| `equipment-checkout healthcheck` | Exit 0 if the local server answers (used by the Docker health check). |
| `equipment-checkout version` | Print the version. |

## Operating Modes and Deployment Options

Equipment Checkout works completely on its own, without JSP-IT Business Suite or any other app. The default mode is a
**standalone server with the register's own user accounts**: email, webhooks, single sign-on and the suite are off until
you set them.

| Mode | Support | In this app |
| --- | --- | --- |
| Standalone | Supported | The default. No other app, no single sign-on and no internet needed. |
| Server | Supported | One server and one database; people use it with a browser at the same time, and other systems through its [API](#api-and-webhooks). |
| Local | Not supported | The data is never kept in the browser. You can still run the server on your own computer: the binary answers only on that computer unless you set `HOST`. |
| Offline | Not supported | Lending needs a connection to the register's server; the server itself needs no internet. Stock Counter can count the items on a phone without a connection and send the result later. |
| Isolated | Supported **from the next release** | `ISOLATED_MODE=true`: the server makes no connections to other servers. See [Isolated mode](#isolated-mode). |
| Headless | Not supported | The [commands](#commands) are for maintenance; other programs use the API of the running server. |
| Suite-integrated | Supported | Optional: single sign-on, the dashboard, calendars, notifications and problem reports from handovers. See [Integrations](#integrations-with-other-jsp-it-applications). |

| | |
| --- | --- |
| Needs a server | Yes: one Docker container or one program file, with no separate database. |
| Internet | Not needed. Only a mail server, a webhook receiver or a sign-in service on the internet needs it. |
| Local network | People's browsers, and the phones that count with Stock Counter, must reach the server. |
| Sign-in | The register's own accounts (email address and password). Single sign-on is optional, beside the passwords or instead of them. Other systems use API tokens. |
| Where the data is | In one SQLite file on your server: `/data/checkout.db` in the Docker volume `checkout-data`, or `data/checkout.db` next to the program. |
| Data this app owns | The equipment and its categories, the borrowers, the loans, the problem reports, the inventory counts and the audit trail. |
| Synchronization | None. Other systems read the API or hear about changes from webhooks; the register fetches no data from them. |
| Backup and restore | One command while the register runs, and a copy of the webhook key file. See [Backup and restore](#backup-and-restore). |

### When something is not available

- **No internet:** the register works as usual. An email that cannot be sent is tried again after an hour, at most five
  times, and a webhook event for about a day.
- **The register's own server is off:** nobody can lend or return in it. A reminder whose day passed meanwhile is sent
  when the server is back, and Stock Counter keeps its count on the phone until then.
- **The sign-in service is off:** people who are signed in go on working and API tokens work. New single sign-ons fail
  with a message; a password works if password sign-in is on.
- **The suite's dashboard or another app is off:** only the bell and the messages are missing. A problem reported from a
  handover stays with the item.

### Examples

- **A school on its own.** One container on the school's server, passwords for the teachers, and reminders through the
  school's mail server. No other app is installed.
- **In the suite.** The evening shift reports a cracked tablet in Handover Log, and the tablet is out of use in the
  register at once. The due dates of the loans are in the shared calendar.
- **A closed network.** A workshop lends its tools in a network without internet, with `ISOLATED_MODE=true`. The overview
  shows the overdue loans, because no emails are sent, and Stock Counter still sends its counts with an API token.

### Isolated mode

*From the next release.* `ISOLATED_MODE=true` stops every connection from the register to other servers, whatever the
other settings say:

- **Off:** reminder emails, webhooks, single sign-on, and the suite's bell and messages. The addresses under `/api/suite/`
  answer 404, as they do without single sign-on.
- **Works as usual:** lending, returns, labels, CSV files, users, backups and the register's own API with API tokens.
- **Easy to see:** administrators see the badge *Isolated* on every page and an explanation in *Settings*. The log names
  the settings that are ignored at start, never their values.
- **Signing in:** passwords always work; `AUTH_LOCAL_LOGIN=false` is ignored. If no administrator has a password because
  everybody has used single sign-on, set `ADMIN_EMAIL` and `ADMIN_PASSWORD` for the start: an existing administrator with
  that address gets the password, and a new address becomes an administrator. The register does not start without a way
  in, and it gives nobody else more rights. That administrator can then set passwords for the others in *Users*.
- **Nothing is queued.** What happens during the mode makes no webhook events, also not afterwards. Events that were
  already waiting stay in the queue and are sent when the mode is turned off; those that are more than a day old get one
  more try. A loan gets at most the one reminder that is due on that day, not all the missed ones. New webhook endpoints
  and test events wait too.

The register stays one server with one database: several servers cannot share the file, and items cannot be lent without
a connection to the server. What the modes mean in every JSP-IT app is told in
[Operating modes](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/operating-modes.md).

## Integrations with other JSP-IT applications

Every integration is optional, and the register does all its own work without them. Stock Counter can work with the
register alone; the others need [single sign-on](#single-sign-on-and-jsp-it-business-suite), which JSP-IT Business Suite
sets up for you.

| Application | Integration | Data exchanged | Requirements |
| --- | --- | --- | --- |
| [Stock Counter](https://github.com/JSP-IT/stock-counter) | Counting the items by their QR labels | **Out:** the list of items with their codes, location, and whether they are on loan or missing. **In:** the result of the count | An `https` address the phone reaches, and an API token with *write* access or the suite's sign-in |
| [Handover Log](https://github.com/JSP-IT/handover-log) | An item is reported broken or missing from a handover | **Out:** items found by name or tag. **In:** the report, its note and a link to the handover | `SUITE_EQUIPMENT_URL` in Handover Log; the role `user` or `admin` here |
| [Business Calendar](https://github.com/JSP-IT/business-calendar) | Due dates in the shared calendar | **Out:** the due dates of loans and the inspection, calibration and warranty dates | `SUITE_AGENDA_URLS` in Business Calendar |
| [Meeting Minutes](https://github.com/JSP-IT/meeting-minutes) | Coming dates as topics of a meeting | **Out:** the same dates | `SUITE_AGENDA_URLS` in Meeting Minutes |
| [JSP-IT Business Suite](https://github.com/JSP-IT/jsp-business-suite) | Dashboard, notifications, example data and moving to another installation | **Out:** numbers, the day's events, notifications and, for an administrator, an export file. **In:** the number of unread notifications, the administrators' messages and an import file. **Both ways:** the person's language | `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` and `BASE_URL`; `SUITE_URL` for the bell |

Practical examples:

- **Stock Counter.** Once a year somebody walks through the storage room with a phone and scans the labels. The laser
  level is not on its shelf: it is marked missing in the register, until somebody brings it back.
- **Handover Log.** At the end of the evening shift the screen of a tablet is cracked. The shift reports it in the handover
  and takes the tablet out of use; nobody lends it the next morning, and the item's page leads back to the handover.
- **Business Calendar and Meeting Minutes.** The calibration of a measuring device is in the same calendar as other work,
  and the weekly meeting sees which loans are due.

**Setting up.** The suite sets the addresses and the sign-in for its own apps. If you connect the apps yourself, see
[Single sign-on](#single-sign-on-and-jsp-it-business-suite) and [Configuration](#configuration). Systems other than
JSP-IT apps use the [API and webhooks](#api-and-webhooks).

**Sign-in and roles.** A suite app always asks with the signed-in person's own right, so it can do only what the same
person may do in the register. An API token has the access that the administrator gave it.

**Whose data it is.** The register owns the equipment, loans, reports and counts. The handover stays in Handover Log: the
register keeps only its title and link. Nothing is copied back and forth; a count and a report are sent once, in one
direction, and sending one again does not make another.

**When the other app is away,** nothing changes in the register. When the register is away or isolated, Handover Log says
that it cannot reach it, and Stock Counter keeps the count on the phone. In [isolated mode](#isolated-mode) Stock Counter
works with an API token, but not with the suite's sign-in.

All connections between the apps are listed in
[App connections](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/app-connections.md).

### Inventory counts with Stock Counter

Stock Counter is an Android app. Any other client of the API can record counts in the same way.

1. **Snapshot.** Before the count, the phone downloads the items to count from `GET /api/v1/inventory/items`: all that are
   not retired, or one `location`. Each item has its codes (the address in its QR label and its asset tag) and tells
   whether it is on loan or marked missing at that moment. A label printed under another address of the register matches
   too, by the `/equipment/<id>` at its end. The snapshot changes nothing in the register.
2. **Counting.** The person scans the labels, also without a connection. The items on loan are expected to be away.
3. **Submission.** The phone sends the whole result to `POST /api/v1/inventory/counts`: the items found, missing and on
   loan, and the scanned codes that matched no item. It is recorded as a whole or not at all, with at most 20,000 items
   and 1,000 unknown codes.
4. **Protection against duplicates.** Every count has its own `Idempotency-Key`. A count sent again after a lost answer
   gets the same answer, and the count itself remembers its sender and key, so it is recorded once also when it is sent
   again days later. The same key with another content is refused (422) for 24 hours.

The register keeps the count under *Equipment → Inventory counts* and **marks the missing items missing**: each gets
a missing report linked to the count, unless it is on loan by now, retired or marked missing already. An item marked
missing has a badge in the list and on its page, the list has the filter *Only items marked missing*, the overview
lists the missing items, the register's summary on the suite dashboard counts them and administrators get a
notification in the suite's bell. The mark goes away by itself when the item is found in a later count, returned or
checked out, or when an administrator resolves the report on the item's page.

**Signing in.** With JSP-IT Business Suite, Stock Counter signs the person in through the suite (OpenID Connect with
PKCE in the phone's browser) and sends the person's own access token. The suite's client `stock-counter` puts the
register's client in the token's audience and the person's roles in the register in the token, so the register
checks it exactly like its own tokens: recording a count needs the `user` or `admin` role. Without single sign-on,
an administrator makes an API token with *write* access for Stock Counter under *Settings → API tokens*. See
[docs/api.md](docs/api.md#endpoints) for the details.

## Practical examples

**Laptops for staff and events.** In *Laptops and tablets* (loan period 14 days) add each laptop with its asset tag
(`LT-01`, `LT-02`…), serial number and location, and print the label sheet from the equipment list. When someone
takes a laptop, scan its label into the overview's search field, choose the borrower and check it out: the due date
is two weeks ahead. The borrower gets an email the day before, and the overview lists the laptop as overdue from
the day after the due date.

**A school's AV equipment.** Borrowers are students with their student number as the reference and their class as
the group; email addresses are optional. Teachers have standard user accounts and lend and take back equipment;
an administrator keeps the register. When a projector comes back damaged, the return records the condition and a
note, and an administrator sets it *in maintenance* until it is repaired: it cannot be lent meanwhile.

**An association's tent and tables.** Members borrow event gear for a weekend. Set the category's loan period to
3 days, turn off reminders to borrowers if members have no email addresses, and keep the staff reminders: the
volunteer who lent the tent gets the reminder and the overdue notices.

**With a booking or inventory system.** A booking system creates loans through the API when a booking starts and
returns them when it ends, with its booking ID as the loan's external reference; an inventory system keeps its item
IDs in the items' external reference and hears about changes through webhooks. See [API and
webhooks](#api-and-webhooks).

## Loans, due dates and reminders

All dates are calendar dates in the server's time zone (`TZ`).

| State | When |
| --- | --- |
| **Out** | The loan is open and the due date is more than two days away. |
| **Due soon** | The due date is one or two days away. |
| **Due today** | Today is the due date. A loan is due through its due date. |
| **Overdue** | The due date has passed; the lists show the days overdue. |
| **Returned** | The item came back. |

- **Due dates.** The default is the loan period of the item's category, or the register's default loan period
  (14 days, in *Settings*). A due date is today or later and at most a year away. Extending a loan changes the due
  date and starts its reminders again.
- **Availability.** An item is *available* when it is in use and not on loan, *on loan* while a loan is open, and
  *in maintenance* or *retired* by its status. Only available items can be lent.
- **Reminder settings** (*Settings*): the days before the due date (default: 1, the day before; 0 is the due date)
  and the days after it (default: 1 and 7), and whether to email borrowers with an address and the user who lent
  the item.
- Every `REMINDER_INTERVAL_MINUTES` (default 60) the register checks the open loans. The most recent reminder step
  whose day has come is due; if the server was off on its day, it is sent when it is back. Each step goes **once**
  to each recipient for each due date, however often the check runs: the delivery log in the database makes sure of
  it, also across restarts.
- One recipient gets one email with all their due loans, in their own language (borrowers in `DEFAULT_LANGUAGE`).
  Borrowers get a short note without links; staff get the borrower's name and a link to each loan.
- An overdue loan that would reach nobody (no borrower address and staff reminders off, or the lender is no longer
  active) goes to the administrators, so it is not forgotten.
- A failed email is retried after an hour, up to 5 times. Each loan's page shows its reminder log.
- *Settings → Send due reminders now* runs the check at once; *Send a test email to me* checks the SMTP settings.

## Roles

| | Standard user | Administrator |
| --- | --- | --- |
| See equipment, availability, loans and borrowers; download the equipment list; print labels | ✓ | ✓ |
| Check out, return and extend loans | ✓ | ✓ |
| Add and edit borrowers | ✓ | ✓ |
| Add, edit, retire and delete equipment; manage categories | | ✓ |
| Anonymise and delete borrowers | | ✓ |
| Export borrowers and loans (CSV); import CSV | | ✓ |
| Read the audit trail | | ✓ |
| Manage users, settings, webhooks and API tokens | | ✓ |

The last active administrator cannot be removed or demoted.

## CSV import and export

- **Export** equipment (any filter), borrowers and loans (any filter) as CSV: UTF-8 with a byte order mark,
  semicolons in Finnish and commas in English, so that Excel opens them right. Cells that a spreadsheet would run as
  formulas are prefixed with an apostrophe.
- **Import** equipment or borrowers (*Settings → Import*): the importer reads the column names of both languages and
  the condition and status names of both languages, separated by commas, semicolons or tabs, up to 5,000 rows. A
  row with an `ID` updates that record; a row without one adds a record, or updates the item with the same asset tag
  (the borrower with the same reference). Categories that do not exist are created. The inspection, calibration and
  warranty dates are `YYYY-MM-DD`; a column that is left out keeps its values.
- An import is checked as a whole first and shown as a **preview** with every row's changes and problems. Nothing is
  stored until you accept it, and then everything is stored in one transaction or nothing is. Imported items send
  their webhook events like other changes.
- An exported file can be edited in Excel and imported again.

## API and webhooks

For inventory, resource booking and other systems. Both are optional, and the register works without them.

- **API** under `/api/v1`: equipment (list, read, add, change, delete), availability counts, categories, borrowers
  and loans (list, read, check out, return, extend), inventory counts (the items to count, record a count, read a
  count), with stable UUIDs, cursor paging, `externalRef` for the other
  system's IDs, optimistic locking with `ETag` and `If-Match`, RFC 9457 problem details with a stable `error` code
  and a `message` in Finnish or English, and an `Idempotency-Key` header for safe retries. An administrator makes
  **API tokens** under *Settings → API tokens*, with *read* or *write* access. With single sign-on on, people's
  access tokens work too. The OpenAPI 3.1 document is served at `/api/v1/openapi.json` and kept in
  [api/openapi.json](api/openapi.json).
- **Webhooks** under *Settings → Webhooks*: events about equipment created, updated and deleted and loans checked
  out, returned, extended and overdue, as CloudEvents 1.0 JSON with Standard Webhooks signatures
  (`webhook-id`, `webhook-timestamp`, `webhook-signature`), stored with the change in one transaction and retried
  with exponential backoff for about a day, with a per-endpoint secret (encrypted at rest), a test event, a delivery
  log and a switch to turn an endpoint off. Only `https://` addresses outside the server's own and private networks.
  Off by default.

[docs/api.md](docs/api.md) documents the endpoints, the events and how to verify them, and
[docs/events](docs/events) has the events' JSON schemas. Besides Stock Counter, no integration with a specific inventory
or booking product has been built or tested yet.

## Interoperability

Equipment Checkout follows the
[JSP-IT application interoperability standard](https://github.com/JSP-IT-Solutions-Group/.github/blob/main/docs/interoperability/README.md),
**version 1.0.0**, which lets JSP-IT apps and other systems work together over documented HTTPS and JSON without
any shared infrastructure. The register adopts these areas of it; the tests named check each one:

| Area | What the register does | Tests |
| --- | --- | --- |
| 1. Webhook security | `https` only; addresses on this computer, link-local (cloud metadata), special-purpose and, unless `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`, private addresses refused when saved and again at connect time, against the resolved IP; no redirects or proxies. | `TestCheckURL`, `TestGuardAddresses`, `TestDeliveriesConnectOnlyToAllowedAddresses`, `TestHTTPEndpointsAreNotSentTo`, `TestWebhookEndpointAddresses` |
| 2. Transactional outbox | Every event is stored in the same database transaction as the change it reports. | `TestChangesRecordTheirEventsInTheirTransaction`, `TestAChangeWithoutItsEventIsNotStored`, `TestEventsGoOnlyWhereWanted` |
| 3. Event types | `fi.jsp-it.equipment-checkout.<resource>.<action>.v1`, such as `loan.checked-out.v1`; endpoints of the old `loan.checked_out.v1` moved by a migration. | `TestMigrationRenamesTheCheckoutEventType` |
| 4. Event format and signatures | CloudEvents 1.0 valid against the standard's envelope ([copy](docs/events/standard)) and the [schema of each type](docs/events); Standard Webhooks signatures matching the standard's test vectors; `webhook-id` is the event ID. | `TestEventsMatchTheStandardAndTheirSchemas`, `TestSchemasRefuseWrongEvents`, `TestSignMatchesTheStandardVectors`, `TestVerifyMatchesTheStandardVectors` |
| 5. API errors | Problem details with `error` (codes of the standard's list, and the register's own conflict codes) and `message` in `fi` or `en` from `Accept-Language`; validation stays 422 as in v0.1. | `TestAPIErrorMessagesFollowTheLanguage`, `TestAPIErrorCodesAreTranslated`, and every API test through `problemCode`, which validates each error answer against the standard's `error.schema.json` |
| 6. Unknown request fields | Ignored; a body that is not JSON is still `400 invalid_json`. | `TestAPIEquipment` |
| 7. Pagination | `limit` and an opaque `cursor`; `nextCursor` is `null` on the last page. `after` and `nextAfter` are deprecated. | `TestAPIPaging` |
| 8. Idempotency | `Idempotency-Key` per caller, fingerprint = method + path + body, `Idempotent-Replayed: true` on a replay, `422 idempotency_key_reused`. | `TestAPIIdempotency` |
| 9. Optimistic locking | `ETag: "<version>"` on an item's `GET`, `POST` and `PATCH`; `If-Match` with `412 version_mismatch`. | `TestAPIEquipment` |
| 10. Webhook secrets | Encrypted at rest (AES-256-GCM) with a key file made at the first start; never logged, shown again or exported. | `TestWebhookSecretsAreEncrypted` |

The API is described in [api/openapi.json](api/openapi.json) (OpenAPI 3.1), which CI lints with vacuum and the
standard's [ruleset](api/vacuum-ruleset.yaml); `TestOpenAPIExamplesMatchTheirSchemas` validates its examples and
`TestAPIAnswersMatchTheOpenAPISchemas` real answers against its schemas, and `TestOpenAPIDocumentsEveryRoute`
keeps it in step with the routes. The events are listed in [docs/api.md](docs/api.md#webhook-events). Finnish
and English stay complete: `internal/i18n` tests compare the keys of both languages.

## Single sign-on and JSP-IT Business Suite

The register can sign people in through an OpenID Connect provider such as Keycloak, Microsoft Entra ID or any
other standard provider, and it implements the [integration contract](https://github.com/JSP-IT/jsp-business-suite/blob/main/docs/integration.md)
of [JSP-IT Business Suite](https://github.com/JSP-IT/jsp-business-suite): one sign-in for the suite's apps, the
register's numbers and the day's due dates, checkouts and returns on the suite dashboard, the due dates and the
inspection, calibration and warranty dates in the suite's calendars, and problem reports from Handover Log. Without
these settings it uses its own accounts.

Register the register at the provider as a confidential client with:

- redirect URI `BASE_URL/auth/oidc/callback`, post-logout redirect URI `BASE_URL/`;
- back-channel logout URL `BASE_URL/auth/oidc/backchannel-logout` (or the same path at an address that the provider's
  server reaches), with the session's `sid` in the logout token;
- PKCE (`S256`) and the scopes `openid profile email`;
- the person's roles for the client in the claim `resource_access.<client id>.roles` (Keycloak's client roles):
  `user` or `admin`. With both, `admin` counts.

Then set `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` and `BASE_URL` (see
[Configuration](#configuration)). The sign-in page gets a single sign-on button.

- **People and roles.** At each sign-in the register finds the person's user by the provider's subject, or links an
  existing user with the same email address if the provider has verified it, or creates a new user. The name, email
  address and role come from the provider at every sign-in. A person without either role gets no access. A user
  deactivated in the register stays out.
- **Single sign-on only.** With `AUTH_LOCAL_LOGIN=false` there is no password sign-in: people, passwords and roles
  are managed at the provider, and the register needs no `ADMIN_EMAIL` or `ADMIN_PASSWORD`. The first person with the
  `admin` role administers the register. The sign-in page then goes straight to the provider, so a person who is
  already signed in there gets in without a click. It stays, with the sign-in button, when it has a message to
  show, such as a sign-in error or the notice after signing out.
- **Signing out** also ends the session at the provider. When a person signs out somewhere else, such as on the suite's
  dashboard, or an administrator ends their session at the provider, the provider tells the register, and the sessions here
  that came from the same sign-in end at once (OpenID Connect Back-Channel Logout). An open page then leads to the sign-in
  at the next click. Another browser of the person and password sign-ins are not touched. If the provider cannot reach the
  register, the session lasts until it expires.
- **Suite summary.** `GET /api/suite/summary` answers the suite dashboard with four numbers: what is
  overdue (loans, and inspections and calibrations whose day has passed), what is due today (loans, inspections,
  calibrations and warranty ends), items marked missing and items available. Each is linked to its list, or to the
  overview when it counts more than loans. It accepts only the provider's access tokens whose audience includes the
  register's client, and answers 404 when single sign-on is off.
- **Suite feed.** `GET /api/suite/feed?date=YYYY-MM-DD&tz=Europe/Helsinki` gives the dashboard's "Today" list: the
  loans due on the day and the items' inspections, calibrations and warranty ends on the day (all-day items; the
  person's own loans first when the list is full) and the checkouts and returns recorded during the day so far,
  at most 50 items. `mine` is `true` for a loan whose checkout the person recorded or whose borrower has their email
  address; the dates of an item are nobody's own.
- **Suite agenda.** `GET /api/suite/agenda?from=YYYY-MM-DD&to=YYYY-MM-DD&tz=Europe/Helsinki` gives the due dates of
  the open loans and the inspection, calibration and warranty dates of the items that are not retired, for every day
  of the range (at most 92 days, at most 500 items), with the same `id`s as the feed: `due:<loan id>`,
  `inspection:<item id>`, `calibration:<item id>` and `warranty:<item id>`. These dates are only here: they are not
  copied to Document Expiry Tracker, so the suite's calendar shows each date once. A loan that has not been returned and
  an inspection or calibration that has not been done stay on their day with the tone `danger`; these are the overdue
  number of the summary. A warranty that has ended is `neutral`. Every role sees every loan and item, so `scope=all`
  gives the same items. A missing item has no due date, so it is only in the summary and the notifications.
- **Suite equipment.** For other apps of the suite, such as Handover Log: `GET /api/suite/equipment?q=&limit=` finds
  items that are not retired (an item whose asset tag is `q` first; `limit` 1–50, 20 by default), and
  `POST /api/suite/equipment/{id}/problems` reports a problem with one: `kind` `broken` or `missing`, an optional
  `note` (up to 1,000 characters), `maintenance: true` to take an item in use out of use, and the `source` it came
  from (`app`, `title`, `url`), which the item's page links to. Both take only a person's access token and apply the
  person's role (reporting needs `user` or `admin`); errors follow the interoperability standard (`400 validation`).
  An `Idempotency-Key` makes a retry safe, and the item remembers it too, so a report is never made twice. A
  retired or unknown item is `404 not_found`.
- **Suite demo data.** `POST /api/suite/demo?tz=Europe/Helsinki` adds the [demo data](#demo-data) in the language of
  `Accept-Language`, with dates from today; posting again replaces it, `DELETE /api/suite/demo` removes only the
  marked rows (a loan of a demo item or to a demo borrower counts as demo data and goes with them; a real item in a
  demo category loses its category), and `GET /api/suite/demo` tells whether it is there. `PUT /api/suite/demo/links`
  with `{"links": {"handover-evening": "https://…"}}` sets which handover the example problem report of the tablet
  leads to: only on that example row, other keys are ignored, and 400 answers another shape, more than 100 links or an
  address that is not `http` or `https` or is longer than 2000 characters. Changing the example data needs the `admin`
  role.
- **Suite export and import.** For moving to another suite installation: `GET /api/suite/export` answers everything
  the organization keeps in the register as one JSON document (`format` `equipment-checkout-suite-export`,
  `formatVersion` 1): the lending settings, categories, equipment, borrowers, loans, problem reports (with the links
  to their sources, which `urlRewrites` move like other links, and to the inventory counts that reported items
  missing), the inventory counts, the reminder log and the audit trail, with their IDs, and the people they refer to by email address. Example data, sessions, passwords, API
  tokens, webhook endpoints and single sign-on subjects are left out. `GET /api/suite/import` tells whether the
  register is empty (no equipment, borrowers or loans of its own), and `POST /api/suite/import` stores a document in
  an empty register, all or nothing, after checking all of it. People are matched by email address or created
  without a password with the `user` role; the imported reminder log keeps reminders that were sent already from going
  out again. All three need the `admin` role.

The suite endpoints are tested against the contract with a test provider and keys, without network access.

### Notifications and messages in the suite

- **Notifications for the suite's bell.** `GET /api/suite/notifications?since=<RFC 3339 time>` (by default 30 days
  back) gives the suite dashboard what the person should know, newest first, at most 100. A loan is the person's
  when they recorded its checkout or when its borrower has the person's email address. `loan_due_soon`: such a loan
  is due within two days (from the start of the day it became due soon; id `due_soon:<loan id>`). `loan_overdue`:
  such a loan is late (from the start of the day after the due date; id `overdue:<loan id>`, and the due soon
  notification goes away). `care_due`, for administrators only: an item that is not retired has an inspection,
  calibration or warranty end within 30 days (from 30 days before the date), or its inspection or calibration date
  has passed (from the day after, as a new notification with the same id). Its ids are those of the agenda:
  `inspection:<item id>`, `calibration:<item id>` and `warranty:<item id>`. `item_missing`, for administrators
  only: an item that is not retired is marked missing (from the time it was reported; id `missing:<report id>`; it
  goes away when the item turns up). It works like the summary: the same
  tokens, roles and languages, 404 without single sign-on, 400 for an invalid `since`.
- **The suite's bell and messages in the register.** With single sign-on and `SUITE_URL`, each page shows next to
  the link back to the suite a bell with the person's number of unread notifications, which opens the suite's
  notification panel, and the suite administrators' messages as notices under the top bar, each with a "Dismiss"
  button. The page's script asks the register (`GET /suite-bar`, refreshed every five minutes while the page is
  visible), and the register asks the dashboard with the person's own access token, at most once a minute per
  session and with a 3-second limit. The tokens from single sign-on are kept in the register's memory only, never in
  the browser or in logs, refreshed when they expire within 30 seconds and forgotten at sign-out; after a restart,
  or after a password sign-in, the bell appears again at the next single sign-on. When the dashboard is down, slow
  or refuses, the page shows only the link back to the suite. Set `SUITE_INTERNAL_URL` when the register reaches
  the dashboard at another address than the browser, for example `http://portal:8080` inside the suite's Compose
  network.
- **The suite's language.** The register follows the language the person chose in the suite: from `lang=fi` or `lang=en`
  in the address of the sign-in (`/auth/oidc/login?next=…&lang=…`) and from `language` in the dashboard's answer for the
  bell. It is saved like a choice under *Account*, and an untouched page loads itself again once to be in it. When people
  change their own language in the register, the register tells the dashboard (`PUT /api/suite-bar/language`, with their own
  token and a 3-second limit). Without single sign-on or `SUITE_URL` the register's language is its own.

## Email (SMTP)

Reminders are off until `SMTP_HOST` is set, and always in [isolated mode](#isolated-mode). Use an account or relay of your own mail service.

```bash
# Port 587 with STARTTLS (the default; the register refuses to send if the server does not offer STARTTLS)
SMTP_HOST=smtp.example.com
SMTP_PORT=587
SMTP_SECURITY=starttls
SMTP_USERNAME=lending@example.com
SMTP_PASSWORD_FILE=/run/secrets/smtp_password
SMTP_FROM="Equipment Checkout <lending@example.com>"
BASE_URL=https://lending.example.com   # adds a link to each loan in the staff emails
```

Use `SMTP_SECURITY=tls` for port 465. `SMTP_SECURITY=none` is only for a relay on the same host or a trusted
network, and is refused together with a user name so that the password is never sent unencrypted.

## Configuration

All settings are environment variables. A secret can also be read from a file with `ADMIN_PASSWORD_FILE`,
`SMTP_PASSWORD_FILE` and `OIDC_CLIENT_SECRET_FILE`.

| Variable | Default | |
| --- | --- | --- |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | – | The first administrator, created when the database has no users. Password at least 10 characters. |
| `ADMIN_NAME` | `Administrator` | Name of the first administrator. |
| `DEFAULT_LANGUAGE` | `en` | `en` or `fi`: the first administrator, the example categories, the sign-in page (when the browser does not ask for a supported language) and the emails to borrowers. |
| `TZ` | system | Time zone for dates, for example `Europe/Helsinki`. |
| `HOST`, `PORT` | `127.0.0.1`, `8080` | Listening address. The Docker image uses `0.0.0.0`. |
| `DATABASE_PATH` | `data/checkout.db` | SQLite database file. The Docker image uses `/data/checkout.db`. |
| `BASE_URL` | – | Public address, for links in emails and on QR labels. An `https://` address turns on secure cookies. |
| `COOKIE_SECURE` | from `BASE_URL` | `true` sends the session cookie only over HTTPS (with the `__Host-` prefix) and adds HSTS. |
| `TRUST_PROXY` | `false` | `true` behind a reverse proxy: the client address for sign-in throttling is read from `X-Forwarded-For`. |
| `SESSION_IDLE_HOURS` | `8` | Sign out after this long without activity. |
| `SESSION_MAX_DAYS` | `7` | Sign out after this long in any case. |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_SECURITY`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | –, `587`, `starttls` | See [Email](#email-smtp). |
| `REMINDER_INTERVAL_MINUTES` | `60` | How often reminders are checked (5–1440). |
| `WEBHOOK_INTERVAL_SECONDS` | `15` | How often webhook deliveries are sent (5–3600). |
| `WEBHOOKS_ALLOW_PRIVATE_NETWORKS` | `false` | `true` allows webhook endpoints in private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7`), for a receiver in your own network. Addresses on this computer, link-local (such as cloud metadata) and other special addresses stay refused. |
| `WEBHOOK_SECRETS_KEY_FILE` | `webhook-secrets.key` next to the database | The key that encrypts the webhook signing secrets, made at the first start (32 random bytes, base64, readable only by the register). Back it up with the database. |
| `DEMO_DATA` | `false` | Add the demo data when there is none. Never in production. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `ISOLATED_MODE` | `false` | From the next release. `true` stops every connection to other servers and wins over the email, webhook, single sign-on and suite settings; a value that is not clear stops the start. See [Isolated mode](#isolated-mode). |
| `OIDC_ISSUER` | – | Single sign-on provider, for example `https://auth.example.com/realms/jsp-suite`. Turns single sign-on on; needs `BASE_URL`. See [Single sign-on](#single-sign-on-and-jsp-it-business-suite). |
| `OIDC_CLIENT_ID` | `equipment-checkout` | The register's client id at the provider. |
| `OIDC_CLIENT_SECRET` | – | The client secret (or `OIDC_CLIENT_SECRET_FILE`). |
| `OIDC_PROVIDER_NAME` | – | Name on the sign-in button, for example `Business Suite`. |
| `AUTH_LOCAL_LOGIN` | `true` | `false` turns off password sign-in and user and password management when single sign-on is on. Ignored in isolated mode. |
| `SUITE_URL` | – | Address of the JSP-IT Business Suite dashboard, linked from the header. With single sign-on also the suite's bell and messages. |
| `SUITE_INTERNAL_URL` | `SUITE_URL` | The dashboard's address for the register's own calls (the bell and messages), for example `http://portal:8080` in the suite's Compose network. |

The organization name, the default loan period and the reminder settings are set in the app under *Settings*.

Behind a reverse proxy, pass the original `Host` header (for example `proxy_set_header Host $host;` in nginx): the
register refuses form posts whose `Origin` does not match it.

## Backup and restore

The `backup` command writes a consistent copy while the register runs:

```bash
docker compose exec checkout equipment-checkout backup /data/backup-2026-12-09.db
docker compose cp checkout:/data/backup-2026-12-09.db .
```

Without Docker: `./equipment-checkout backup backups/checkout-2026-12-09.db`. Back up regularly and keep copies
elsewhere. Keep a copy of the key file `webhook-secrets.key` (next to the database, `/data` in Docker) too: it
encrypts the webhook signing secrets, and the `backup` command copies only the database. A database restored
without its key works, but its webhook endpoints cannot sign until their secrets are replaced under *Settings →
Webhooks*. To restore, stop the register, replace `checkout.db` with the backup (and remove any `checkout.db-wal` and
`checkout.db-shm` files next to it), and start it again:

```bash
docker compose stop checkout
docker compose cp backup-2026-12-09.db checkout:/data/checkout.db
docker compose start checkout
```

Newer versions update the database automatically on start (numbered migrations in `internal/store/migrations`);
take a backup before upgrading. The CSV exports are a readable copy of the equipment, borrowers and loans, but not a
full backup: use the `backup` command for that.

## Security

- Single sign-on uses the authorization code flow with PKCE, `state` and `nonce`; ID tokens are checked for their
  signature, issuer, audience, expiry and nonce. The suite endpoints accept only signed access tokens for the
  register's client. The person's tokens for the suite's bell stay in the server's memory and are never sent to the
  browser or logged.
- Passwords are hashed with Argon2id. Five failed sign-ins from one address or for one account block sign-in for 15
  minutes; unknown addresses take as long to check as known ones.
- Sessions are random tokens stored only as hashes, in an `HttpOnly`, `SameSite=Lax` cookie (`Secure` and
  `__Host-` with HTTPS), with idle and absolute time limits. Changing a password signs out the other sessions.
- Every form and htmx request carries a CSRF token, and posts from other origins are refused. The API accepts only
  bearer tokens; API tokens are stored only as hashes.
- Strict Content Security Policy without inline scripts or styles, `X-Frame-Options: DENY`, `nosniff`,
  `Referrer-Policy: same-origin`, no caching of pages.
- Authorization is checked on the server for every action; checkouts are transactional, so an item is never lent
  twice.
- Webhooks go only to `https://` addresses chosen by an administrator, are signed, and carry no borrower names or
  email addresses. Addresses on the server itself, link-local (cloud metadata) and other special addresses, and
  private networks unless allowed, are refused when saved and again against the resolved IP at every connection;
  redirects are not followed. The signing secrets are encrypted at rest.
- CSV exports neutralise spreadsheet formulas. Email subjects cannot inject headers.

See [SECURITY.md](SECURITY.md) for reporting vulnerabilities.

## Privacy

The register stores the users' names and email addresses, the borrowers' names and whatever optional details you
add (reference, group, email address, notes), and the loans, all in your own database. Logs contain no names, email
addresses or record contents. The API and the webhook events never show borrowers' email addresses or notes, and
events name the borrower only by ID. Nothing is sent anywhere except the reminder emails, the webhook events to the
endpoints an administrator sets up, and, in JSP-IT Business Suite, the export that an administrator starts and the
person's own access token, with which the register asks the suite's dashboard for the person's bell and messages. In
[isolated mode](#isolated-mode) the server sends nothing at all.

Collect only what you need: an email address only when the borrower wants reminders. A borrower without loans can
be deleted; a borrower with a lending history can be **anonymised**: the name, reference, group, email address and
notes are removed and the loans stay, without them.

## Architecture

- Go standard library HTTP server with server-rendered `html/template` pages; [htmx](https://htmx.org/) 2 and
  [Pico CSS](https://picocss.com/) 2 are vendored and embedded in the binary.
- SQLite through [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) (pure Go, no cgo), with migrations run on
  start, WAL mode and foreign keys. One open loan per item is enforced by a unique index.
- QR codes with [rsc.io/qr](https://pkg.go.dev/rsc.io/qr); single sign-on with
  [go-oidc](https://github.com/coreos/go-oidc); Argon2id from `golang.org/x/crypto`.
- `internal/domain` has the loan states, due dates, reminder steps and availability; `internal/auth` the
  permissions; `internal/store` the database; `internal/reminders` the scheduler and SMTP; `internal/webhooks` the
  events and their delivery; `internal/web` the pages, the API and the suite endpoints; `internal/csvio` the CSV
  files; `internal/suitebar` the suite's bell and messages; `internal/outbound` the gate that every connection to
  another server goes through.

## Development

```bash
go test -race ./...                  # unit, HTTP, API, webhook and suite tests
go vet ./... && gofmt -l .
go run ./scripts/checklicenses       # dependency licences and THIRD_PARTY_LICENSES.txt
go run github.com/daveshanley/vacuum@v0.43.0 lint --details --no-banner --no-update-check \
  --fail-severity warn --ruleset api/vacuum-ruleset.yaml api/openapi.json   # OpenAPI lint, as in CI
docker build -t equipment-checkout:local .
```

`scripts/screenshots.mjs` takes the screenshots from two demo containers and checks the colour contrast of the main
pages in the light and dark themes with axe-core. The Finnish container also gives a Finnish version of every English
screenshot in `docs/screenshots/fi/`, with the same file name. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE). Third-party licences are in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) and
[docs/dependency-licenses.md](docs/dependency-licenses.md).

Equipment Checkout is also offered as the JSP-Product™ solution JSP-EquipmentCheckout™.
