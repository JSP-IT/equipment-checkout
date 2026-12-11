Equipment Checkout 0.1.1 is a security update. No other changes.

## Security

- **Go 1.27.5**: the register is built with the Go release that fixes six vulnerabilities in the Go standard library reaching its code, among them excessive memory use when parsing forms and uploads (GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051, GO-2026-7052). Updating is recommended for every installation.

## Upgrading

No settings or database changes. Replace the binary or the image and restart.

Use `ghcr.io/jsp-it/equipment-checkout:0.1.1` (or `:0.1`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
