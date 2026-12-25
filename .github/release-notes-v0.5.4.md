Equipment Checkout 0.5.4 fixes a security problem in the sign-in. Updating is recommended for everyone whose installation others can reach.

## Security

- A sign-in link whose return address had a tab after the first slash could send the person to another site after a genuine sign-in, because browsers leave the tab out of an address. Return addresses with control characters now lead to the start page. The link gave no access to the application or its data.

## Changed

- golang.org/x/crypto 0.62.0.

## Upgrading

Replace the image or the package and restart. No new settings and no database changes. JSP-IT Business Suite uses the image tag `:0.5`, so `docker compose pull && docker compose up -d` there brings this version.

Use `ghcr.io/jsp-it/equipment-checkout:0.5.4` (or `:0.5`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
