-- The provider's session (the sid of the ID token) that a single sign-on session came from, so that signing out in
-- another app of the suite can end it. '' for password sessions and for sessions from before this version, which last at
-- most as long as they would have.
ALTER TABLE sessions ADD COLUMN oidc_sid TEXT NOT NULL DEFAULT '';
CREATE INDEX sessions_oidc_sid ON sessions (oidc_sid) WHERE oidc_sid != '';
