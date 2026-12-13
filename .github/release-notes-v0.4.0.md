Equipment Checkout 0.4.0 joins the notifications of JSP-IT Business Suite: the register tells the suite's bell what each person should know, and its own pages show the suite's bell and the administrators' messages. The register works on its own as before; the links to the suite stay optional.

## Added

- **Notifications for the suite's bell** `GET /api/suite/notifications`: what the person should know, newest first, from the data the register already has. The person's loans that are due within two days and those that are late, a loan being the person's when they recorded its checkout or when its borrower has their email address. For administrators also inspections, calibrations and warranty ends within 30 days, and inspections and calibrations that have passed, with the same ids as in the suite's calendar.
- **Personal and in two languages**: Finnish and English, at most 100 items, `since` by default 30 days back, and the care dates only for administrators.
- **The suite's bell in the register**: next to the link back to the suite, a bell with the number of unread notifications that opens the suite's notification panel. A screen reader hears the number in words, and a new notification is announced while the page is open.
- **The administrators' messages** as notices under the top bar, with the severity in words, "Read more" and "Dismiss". A dismissal goes to the suite, so the message goes away in every app.
- **Never in the way**: the bell and the messages load after the page, wait at most 3 seconds and stay away when the suite's dashboard is down, slow or refuses. Without single sign-on or `SUITE_URL` nothing changes.
- **Tokens stay on the server**: the person's tokens from single sign-on are kept in the register's memory only, refreshed when they are about to expire and forgotten at sign-out. The register asks the dashboard at most once a minute per session, and the bell's refreshes do not keep an idle session alive.

## Upgrading

No database migration. In the suite, set `SUITE_INTERNAL_URL` when the register reaches the dashboard at another address than the browser, for example `http://portal:8080` inside the suite's Compose network; without it the register uses `SUITE_URL`. People who are signed in when you upgrade see the bell after their next single sign-on. The API and the webhook events do not change.

Use `ghcr.io/jsp-it/equipment-checkout:0.4.0` (or `:0.4`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
