package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// APIToken lets another system use the versioned API.
type APIToken struct {
	ID         string
	Name       string
	Access     string // "read" or "write"
	CreatedBy  string
	CreatedAt  time.Time
	LastUsedAt time.Time
	Revoked    bool
}

// API token access levels.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// TokenPrefix starts every API token, so that a leaked token is easy to recognise.
const TokenPrefix = "eqc_"

// CreateAPIToken makes a token and returns it with its record. Only a hash of the token is stored: it is shown
// once.
func (s *Store) CreateAPIToken(ctx context.Context, name, access string, a Actor) (string, APIToken, error) {
	secret, err := randomToken()
	if err != nil {
		return "", APIToken{}, err
	}
	token := TokenPrefix + secret
	t := APIToken{ID: NewID(), Name: strings.TrimSpace(name), Access: access, CreatedBy: a.Name, CreatedAt: s.Now().UTC().Truncate(time.Second)}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		if _, err := tx.ExecContext(ctx, "INSERT INTO api_tokens (id, name, token_hash, access, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			t.ID, t.Name, HashToken(token), access, a.userID(), now); err != nil {
			return err
		}
		return audit(ctx, tx, now, a, AuditTokenChanged, t.ID, "created, "+access, false)
	})
	return token, t, err
}

// APITokens lists the tokens, the newest first.
func (s *Store) APITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.name, t.access, COALESCE(u.name, ''), t.created_at, COALESCE(t.last_used_at, ''),
		t.revoked_at IS NOT NULL FROM api_tokens t LEFT JOIN users u ON u.id = t.created_by ORDER BY t.revoked_at IS NOT NULL, t.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		var created, used string
		if err := rows.Scan(&t.ID, &t.Name, &t.Access, &t.CreatedBy, &created, &used, &t.Revoked); err != nil {
			return nil, err
		}
		t.CreatedAt, _ = time.Parse(time.RFC3339, created)
		t.LastUsedAt, _ = time.Parse(time.RFC3339, used)
		out = append(out, t)
	}
	return out, rows.Err()
}

// APITokenBySecret returns the active token for a presented token, and records its use (at most once a minute).
func (s *Store) APITokenBySecret(ctx context.Context, token string) (APIToken, error) {
	var t APIToken
	var used string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, access, COALESCE(last_used_at, '') FROM api_tokens
		WHERE token_hash = ? AND revoked_at IS NULL`, HashToken(token)).Scan(&t.ID, &t.Name, &t.Access, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.LastUsedAt, _ = time.Parse(time.RFC3339, used)
	if s.Now().Sub(t.LastUsedAt) > time.Minute {
		s.db.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", s.nowText(), t.ID)
	}
	return t, nil
}

// RevokeAPIToken turns a token off for good.
func (s *Store) RevokeAPIToken(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		res, err := tx.ExecContext(ctx, "UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL", now, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, now, a, AuditTokenChanged, id, "revoked", false)
	})
}

// IdempotentResponse is the stored answer to an API write with an Idempotency-Key.
type IdempotentResponse struct {
	RequestHash string
	Status      int
	Body        []byte
	ETag        string // the ETag header of the answer, or ""
}

// IdempotencyTTL is how long answers are kept for retries.
const IdempotencyTTL = 24 * time.Hour

// IdempotentResult returns the stored answer of principal's earlier request with key, if there is one younger than
// IdempotencyTTL.
func (s *Store) IdempotentResult(ctx context.Context, principal, key string) (IdempotentResponse, bool, error) {
	var r IdempotentResponse
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT request_hash, status, body, etag FROM idempotency_keys WHERE principal = ? AND key = ? AND created_at >= ?`,
		principal, key, s.Now().UTC().Add(-IdempotencyTTL).Format(time.RFC3339)).Scan(&r.RequestHash, &r.Status, &body, &r.ETag)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	r.Body = []byte(body)
	return r, err == nil, err
}

// SaveIdempotentResult stores the answer of a request with an Idempotency-Key, replacing an expired one.
func (s *Store) SaveIdempotentResult(ctx context.Context, principal, key string, r IdempotentResponse) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO idempotency_keys (principal, key, request_hash, status, body, etag, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (principal, key) DO UPDATE SET request_hash = excluded.request_hash, status = excluded.status, body = excluded.body,
		etag = excluded.etag, created_at = excluded.created_at`, principal, key, r.RequestHash, r.Status, string(r.Body), r.ETag, s.nowText())
	return err
}

// PruneIdempotency removes answers older than IdempotencyTTL.
func (s *Store) PruneIdempotency(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE created_at < ?", s.Now().UTC().Add(-IdempotencyTTL).Format(time.RFC3339))
	return err
}
