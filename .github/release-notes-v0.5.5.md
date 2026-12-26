Equipment Checkout 0.5.5 brings the example data of JSP-IT Business Suite in step with the other apps. If you do not use the example data, you do not need this version.

## Changed

- The example data that JSP-IT Business Suite adds is now about one example company in every app, with the same people, rooms and customers.

## Upgrading

Replace the image or the package and restart. No new settings and no database changes. JSP-IT Business Suite uses the image tag `:0.5`, so `docker compose pull && docker compose up -d` there brings this version.

Use `ghcr.io/jsp-it/equipment-checkout:0.5.5` (or `:0.5`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
