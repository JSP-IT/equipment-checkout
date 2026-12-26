# API and webhook events

Equipment Checkout has a versioned API under `/api/v1` and optional outgoing webhook events, so that other systems,
such as an inventory or a resource booking app, can read the equipment and its availability, lend and return items,
record inventory counts, and hear about changes. Neither is needed to use the register, and the register needs no other system to work.

- The API is described in [OpenAPI 3.1](../api/openapi.json), served by every installation at
  `GET /api/v1/openapi.json` (no token needed).
- The events are [CloudEvents 1.0](https://github.com/cloudevents/spec/blob/v1.0.2/cloudevents/spec.md) JSON documents
  delivered as [Standard Webhooks](https://www.standardwebhooks.com/). Their JSON schemas are in
  [docs/events](events/).
- The JSP-IT Business Suite endpoints (`/api/suite/...`) are a separate contract for the suite's dashboard and its
  other apps, such as the equipment endpoints that Handover Log uses to report a broken or missing item; see the
  [README](../README.md#single-sign-on-and-jsp-it-business-suite).

The API and the events follow the
[JSP-IT application interoperability standard](https://github.com/JSP-IT-Solutions-Group/.github/blob/main/docs/interoperability/README.md)
1.0.0 (see the [README](../README.md#interoperability) for what that covers). The tests check every route against
the OpenAPI document, the document's examples and real answers against its schemas, every error answer against the
standard's error format, and every event against the standard's envelope and its own schema. Stock Counter, the
suite's phone app for counting, uses the inventory endpoints. No integration with another inventory or booking
product has been built or tested; the API and the events are the documented, tested way for such a system to
connect.

## Contents

- [Authentication and access](#authentication-and-access)
- [Conventions](#conventions)
- [Endpoints](#endpoints)
- [Examples](#examples)
- [Idempotency](#idempotency)
- [Errors](#errors)
- [Webhook events](#webhook-events)
- [Receiving events](#receiving-events)
- [Versioning](#versioning)

## Authentication and access

Every request except the OpenAPI document needs a bearer token:

```
Authorization: Bearer eqc_...
```

- **API tokens.** An administrator makes them under *Settings → API tokens*, gives each a name (such as the system
  that uses it) and chooses *read* or *write*. The token is shown once; only its hash is stored. A revoked token stops
  working at once. Changes made with a token are recorded in the audit trail as `API: <token name>`.
- **Single sign-on access tokens.** With single sign-on on, an access token of a person from the provider works
  too, if its audience includes the register's client and the person has a role in it. The person is linked like at
  sign-in, and their changes are recorded under their name. A token issued to another client of the provider, such
  as the phone app Stock Counter, works when the provider adds the register's client to its audience and its roles
  in the register to the token (see the README).

| Access | Read token | Person with the `user` role | Write token, person with the `admin` role |
| --- | --- | --- | --- |
| Read equipment, categories, availability, loans, the items to count and inventory counts | ✓ | ✓ | ✓ |
| Read and add borrowers; check out, return and extend loans; record inventory counts | | ✓ | ✓ |
| Add, change and delete equipment | | | ✓ |

A token without the needed access gets `403 forbidden`. The API is not affected by `AUTH_LOCAL_LOGIN`.

## Conventions

- **Stable IDs.** Every record has a UUID (`3fa2…`) that never changes, also across a move to another JSP-IT Business
  Suite installation. The asset tag on the label is unique too, and can be changed.
- **References to other systems.** Equipment and loans have an `externalRef` (up to 200 characters): put your
  inventory ID on the item, or your booking ID on the loan, and filter by it (`?externalRef=`).
- **Dates and times.** Dates (`dueDate`) are `YYYY-MM-DD` in the register's time zone (`TZ`); times are UTC in
  RFC 3339 (`2026-12-09T08:15:00Z`).
- **Care dates.** Since 0.3.0 an item has three optional dates: `inspectionDue`, `calibrationDue` and
  `warrantyEnds`, `null` when not set. `PATCH` changes the ones given and keeps the others; `null` or `""` clears
  one. The app shows them on the item, on the overview and, with single sign-on, in the suite's calendar.
- **Lists** are paged in ID order: `limit` (1–500, default 100) and `cursor`, the `nextCursor` of the previous page.
  `nextCursor` is `null` on the last page. A cursor is opaque: pass it back as it is, and do not build or read one.
  `GET /api/v1/categories` answers all categories on one page, with `nextCursor: null`.
- **Deprecated paging.** Pages also carry `nextAfter`, the same position as an item ID, and lists still accept it as
  `after`, as in version 0.1. Both are deprecated: use `cursor` and `nextCursor`. They keep working within `/api/v1`.
  Sending both `cursor` and `after` is refused with `400 invalid_parameter`.
- **Bodies** are JSON, at most 256 KiB (4 MiB for an inventory count). Fields the API does not know are ignored, so
  that a client can send fields that a later version understands; a body that is not one JSON object is refused with
  `400 invalid_json`.
- **Optimistic locking.** An item has a `version`, which starts at 1 and grows with every change. `GET`, `POST` and
  `PATCH` of an item send it as the `ETag` header (`ETag: "3"`). `PATCH` with `If-Match: "3"` (or `"version": 3` in
  the body) is refused with `412 version_mismatch`, and changes nothing, when someone changed the item after
  version 3. `If-Match: *` and no `If-Match` accept any version: the last change wins.
- **Language.** Error messages follow `Accept-Language`: Finnish (`fi`) or English (`en`, the default). Codes, field
  names and enum values are never translated.
- **Privacy.** The API never returns borrowers' email addresses or notes, or the items' internal notes. Loans name the
  borrower only by ID; reading the borrower needs lend access.
- Responses carry `Cache-Control: no-store`.

## Endpoints

| Method and path | Access | |
| --- | --- | --- |
| `GET /api/v1/openapi.json` | none | This API's OpenAPI 3.1 document. |
| `GET /api/v1/equipment` | read | Equipment, with filters `q`, `categoryId`, `availability` (`available`, `on_loan`, `maintenance`, `retired`), `condition`, `externalRef` and `updatedSince` (RFC 3339). Retired items are included. |
| `POST /api/v1/equipment` | write | Add an item: `assetTag` and `name` are required. `201` with the item. |
| `GET /api/v1/equipment/{id}` | read | One item, with its open loan's ID and due date. |
| `PATCH /api/v1/equipment/{id}` | write | Change the fields given; the others keep their values. |
| `DELETE /api/v1/equipment/{id}` | write | Delete an item without loans (`409 has_loans` otherwise: retire it instead). `204`. |
| `GET /api/v1/availability` | read | Counts: `available`, `onLoan`, `maintenance`, `retired`, `overdue`, `dueToday`. |
| `GET /api/v1/categories` | read | The categories, with their loan periods. |
| `GET /api/v1/borrowers` | lend | Borrowers, with `q` and `includeInactive=true`. |
| `POST /api/v1/borrowers` | lend | Add a borrower: `name`, optional `reference` (unique), `group` and `email`. |
| `GET /api/v1/borrowers/{id}` | lend | One borrower. |
| `GET /api/v1/loans` | read | Loans, with `state`, `equipmentId`, `borrowerId` and `externalRef`. As a filter, `state=open` means every loan that is out (also overdue ones); `due_soon`, `due_today`, `overdue` and `returned` select those. Without `state`, all loans. |
| `POST /api/v1/loans` | lend | Check an item out (see below). `201` with the loan. |
| `GET /api/v1/loans/{id}` | read | One loan. |
| `POST /api/v1/loans/{id}/return` | lend | Return it, with an optional `condition` and `note`. |
| `POST /api/v1/loans/{id}/extend` | lend | Change the due date: `{"dueDate": "2026-12-20"}`. |
| `GET /api/v1/inventory/items` | read | The items to count (not retired), with their `codes`, `location`, `onLoan` and `missing`; filter `location`. |
| `POST /api/v1/inventory/counts` | lend | Record an inventory count (see below). `201` with the count. |
| `GET /api/v1/inventory/counts/{id}` | read | One inventory count with the result of each item. |

**Checking out.** `POST /api/v1/loans` takes `equipmentId` and either `borrowerId` or `borrower` (`{name,
reference, group, email}`: a borrower with the same `reference` is used, otherwise a new one is added), an optional
`dueDate` (today or later, at most a year away; by default the loan period of the item's category or the register's
default), `note` and `externalRef`. The checkout is one database transaction, and a unique index allows one open
loan per item: of two simultaneous checkouts of the same item, exactly one succeeds and the other gets
`409 not_available`. An item in maintenance or retired gets `409 not_lendable`, an inactive borrower
`422 borrower_inactive`.

**Loan states.** A loan is `open` until two days before its due date, then `due_soon`, `due_today` on the due date
and `overdue` from the next day; `daysOverdue` counts the days after the due date. A returned loan is `returned`.
The states are worked out for today in the register's time zone each time a loan is read.

**Inventory counts.** Since 0.5.0 a phone app such as Stock Counter can count the items by their QR labels:

1. `GET /api/v1/inventory/items` (paged, optionally `?location=`) gives each item that is not retired with its
   `codes`: the address in its QR label (`https://lending.example.com/equipment/{id}`) and its asset tag. A scanned
   code matches an item when it equals one of the codes (the asset tag without regard to case) or is an address that
   ends in `/equipment/{id}`, so that labels printed under another address of the register match too. `onLoan`
   tells which items are expected to be away; `missing` which are marked missing already.
2. The count happens offline.
3. `POST /api/v1/inventory/counts` with an `Idempotency-Key` records the result: `countedAt` (RFC 3339, now by
   default, at most an hour ahead), `counter` (by default the caller), `location` (the location counted; empty for
   all), `note`, `app` (such as `stock-counter`), and the lists `found`, `missing` and `onLoan` (item IDs; an item in
   one list only, 20 000 items at most) and `unknown` (scanned codes that matched no item, 1 000 at most). At least
   one item or code is needed.

What the register does with a count, in one transaction:

- Each **missing** item is marked missing: it gets a missing report linked to the count, unless it is marked missing
  already. A missing item that is on loan by now is recorded as on loan and not marked; a retired one is recorded
  but not marked.
- Each item **found** has its open missing reports resolved.
- An ID of no item is kept with the unknown codes.
- The count is recorded once per caller and `Idempotency-Key`, also when the same count is sent again after the
  stored answer has expired (24 hours).

An item stays marked missing until it is found in a count, returned or checked out, or an administrator resolves
the report on the item's page. Marked items have a filter on the equipment list (`/equipment?missing=1`), a badge
on the list and the item's page, a section on the overview, the `missing` figure of the suite summary and, for
administrators, an `item_missing` notification. The counts are listed under *Equipment → Inventory counts*.

## Examples

```bash
BASE=https://lending.example.com
TOKEN=eqc_...   # Settings → API tokens

# What is available now?
curl -s -H "Authorization: Bearer $TOKEN" "$BASE/api/v1/equipment?availability=available&limit=50"

# Lend an item to a member, for a booking of another system; a retry with the same key lends it only once.
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: booking-4711-checkout" \
  -d '{"equipmentId": "0b8f…", "borrower": {"name": "Aino Laine", "reference": "M-1042"},
       "dueDate": "2026-12-20", "externalRef": "booking-4711"}' \
  "$BASE/api/v1/loans"

# Return it.
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"condition": "good"}' "$BASE/api/v1/loans/5c1e…/return"

# Record an inventory count of the storage room.
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: count-2026-12-12-storage" \
  -d '{"location": "Storage room", "app": "stock-counter", "found": ["0b8f…"], "missing": ["7c2d…"],
       "onLoan": [], "unknown": ["6417700050015"]}' \
  "$BASE/api/v1/inventory/counts"
```

A loan as the API answers it (the same shape is the `data` of the loan events):

```json
{
  "id": "5c1e2f0a-8d7b-4a39-9f0e-2b6c1d4e7a90",
  "equipment": { "id": "0b8f6a1c-3e2d-4f5a-8b9c-1d2e3f4a5b6c", "assetTag": "AV-02", "name": "Mirrorless camera" },
  "borrower": { "id": "9d4c3b2a-1f0e-4d5c-8b7a-6f5e4d3c2b1a" },
  "checkedOutAt": "2026-12-09T08:15:00Z",
  "dueDate": "2026-12-20",
  "returnedAt": null,
  "state": "open",
  "daysOverdue": 0,
  "returnCondition": null,
  "externalRef": "booking-4711"
}
```

## Idempotency

`POST`, `PATCH` and `DELETE` accept an `Idempotency-Key` header (1–200 characters, such as a UUID or
`booking-4711-checkout`). The first answer to a key is stored for 24 hours.

- **Scope:** per caller. Keys of one API token (or, with single sign-on, one person) never meet the keys of another.
- **Fingerprint:** the method, the path (without the query) and the exact body. A retry with the same key and the
  same fingerprint gets the stored answer again, with its status, body and `ETag`, and the header
  `Idempotent-Replayed: true`; nothing is done twice.
- The same key with another fingerprint is refused with `422 idempotency_key_reused`.
- A retry sent while the first request is still running waits for its answer instead of getting
  `409 idempotency_key_in_use`, so the register never answers that code.
- Server errors (`5xx`) are not stored, so they can be retried.

Use a key for every checkout, borrower and inventory count that a retry could otherwise create twice.

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with
the members of the interoperability standard's error format
([`error.schema.json`](events/standard/error.schema.json)):

- `error`: a stable snake_case code, never translated. Read this, not the status alone.
- `message`: a text for people in the language of `Accept-Language` (`fi` or `en`; English by default).
- `detail`: technical detail in English, such as which parameter is wrong.
- `issues`: for `validation`, one entry per invalid field: `path` (the field's JSON name) and `message`, in the
  language of `Accept-Language`.
- `code` and `errors`: the code and the English messages by field of version 0.1, still sent for the clients that
  read them, and deprecated. `code` differs from `error` only for `validation` (`validation_failed`),
  `invalid_token` (`unauthorized`) and `unavailable` (`sso_unavailable`).

With `Accept-Language: fi`:

```json
{
  "type": "about:blank",
  "title": "Unprocessable Entity",
  "status": 422,
  "detail": "some fields are not valid",
  "error": "validation",
  "message": "Osa kentistä ei kelpaa.",
  "code": "validation_failed",
  "errors": { "name": "Required." },
  "issues": [{ "path": "name", "message": "Pakollinen." }]
}
```

| Status | `error` |
| --- | --- |
| 400 | `invalid_json` (the body is not one JSON object), `invalid_parameter` (a query parameter or `If-Match`), `invalid_idempotency_key` |
| 401 | `unauthorized` (no token), `invalid_token` (a token that is not valid, revoked or expired); with `WWW-Authenticate: Bearer` |
| 403 | `forbidden` |
| 404 | `not_found` |
| 409 | The register's own codes: `not_available`, `not_lendable`, `already_returned`, `has_loans`, `asset_tag_taken`, `reference_taken` |
| 412 | `version_mismatch` |
| 413 | `too_large` |
| 422 | `validation` (with `issues`; 422 rather than the standard's 400, as version 0.1 answered), `borrower_inactive`, `idempotency_key_reused` |
| 500 | `internal` |
| 503 | `unavailable`: a single sign-on token could not be checked because the provider did not answer |

The list may grow: treat an unknown `error` by its status.

## Webhook events

Webhooks are off until an administrator adds an endpoint under *Settings → Webhooks*: an `https://` address, a
description and the event types it wants (all by default). The signing secret (`whsec_…`) is shown once; it can be
replaced later, and an endpoint can be turned off or deleted. *Send a test event* sends a `webhook.test` event to
that endpoint only.

**Isolated mode.** With `ISOLATED_MODE=true` (from the next release) no events are recorded or sent, and changes made
during the mode send none afterwards either. Deliveries that were waiting already continue when the mode is turned off.
The API works as usual with API tokens. See [Isolated mode](../README.md#isolated-mode).

**Addresses.** Events go over `https` only. To keep a webhook from reaching into the server's own network, the
register refuses addresses on this computer (`localhost`, loopback), link-local addresses (such as the cloud
metadata address `169.254.169.254`), unspecified, multicast, broadcast, documentation and other special-purpose
addresses, and private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7`).
The address is checked when it is saved and again when each delivery connects, against the IP address the name
resolves to then, so a name that later points elsewhere is refused too. To deliver to a receiver in your own
private network, set `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`; the other addresses stay refused. A delivery to a
refused address fails at once and is not retried. Endpoints saved by version 0.1 with an `http://` address are
kept, but their deliveries fail with `use https` until the address is changed.

**Secrets at rest.** The endpoints' signing secrets are stored encrypted (AES-256-GCM) with a key in the file
`webhook-secrets.key` next to the database (`WEBHOOK_SECRETS_KEY_FILE`), made at the first start. Secrets stored by
version 0.1 are encrypted at the first start of 0.2.0. Back the key file up with the database: a database restored
without its key keeps working, but its endpoints cannot sign until their secrets are replaced. Secrets are never
logged, shown again or exported.

**Reliability.** An event is stored in the same database transaction as the change it reports (a transactional
outbox): a change is never saved without its events, and an event is never sent for a change that was not saved.

| Type | When | `subject` | `data` | Schema |
| --- | --- | --- | --- | --- |
| `fi.jsp-it.equipment-checkout.equipment.created.v1` | An item was added (in the app, through the API or by a CSV import). | item ID | the item | [schema](events/equipment.created.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.equipment.updated.v1` | An item was changed. | item ID | the item after the change | [schema](events/equipment.updated.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.equipment.deleted.v1` | An item without loans was deleted. | item ID | `{id, assetTag}` | [schema](events/equipment.deleted.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.loan.checked-out.v1` | An item was checked out. | loan ID | the loan | [schema](events/loan.checked-out.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.loan.returned.v1` | A loan was returned. | loan ID | the loan | [schema](events/loan.returned.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.loan.extended.v1` | An open loan's due date was changed. | loan ID | the loan | [schema](events/loan.extended.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.loan.overdue.v1` | An open loan became overdue: once per due date, checked every 10 minutes. | loan ID | the loan | [schema](events/loan.overdue.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.webhook.test.v1` | An administrator sent a test event. | endpoint ID | `{message}` | [schema](events/webhook.test.v1.schema.json) |

`data` is the record's representation in the API, so an event and `GET /api/v1/...` can be handled alike. Events
carry no borrower names, email addresses or notes. Example data (demo) never causes events.

An event, in the CloudEvents structured JSON format (`Content-Type: application/cloudevents+json; charset=utf-8`):

```json
{
  "specversion": "1.0",
  "id": "7a1d3e5f-2b4c-4d6e-8f0a-1b2c3d4e5f60",
  "source": "urn:jsp-it:equipment-checkout:6e0c1f8a-4b2d-4c3e-9f1a-2b3c4d5e6f70",
  "type": "fi.jsp-it.equipment-checkout.loan.returned.v1",
  "time": "2026-12-09T14:30:00Z",
  "subject": "5c1e2f0a-8d7b-4a39-9f0e-2b6c1d4e7a90",
  "datacontenttype": "application/json",
  "data": { "id": "5c1e2f0a-8d7b-4a39-9f0e-2b6c1d4e7a90", "state": "returned", "returnCondition": "good", "...": "..." }
}
```

`source` names the installation: a random ID made when the database is created. `id` is the event's ID, the same
for every endpoint that gets the event. Every event is valid against the standard's
[event envelope](events/standard/event.schema.json) and the schema of its type.

Version 0.1 named the checkout event `loan.checked_out.v1`. Version 0.2.0 renamed it `loan.checked-out.v1`, as the
standard's event type format asks, and moved the endpoints that had chosen the old type to the new one.

### Delivery

- Each event is sent as a `POST` with the [Standard Webhooks](https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md)
  headers `webhook-id`, `webhook-timestamp` (Unix seconds) and `webhook-signature` (`v1,` and the base64
  HMAC-SHA256 of `<webhook-id>.<webhook-timestamp>.<body>`, keyed with the base64-decoded part of the secret after
  `whsec_`).
- `webhook-id` is the event's `id`, and is the same on every retry, so a receiver can drop duplicates.
- Any `2xx` answer is success. `5xx`, `408`, `429`, a timeout (10 seconds) or a network error is retried after
  about 30 s, 2 min, 10 min, 30 min, 1 h, 2 h, 4 h, 8 h and 8 h (each ±20 %), for about a day in all. Other `4xx`
  answers are not retried. `410 Gone` turns the endpoint off.
- Redirects are not followed, and no proxy is used. Retries can change the order in which events arrive: use `time` and the record's
  `version` (items) or `state` (loans) rather than the order of arrival.
- *Settings → Webhooks* shows each endpoint's delivery log (the last 100 deliveries of the last 30 days) with the
  status, the attempts and the last answer's status code. The receivers' answers are not stored.
- Deliveries are sent every `WEBHOOK_INTERVAL_SECONDS` (default 15).

## Receiving events

Check the signature before trusting an event, and reject timestamps more than five minutes from your clock. In Go,
the register's own [`webhooks.Verify`](../internal/webhooks/webhooks.go) does this; any Standard Webhooks library
works too. The steps:

```python
import base64, hashlib, hmac, time

def verify(secret: str, headers, body: bytes) -> bool:
    key = base64.b64decode(secret.removeprefix("whsec_"))
    msg_id, ts = headers["webhook-id"], headers["webhook-timestamp"]
    if abs(time.time() - int(ts)) > 300:
        return False
    expected = base64.b64encode(hmac.new(key, f"{msg_id}.{ts}.".encode() + body, hashlib.sha256).digest()).decode()
    return any(hmac.compare_digest("v1," + expected, sig) for sig in headers["webhook-signature"].split())
```

Answer `2xx` quickly and do the work afterwards; remember the `webhook-id`s you have handled.

## Versioning

- `/api/v1` changes only in ways that keep existing callers working: new endpoints, new optional parameters and new
  fields in answers. Ignore fields you do not know. A change that would break callers gets a new version,
  `/api/v2`, announced in the changelog.
- Deprecated members and parameters (`after`, `nextAfter`, and `code` and `errors` of errors) keep working
  within `/api/v1` and are marked `deprecated` in the OpenAPI document; they are removed at the earliest in `/api/v2`.
- Event types end in `.v1`. New fields may appear in `data`; a breaking change gets a new type (`.v2`).
