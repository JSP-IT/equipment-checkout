Equipment Checkout 0.6.0 fits Business Suite 0.19.0: one language and one sign-out in the whole suite, the same link back in every header, and a more complete **Today** on the dashboard. Without the suite the app works as before, and it can also be isolated from all networks.

## Security

- Signing out of Business Suite or another of its apps now also signs you out here, and an open page leads to the sign-in. Before, the register stayed signed in for up to 7 days, also for the next person at a shared computer. The provider must have the back-channel logout URL, which the suite sets. Sessions from before the update end as before.

## Added

- **Isolated mode.** `ISOLATED_MODE=true` stops every connection from the register to other servers: no emails, webhooks, single sign-on or suite features, whatever the other settings say. Administrators see it on every page and in *Settings*. Lending and the register's own API work as usual, and nothing piles up to be sent later. If nobody has a password yet, `ADMIN_EMAIL` and `ADMIN_PASSWORD` give an administrator one at the start.
- The example problem report of Business Suite can now lead to its handover in Handover Log, when the suite gives the link.
- The README tells in which operating modes the register works, and what it exchanges with each JSP-IT application, also how the items and counts move between the register and Stock Counter.
- **Only my tasks** in the suite dashboard's Today shows the loans you recorded and those lent to you.

## Changed

- The overdue number on the suite dashboard now also counts inspections and calibrations whose day has passed, and the number due today also counts the inspections, calibrations and warranty ends of the day. They were in the dashboard's Today but not in the numbers.
- The suite dashboard's Today marks late loans, inspections and calibrations as late, and no longer shows a warranty that has ended as overdue.
- On narrow screens the menu opens from a **Menu** button, and no page scrolls sideways. The link back to the suite is always first in the header and says **Business Suite**, also on a phone. Every page calls the suite so.
- In Finnish, the other apps of Business Suite are called by their Finnish names everywhere, as this one is *Lainausrekisteri*. Earlier the names were partly in English.

## Fixed

- The register now follows the language chosen in Business Suite: it opens in that language, and a page opened from another app, a bookmark or an email changes to it, unless you have already typed something on it. A language chosen in the register under *Account* is now used in the whole suite.

## Upgrading

Take a backup first, as before every update. Then pull the new image and restart the container, or replace the application. The database is updated by itself at the start. `ISOLATED_MODE` is a new, optional setting; without it nothing changes.

Business Suite 0.19.0 uses this version. Update there the whole suite and run its `upgrade.sh`, which makes signing out reach every app; an older suite stays with version 0.5.

Use `ghcr.io/jsp-it/equipment-checkout:0.6.0` (or `:0.6`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
