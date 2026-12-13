-- Version 0.5.0: inventory counts, such as a count made with Stock Counter by scanning the items' QR labels.

-- An inventory count: who counted, when and where, and the codes scanned that matched no item. A count is recorded
-- once: a retry with the same Idempotency-Key from the same caller (an API token or a person) returns it again.
CREATE TABLE inventory_counts (
    id              TEXT    PRIMARY KEY,
    counted_at      TEXT    NOT NULL,
    counter         TEXT    NOT NULL DEFAULT '',
    location        TEXT    NOT NULL DEFAULT '', -- the location the count covered; '' for all
    note            TEXT    NOT NULL DEFAULT '',
    source_app      TEXT    NOT NULL DEFAULT '', -- the app the count was made with, such as stock-counter
    unknown_codes   TEXT    NOT NULL DEFAULT '[]', -- a JSON array of the scanned codes that matched no item
    created_at      TEXT    NOT NULL,
    created_by      INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_actor   TEXT    NOT NULL DEFAULT '',
    caller_key      TEXT    NOT NULL DEFAULT '', -- token:<id> or user:<id>, the scope of the idempotency key
    idempotency_key TEXT    NOT NULL DEFAULT '',
    demo            INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX inventory_counts_time ON inventory_counts (counted_at);
CREATE UNIQUE INDEX inventory_counts_key ON inventory_counts (caller_key, idempotency_key) WHERE idempotency_key != '';

-- The result of each item in a count. The asset tag and the name are kept as they were, so that the count reads
-- the same after the item is changed or deleted.
CREATE TABLE inventory_count_items (
    count_id     TEXT    NOT NULL REFERENCES inventory_counts (id) ON DELETE CASCADE,
    equipment_id TEXT    NOT NULL,
    asset_tag    TEXT    NOT NULL,
    name         TEXT    NOT NULL,
    result       TEXT    NOT NULL CHECK (result IN ('found', 'missing', 'on_loan')),
    marked       INTEGER NOT NULL DEFAULT 0, -- the count marked the item missing (a missing report was made)
    PRIMARY KEY (count_id, equipment_id)
);
CREATE INDEX inventory_count_items_item ON inventory_count_items (equipment_id);

-- A missing report made by an inventory count links to it.
ALTER TABLE equipment_problems ADD COLUMN count_id TEXT REFERENCES inventory_counts (id) ON DELETE SET NULL;
