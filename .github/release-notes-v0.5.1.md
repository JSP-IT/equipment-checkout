Equipment Checkout 0.5.1 fixes the layout of the overview. No other changes.

## Fixed

- **Overview tables:** in Finnish on a screen about 1280 pixels wide, the "Erääntyy tänään ja pian" (due today and soon) table ran about 20 pixels past the right edge of the page. The overdue and due-soon tables now have tighter cells and go one below the other on screens narrower than 1200 pixels, a long state badge such as "Erääntyy tänään" wraps inside its cell, and a table wider than its column on any page scrolls in its own box instead of widening the page.

## Upgrading

No settings or database changes. Replace the binary or the image and restart.

Use `ghcr.io/jsp-it/equipment-checkout:0.5.1` (or `:0.5`). Check the downloads with `sha256sum -c SHA256SUMS --ignore-missing`.
