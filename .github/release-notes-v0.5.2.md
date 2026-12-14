Equipment Checkout 0.5.2 fixes the order of the overview's latest checkouts and returns, and the example data that JSP-IT Business Suite adds.

## Fixed

- **Latest checkouts and returns:** the overview's list is in the order the checkouts and returns happened, the latest first (the return time for a return, the checkout time for a checkout). It was in the order they were recorded, so a return could come after an earlier checkout.
- **Suite example data:** `POST /api/suite/demo` has the same records in English and Finnish. It used the register's default categories only when they were in the language of the example data, and otherwise added five categories of its own in the other language (49 records instead of 44 on a Finnish register with English example data). It now uses the default categories in either language as they are and adds a category only when neither name exists. Removing the example data still removes only what it added, never the organisation's own categories or items.

## Changed

- The README screenshots now also come in Finnish (`docs/screenshots/fi/`).

## Upgrading

No settings or database changes. Replace the binary or the image and restart.

Use `ghcr.io/jsp-it/equipment-checkout:0.5.2` (or `:0.5`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
