# API and webhook events

Equipment Checkout has a versioned API under `/api/v1` and optional outgoing webhook events, so that other systems,
such as an inventory or a resource booking app, can read the equipment and its availability, lend and return items,
and hear about changes. Neither is needed to use the register, and the register needs no other system to work.

- The API is described in [OpenAPI 3.1](../api/openapi.json), served by every installation at
  `GET /api/v1/openapi.json` (no token needed).
- The events are [CloudEvents 1.0](https://github.com/cloudevents/spec/blob/v1.0.2/cloudevents/spec.md) JSON documents
  delivered as [Standard Webhooks](https://www.standardwebhooks.com/). Their JSON schemas are in
  [docs/events](events/).
- The JSP-IT Business Suite endpoints (`/api/suite/...`) are a separate contract for the suite's dashboard; see the
  [README](../README.md#single-sign-on-and-jsp-it-business-suite).

The tests check every route against the OpenAPI document and every event against its schema. No integration with a
particular inventory or booking product has been built or tested; the API and the events are the documented,
tested way for such a system to connect.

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
  sign-in, and their changes are recorded under their name.

| Access | Read token | Person with the `user` role | Write token, person with the `admin` role |
| --- | --- | --- | --- |
| Read equipment, categories, availability and loans | ✓ | ✓ | ✓ |
| Read and add borrowers; check out, return and extend loans | | ✓ | ✓ |
| Add, change and delete equipment | | | ✓ |

A token without the needed access gets `403 forbidden`. The API is not affected by `AUTH_LOCAL_LOGIN`.

## Conventions

- **Stable IDs.** Every record has a UUID (`3fa2…`) that never changes, also across a move to another JSP-IT Business
  Suite installation. The asset tag on the label is unique too, and can be changed.
- **References to other systems.** Equipment and loans have an `externalRef` (up to 200 characters): put your
  inventory ID on the item, or your booking ID on the loan, and filter by it (`?externalRef=`).
- **Dates and times.** Dates (`dueDate`) are `YYYY-MM-DD` in the register's time zone (`TZ`); times are UTC in
  RFC 3339 (`2026-12-09T08:15:00Z`).
- **Lists** are paged in ID order: `limit` (1–500, default 100) and `after`, the `nextAfter` of the previous page.
  `nextAfter` is `null` on the last page.
- **Bodies** are JSON, at most 256 KiB. Unknown fields are refused (`400 invalid_json`), so that a misspelt field is
  not silently ignored.
- **Optimistic locking.** An item has a `version`. `PATCH` with `If-Match: "3"` (or `"version": 3` in the body) is
  refused with `412 version_mismatch` when someone changed the item after version 3. Without it, the last change wins.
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
`booking-4711-checkout`). The first answer to a key is stored for 24 hours, per token or person:

- a retry with the same key and the same request gets the stored answer again, with `Idempotent-Replayed: true`,
  and nothing is done twice;
- the same key with a different method, path or body is refused with `422 idempotency_key_reused`;
- a retry sent while the first request is still running waits for its answer;
- server errors (`5xx`) are not stored, so they can be retried.

Use a key for every checkout and borrower that a retry could otherwise create twice.

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a
stable `code`:

```json
{
  "type": "about:blank",
  "title": "Conflict",
  "status": 409,
  "detail": "the item is on loan",
  "code": "not_available"
}
```

| Status | `code` |
| --- | --- |
| 400 | `invalid_json`, `invalid_parameter`, `invalid_idempotency_key` |
| 401 | `unauthorized` (with `WWW-Authenticate: Bearer`) |
| 403 | `forbidden` |
| 404 | `not_found` |
| 409 | `not_available`, `not_lendable`, `already_returned`, `has_loans`, `asset_tag_taken`, `reference_taken` |
| 412 | `version_mismatch` |
| 413 | `too_large` |
| 422 | `validation_failed` (with `errors` by field, in English), `borrower_inactive`, `idempotency_key_reused` |
| 503 | `sso_unavailable`: a single sign-on token could not be checked because the provider did not answer |

## Webhook events

Webhooks are off until an administrator adds an endpoint under *Settings → Webhooks*: an `https://` address (or
`http://` to `localhost` for testing), a description and the event types it wants (all by default). The signing
secret (`whsec_…`) is shown once; it can be replaced later, and an endpoint can be turned off or deleted. *Send a
test event* sends a `webhook.test` event to that endpoint only.

| Type | When | `subject` | `data` | Schema |
| --- | --- | --- | --- | --- |
| `fi.jsp-it.equipment-checkout.equipment.created.v1` | An item was added (in the app, through the API or by a CSV import). | item ID | the item | [schema](events/equipment.created.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.equipment.updated.v1` | An item was changed. | item ID | the item after the change | [schema](events/equipment.updated.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.equipment.deleted.v1` | An item without loans was deleted. | item ID | `{id, assetTag}` | [schema](events/equipment.deleted.v1.schema.json) |
| `fi.jsp-it.equipment-checkout.loan.checked_out.v1` | An item was checked out. | loan ID | the loan | [schema](events/loan.checked_out.v1.schema.json) |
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
for every endpoint that gets the event.

### Delivery

- Each event is sent as a `POST` with the [Standard Webhooks](https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md)
  headers `webhook-id`, `webhook-timestamp` (Unix seconds) and `webhook-signature` (`v1,` and the base64
  HMAC-SHA256 of `<webhook-id>.<webhook-timestamp>.<body>`, keyed with the base64-decoded part of the secret after
  `whsec_`).
- `webhook-id` identifies the delivery of one event to one endpoint, and is the same on every retry, so a receiver
  can drop duplicates.
- Any `2xx` answer is success. `5xx`, `408`, `429`, a timeout (10 seconds) or a network error is retried after
  about 30 s, 2 min, 10 min, 30 min, 1 h, 2 h, 4 h, 8 h and 8 h (each ±20 %), for about a day in all. Other `4xx`
  answers are not retried. `410 Gone` turns the endpoint off.
- Redirects are not followed. Retries can change the order in which events arrive: use `time` and the record's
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
- Event types end in `.v1`. New fields may appear in `data`; a breaking change gets a new type (`.v2`).
