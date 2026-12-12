Equipment Checkout 0.2.0 adopts the [JSP-IT application interoperability standard](https://github.com/JSP-IT-Solutions-Group/.github/blob/main/docs/interoperability/README.md) 1.0.0 for its API and webhook events, and hardens the webhooks. The register works on its own as before; the API and the webhooks stay optional.

## Security

- **Webhook addresses are checked at every connection**: endpoints must use `https`, and addresses on the server itself, link-local addresses such as the cloud metadata address, and other special-purpose addresses are always refused, private networks unless `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`. The check runs when an endpoint is saved and again against the resolved IP when each delivery connects. Redirects are not followed.
- **Webhook signing secrets are encrypted at rest** with a key file made at the first start (`webhook-secrets.key` next to the database). Existing secrets are encrypted automatically.

## Changed

- **Breaking, for an unreleased integration surface:** the checkout event type is now `fi.jsp-it.equipment-checkout.loan.checked-out.v1` (was `loan.checked_out.v1`). No consumer of the events has been built or tested yet; endpoints that had chosen the old type are moved to the new one automatically.
- Webhook events are stored in the same database transaction as the change they report, and `webhook-id` is the event's ID.
- API request fields the API does not know are ignored instead of refused.

## Added

- API errors carry a stable `error` code and a `message` in Finnish or English from `Accept-Language`; validation errors also carry `issues` by field.
- Cursor paging with `cursor` and `nextCursor`, and `ETag` with `If-Match` for items.
- An OpenAPI document with examples, linted in CI with the standard's ruleset; tests validate its examples, the API's answers, the errors and the events against the schemas, and the signatures against the standard's test vectors.

## Deprecated

- `after` and `nextAfter` (use `cursor` and `nextCursor`), and the `code` and `errors` members of API errors (use `error` and `issues`). They keep working within `/api/v1`.

## Upgrading

The database is updated automatically on start; take a backup first. From now on, back up `webhook-secrets.key` together with the database: without it, the webhook endpoints of a restored database cannot sign until their secrets are replaced. Webhook endpoints with an `http://` or a private-network address stop receiving events: change the address, or set `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true` for a receiver in your own network. Receivers of the checkout event should accept the new type.

Use `ghcr.io/jsp-it/equipment-checkout:0.2.0` (or `:0.2`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
