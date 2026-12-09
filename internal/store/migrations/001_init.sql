-- People who sign in. Borrowers are separate records (see below): they do not sign in.
CREATE TABLE users (
    id            INTEGER PRIMARY KEY,
    email         TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    name          TEXT    NOT NULL,
    password_hash TEXT    NOT NULL,
    role          TEXT    NOT NULL CHECK (role IN ('admin', 'user')),
    language      TEXT    NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'fi')),
    active        INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL,
    last_login_at TEXT,
    oidc_subject  TEXT,   -- the single sign-on subject of a linked user
    demo          INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX users_oidc_subject ON users (oidc_subject) WHERE oidc_subject IS NOT NULL;

-- Only a hash of the session token is stored, so a copy of the database does not give access.
CREATE TABLE sessions (
    token_hash   TEXT    PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    csrf_token   TEXT    NOT NULL,
    created_at   TEXT    NOT NULL,
    last_seen_at TEXT    NOT NULL,
    id_token     TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions (user_id);

-- Records of the register have random UUIDs that never change, so that links, labels and other systems can
-- refer to them.
CREATE TABLE categories (
    id          TEXT    PRIMARY KEY,
    name        TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    description TEXT    NOT NULL DEFAULT '',
    loan_days   INTEGER CHECK (loan_days IS NULL OR loan_days BETWEEN 1 AND 365), -- NULL: the default loan period
    demo        INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE equipment (
    id            TEXT    PRIMARY KEY,
    asset_tag     TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    name          TEXT    NOT NULL,
    category_id   TEXT    REFERENCES categories (id) ON DELETE SET NULL,
    description   TEXT    NOT NULL DEFAULT '',
    serial_number TEXT    NOT NULL DEFAULT '',
    location      TEXT    NOT NULL DEFAULT '',
    condition     TEXT    NOT NULL DEFAULT 'good' CHECK (condition IN ('new', 'good', 'fair', 'poor', 'damaged')),
    status        TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'maintenance', 'retired')),
    notes         TEXT    NOT NULL DEFAULT '',
    external_ref  TEXT    NOT NULL DEFAULT '', -- the item's id in another system, such as an inventory app
    version       INTEGER NOT NULL DEFAULT 1,  -- for edits that must not overwrite each other
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL,
    created_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    updated_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    demo          INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX equipment_category ON equipment (category_id);

-- Borrowers hold as little personal data as possible: a name, an optional reference (a member, student or
-- employee number), an optional group and an optional email address for reminders.
CREATE TABLE borrowers (
    id            TEXT    PRIMARY KEY,
    name          TEXT    NOT NULL,
    reference     TEXT    NOT NULL DEFAULT '',
    grp           TEXT    NOT NULL DEFAULT '',
    email         TEXT    NOT NULL DEFAULT '',
    notes         TEXT    NOT NULL DEFAULT '',
    active        INTEGER NOT NULL DEFAULT 1,
    anonymized_at TEXT,
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL,
    demo          INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX borrowers_reference ON borrowers (reference COLLATE NOCASE) WHERE reference != '';

CREATE TABLE loans (
    id               TEXT    PRIMARY KEY,
    equipment_id     TEXT    NOT NULL REFERENCES equipment (id) ON DELETE RESTRICT,
    borrower_id      TEXT    NOT NULL REFERENCES borrowers (id) ON DELETE RESTRICT,
    checked_out_at   TEXT    NOT NULL,
    due_date         TEXT    NOT NULL,
    returned_at      TEXT,
    checkout_note    TEXT    NOT NULL DEFAULT '',
    return_note      TEXT    NOT NULL DEFAULT '',
    return_condition TEXT    CHECK (return_condition IS NULL OR return_condition IN ('new', 'good', 'fair', 'poor', 'damaged')),
    checked_out_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    returned_by      INTEGER REFERENCES users (id) ON DELETE SET NULL,
    checkout_actor   TEXT    NOT NULL DEFAULT '', -- who checked it out, as text (a user's name or an API token's)
    return_actor     TEXT    NOT NULL DEFAULT '',
    external_ref     TEXT    NOT NULL DEFAULT '', -- for example the booking in a resource booking app
    overdue_notified TEXT,                        -- the due date for which the overdue event was sent
    demo             INTEGER NOT NULL DEFAULT 0
);
-- At most one open loan per item. This is what makes a double checkout impossible, also between processes.
CREATE UNIQUE INDEX loans_one_open ON loans (equipment_id) WHERE returned_at IS NULL;
CREATE INDEX loans_equipment ON loans (equipment_id, checked_out_at);
CREATE INDEX loans_borrower ON loans (borrower_id, checked_out_at);
CREATE INDEX loans_open_due ON loans (due_date) WHERE returned_at IS NULL;

-- The audit trail: who did what and when. Entries are only added. Details name the changed fields, never the
-- personal data in them.
CREATE TABLE audit_events (
    id        INTEGER PRIMARY KEY,
    at        TEXT    NOT NULL,
    user_id   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    actor     TEXT    NOT NULL,
    action    TEXT    NOT NULL,
    entity    TEXT    NOT NULL,
    entity_id TEXT    NOT NULL,
    details   TEXT    NOT NULL DEFAULT '',
    demo      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX audit_entity ON audit_events (entity, entity_id, id);

-- One row per reminder and recipient. The unique key makes sure a reminder is delivered once per due date.
CREATE TABLE reminder_deliveries (
    id         INTEGER PRIMARY KEY,
    loan_id    TEXT    NOT NULL REFERENCES loans (id) ON DELETE CASCADE,
    due_date   TEXT    NOT NULL,
    step       INTEGER NOT NULL, -- days before the due date; negative after it
    recipient  TEXT    NOT NULL COLLATE NOCASE,
    status     TEXT    NOT NULL CHECK (status IN ('pending', 'sent', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    last_error TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL,
    UNIQUE (loan_id, due_date, step, recipient)
);

-- Outgoing webhooks. The secret signs the deliveries; it is shown once when it is made.
CREATE TABLE webhook_endpoints (
    id          TEXT    PRIMARY KEY,
    url         TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    secret      TEXT    NOT NULL,
    events      TEXT    NOT NULL DEFAULT '', -- event types, separated by spaces; empty: all
    active      INTEGER NOT NULL DEFAULT 1,
    disabled_reason TEXT NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL,
    updated_at  TEXT    NOT NULL
);

-- One row per event and endpoint. The id is the webhook-id header, the same on every attempt.
CREATE TABLE webhook_deliveries (
    id               TEXT    PRIMARY KEY,
    endpoint_id      TEXT    NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    event_id         TEXT    NOT NULL,
    event_type       TEXT    NOT NULL,
    subject          TEXT    NOT NULL,
    payload          TEXT    NOT NULL,
    status           TEXT    NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed')),
    attempts         INTEGER NOT NULL DEFAULT 0,
    next_attempt_at  TEXT,
    last_status_code INTEGER NOT NULL DEFAULT 0,
    last_error       TEXT    NOT NULL DEFAULT '',
    created_at       TEXT    NOT NULL,
    updated_at       TEXT    NOT NULL
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX webhook_deliveries_endpoint ON webhook_deliveries (endpoint_id, created_at);

-- API tokens for other systems. Only a hash is stored; the token is shown once.
CREATE TABLE api_tokens (
    id           TEXT    PRIMARY KEY,
    name         TEXT    NOT NULL,
    token_hash   TEXT    NOT NULL UNIQUE,
    access       TEXT    NOT NULL CHECK (access IN ('read', 'write')),
    created_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at   TEXT    NOT NULL,
    last_used_at TEXT,
    revoked_at   TEXT
);

-- Answers to API writes sent with an Idempotency-Key, kept for 24 hours so that a retry gets the same answer.
CREATE TABLE idempotency_keys (
    principal    TEXT    NOT NULL,
    key          TEXT    NOT NULL,
    request_hash TEXT    NOT NULL,
    status       INTEGER NOT NULL,
    body         TEXT    NOT NULL,
    created_at   TEXT    NOT NULL,
    PRIMARY KEY (principal, key)
);

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
