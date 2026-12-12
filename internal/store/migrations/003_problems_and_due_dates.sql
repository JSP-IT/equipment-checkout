-- Version 0.3.0: the dates of inspections, calibrations and warranties, and problem reports.

-- The next inspection, the next calibration and the end of the warranty (YYYY-MM-DD), or NULL. They appear on the
-- dashboard and in the suite's agenda.
ALTER TABLE equipment ADD COLUMN inspection_due TEXT;
ALTER TABLE equipment ADD COLUMN calibration_due TEXT;
ALTER TABLE equipment ADD COLUMN warranty_ends TEXT;

-- A problem reported with an item: broken or missing, on the item's page or from another app (such as a handover
-- in Handover Log, which is then the source). A report may have taken the item out of use.
CREATE TABLE equipment_problems (
    id              TEXT    PRIMARY KEY,
    equipment_id    TEXT    NOT NULL REFERENCES equipment (id) ON DELETE CASCADE,
    kind            TEXT    NOT NULL CHECK (kind IN ('broken', 'missing')),
    note            TEXT    NOT NULL DEFAULT '',
    maintenance     INTEGER NOT NULL DEFAULT 0, -- the report took the item out of use
    source_app      TEXT    NOT NULL DEFAULT '',
    source_title    TEXT    NOT NULL DEFAULT '',
    source_url      TEXT    NOT NULL DEFAULT '',
    idempotency_key TEXT    NOT NULL DEFAULT '', -- the Idempotency-Key of the report: one report per key and item
    reported_at     TEXT    NOT NULL,
    reported_by     INTEGER REFERENCES users (id) ON DELETE SET NULL,
    reported_actor  TEXT    NOT NULL DEFAULT '',
    resolved_at     TEXT,
    resolved_by     INTEGER REFERENCES users (id) ON DELETE SET NULL,
    resolved_actor  TEXT    NOT NULL DEFAULT '',
    demo            INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX equipment_problems_item ON equipment_problems (equipment_id, reported_at);
CREATE UNIQUE INDEX equipment_problems_key ON equipment_problems (equipment_id, idempotency_key) WHERE idempotency_key != '';
