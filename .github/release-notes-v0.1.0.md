First release of Equipment Checkout (Lainausrekisteri in Finnish), a self-hosted register for lending equipment free of charge in small businesses, schools and associations: laptops, cameras, tools, event gear and sports equipment. It records who has what and until when, shows what is available, overdue or due today, and reminds borrowers and staff by email. Finnish and English.

## Highlights

- **Equipment register** with stable IDs and asset tags, categories with their own loan periods, condition and status (in use, in maintenance, retired), and printable **QR-code labels**.
- **Checkout and return** from the item's page or by scanning its label, with suggested due dates, return condition and extensions. **No double checkout**: a transaction and a unique index allow one open loan per item, also under simultaneous requests.
- **Availability overview** and **overdue views**: available, out, overdue, due today and due soon at a glance.
- **Borrowers with minimal personal data**: only a name is required; borrowers with a history can be anonymised while the lending history stays.
- **Lending history and audit trail** of every change.
- **Configurable email reminders** before and after the due date, sent once per step and recipient, over your own SMTP server.
- **CSV export and import** that work with Excel in Finnish and English, with an import preview.
- **Versioned API** (`/api/v1`, OpenAPI 3.1) with read and write API tokens and `Idempotency-Key`, and optional **webhook events** in CloudEvents 1.0 format with Standard Webhooks signatures, for inventory and resource booking systems. Neither is required to use the register.
- **Optional single sign-on** (OpenID Connect) and the JSP-IT Business Suite integration; local accounts by default.
- **Secure by default**: administrator and standard user roles, Argon2id passwords, sign-in throttling, CSRF protection, strict Content Security Policy, logs without personal data. No external services or telemetry.
- **Easy to run**: one small binary or a distroless Docker image with an embedded SQLite database, health check, migrations and an online backup command. Light and dark theme.

Equipment Checkout is for free lending. It does not handle rental fees, payments or asset accounting.

## Getting started

```bash
git clone https://github.com/JSP-IT/equipment-checkout.git
cd equipment-checkout
# Set ADMIN_EMAIL and ADMIN_PASSWORD in compose.yaml, then:
docker compose up -d
```

Open http://localhost:8080 and sign in. Add `DEMO_DATA=true` to try it with example equipment and loans. See the [README](https://github.com/JSP-IT/equipment-checkout#readme) for reminders, the API, webhooks, backups and running without Docker.

## Downloads

`equipment-checkout-v0.1.0-<os>-<arch>` archives for Linux (x64, Arm64), Windows (x64) and macOS (Apple silicon) contain a single binary with no dependencies, plus the README, licence and third-party licences. Check them against `SHA256SUMS`. The container image is `ghcr.io/jsp-it/equipment-checkout:0.1.0`.

See the [changelog](https://github.com/JSP-IT/equipment-checkout/blob/main/CHANGELOG.md) for details.
