Equipment Checkout 0.3.0 adds inspection, calibration and warranty dates to items, and problem reports: an item can be reported broken or missing, on its page or from a handover in Handover Log. The register works on its own as before; the links to the other apps of JSP-IT Business Suite stay optional.

## Added

- **Inspection, calibration and warranty dates** on items, all optional. The item's page marks them overdue, ended or coming up, and the overview lists the dates that have passed or come within 30 days. They are in the CSV export and import, the suite export and import, and the API and the equipment events (`inspectionDue`, `calibrationDue`, `warrantyEnds`).
- **The dates in the suite's calendar.** With single sign-on, the suite agenda and the dashboard's "Today" list show the dates of the items that are not retired, linked to the item. They are not copied to Document Expiry Tracker, so the suite shows each date once.
- **Problem reports.** Anyone who lends can report an item broken or missing, with a note, and take it out of use with the report. An administrator marks the report resolved and puts the item back in use. Reports are in the item's audit trail.
- **Equipment endpoints for the suite's other apps:** `GET /api/suite/equipment` finds items, and `POST /api/suite/equipment/{id}/problems` reports a problem with one, with a link back to where it was noted. Handover Log 0.2.0 uses them. They take only a person's single sign-on access token, follow the interoperability standard's errors, and take an `Idempotency-Key` that the item remembers too, so a retried report is never made twice.
- The demo data has the new dates and two problem reports from Handover Log.

## Upgrading

The database is updated automatically on start; take a backup first. The API and the events gain optional fields only (OpenAPI 1.2.0); existing clients and webhook receivers keep working.

Use `ghcr.io/jsp-it/equipment-checkout:0.3.0` (or `:0.3`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
