-- The overview lists the latest checkouts and returns by the time they happened, not by when they were recorded.
CREATE INDEX audit_action_at ON audit_events (action, at, id);
