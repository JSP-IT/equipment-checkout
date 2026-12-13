Equipment Checkout 0.5.0 takes inventory counts: Stock Counter counts the items by scanning their QR labels and sends the result back, and the items that were not found are marked missing until they turn up. The register works on its own as before; Stock Counter and the other apps of JSP-IT Business Suite stay optional.

## Added

- **Inventory counts in the API.** `GET /api/v1/inventory/items` lists the items to count with the codes in their labels, their location and whether they are on loan or marked missing. `POST /api/v1/inventory/counts` records a count: the items found, missing and on loan, and the scanned codes that matched no item. `GET /api/v1/inventory/counts/{id}` returns a count. A count sent again with the same `Idempotency-Key` is recorded once, also after the stored answer has expired.
- **Stock Counter 0.2.0** uses them: it signs in to the suite with the person's own account, downloads the list, counts offline and sends the result. An API token with write access works too, without single sign-on.
- **Missing items.** An item that a count did not find is marked missing, unless it is on loan by now, retired or marked missing already. The mark goes away by itself when the item is found in a count, returned or checked out, or when an administrator resolves the report.
- **Missing items in sight**: a badge in the list and on the item's page, a filter "Only items marked missing", a section on the overview, a figure in the register's summary on the suite dashboard and, for administrators, a notification in the suite's bell.
- **Inventory count pages** (`/inventory`, linked from the equipment list): the counts with their totals, and each count with the items missing, on loan and found and the unknown codes. Counts are in the audit log.
- The demo data has an inventory count from Stock Counter, and the suite export and import keep the counts and their links to the missing reports.

## Changed

- The register's summary on the suite dashboard shows the items marked missing in place of the items on loan: the summary has room for four figures, and missing items need someone to act.

## Upgrading

The database is updated automatically on start; take a backup first. The API gains new endpoints only (OpenAPI 1.3.0); existing clients and webhook receivers keep working. For Stock Counter with single sign-on, the suite adds the public client `stock-counter` with the register in its token audience: upgrade the suite to the version that has it, or add the client as the suite's integration guide tells.

Use `ghcr.io/jsp-it/equipment-checkout:0.5.0` (or `:0.5`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
