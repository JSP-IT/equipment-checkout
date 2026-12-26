package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// Role decides what a user may do.
type Role string

const (
	RoleAdmin Role = "admin" // everything: the equipment register, users, settings, imports and integrations
	RoleUser  Role = "user"  // lends and takes back equipment and keeps the borrower records
)

// Roles lists the roles from the most to the least powerful.
var Roles = []Role{RoleAdmin, RoleUser}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == RoleAdmin || r == RoleUser }

// User is a person who signs in.
type User struct {
	ID           int64
	Email        string
	Name         string
	Role         Role
	Language     string
	Active       bool
	PasswordHash string
	CreatedAt    time.Time
	LastLoginAt  time.Time
	OIDCSubject  string // the single sign-on subject of a linked user, or ""
}

// SingleSignOn tells whether the user is linked to a single sign-on account.
func (u User) SingleSignOn() bool { return u.OIDCSubject != "" }

// HasPassword tells whether the user can sign in with a password. Users created by single sign-on cannot.
func (u User) HasPassword() bool { return u.PasswordHash != "" }

// ErrEmailTaken is returned when another user has the email address.
var ErrEmailTaken = errors.New("email address already in use")

// ErrLastAdmin is returned when a change would leave no active administrator.
var ErrLastAdmin = errors.New("there must be at least one active administrator")

const userColumns = "id, email, name, role, language, active, password_hash, created_at, last_login_at, oidc_subject"

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var created, last, subject sql.NullString
	err := row.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Language, &u.Active, &u.PasswordHash, &created, &last, &subject)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	u.CreatedAt, u.LastLoginAt, u.OIDCSubject = parseTime(created), parseTime(last), subject.String
	return u, err
}

// CreateUser adds a user. The password hash is made by the caller.
func (s *Store) CreateUser(ctx context.Context, u User) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		"INSERT INTO users (email, name, password_hash, role, language, active, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		strings.TrimSpace(u.Email), strings.TrimSpace(u.Name), u.PasswordHash, u.Role, u.Language, u.Active, s.nowText())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrEmailTaken
		}
		return 0, err
	}
	return res.LastInsertId()
}

// UserByID returns a user.
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id))
}

// UserByEmail returns a user by email address (case-insensitive).
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE email = ?", strings.TrimSpace(email)))
}

// Users lists all users by name.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+userColumns+" FROM users ORDER BY active DESC, name COLLATE NOCASE, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUsers returns the number of users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n)
	return n, err
}

// UpdateUser changes a user's name, email, role, language and active state. It refuses to remove the last
// active administrator.
func (s *Store) UpdateUser(ctx context.Context, u User) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if u.Role != RoleAdmin || !u.Active {
			var others int
			if err := tx.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM users WHERE role = 'admin' AND active = 1 AND id != ?", u.ID).Scan(&others); err != nil {
				return err
			}
			if others == 0 {
				return ErrLastAdmin
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE users SET email = ?, name = ?, role = ?, language = ?, active = ? WHERE id = ?",
			strings.TrimSpace(u.Email), strings.TrimSpace(u.Name), u.Role, u.Language, u.Active, u.ID)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return ErrEmailTaken
			}
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if !u.Active {
			_, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", u.ID)
		}
		return err
	})
}

// SetLanguage changes a user's language.
func (s *Store) SetLanguage(ctx context.Context, userID int64, lang string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET language = ? WHERE id = ?", lang, userID)
	return err
}

// SetPassword stores a new password hash and signs the user out everywhere except the session keepTokenHash.
func (s *Store) SetPassword(ctx context.Context, userID int64, hash, keepTokenHash string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = ? WHERE id = ?", hash, userID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND token_hash != ?", userID, keepTokenHash)
		return err
	})
}

// RecordLogin stores the time of a successful sign-in.
func (s *Store) RecordLogin(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET last_login_at = ? WHERE id = ?", s.nowText(), userID)
	return err
}

// Session is a signed-in browser.
type Session struct {
	TokenHash string
	User      User
	CSRFToken string
	IDToken   string // the ID token of a single sign-on session, for signing out at the provider
	CreatedAt time.Time
	LastSeen  time.Time
}

// HashToken returns the stored form of a session token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateSession starts a session for a user and returns its token (for the cookie).
func (s *Store) CreateSession(ctx context.Context, userID int64) (string, error) {
	return s.createSession(ctx, userID, "", "")
}

// CreateSSOSession starts a single sign-on session, keeping the ID token for signing out and the provider's session
// (sid), by which EndSSOSessions finds it.
func (s *Store) CreateSSOSession(ctx context.Context, userID int64, idToken, sid string) (string, error) {
	return s.createSession(ctx, userID, idToken, sid)
}

func (s *Store) createSession(ctx context.Context, userID int64, idToken, sid string) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", err
	}
	now := s.nowText()
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, last_seen_at, id_token, oidc_sid) VALUES (?, ?, ?, ?, ?, ?, ?)",
		HashToken(token), userID, csrf, now, now, idToken, sid)
	return token, err
}

// SessionByToken returns the session of a cookie token if it is still valid: the user is active, the session
// has been used within idle and is younger than maxAge. Expired sessions are deleted.
func (s *Store) SessionByToken(ctx context.Context, token string, idle, maxAge time.Duration) (Session, error) {
	return s.session(ctx, token, idle, maxAge, true)
}

// PeekSession is SessionByToken without recording activity, for requests a page makes by itself (the suite bar's
// refresh), so that an open page does not keep an idle session alive.
func (s *Store) PeekSession(ctx context.Context, token string, idle, maxAge time.Duration) (Session, error) {
	return s.session(ctx, token, idle, maxAge, false)
}

func (s *Store) session(ctx context.Context, token string, idle, maxAge time.Duration, touch bool) (Session, error) {
	hash := HashToken(token)
	var sess Session
	var created, seen sql.NullString
	row := s.db.QueryRowContext(ctx, "SELECT s.csrf_token, s.created_at, s.last_seen_at, s.id_token, "+
		"u.id, u.email, u.name, u.role, u.language, u.active, u.password_hash, u.created_at, u.last_login_at, u.oidc_subject "+
		"FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ?", hash)
	var uCreated, uLast, uSubject sql.NullString
	err := row.Scan(&sess.CSRFToken, &created, &seen, &sess.IDToken, &sess.User.ID, &sess.User.Email, &sess.User.Name,
		&sess.User.Role, &sess.User.Language, &sess.User.Active, &sess.User.PasswordHash, &uCreated, &uLast, &uSubject)
	if errors.Is(err, sql.ErrNoRows) {
		return sess, ErrNotFound
	}
	if err != nil {
		return sess, err
	}
	sess.TokenHash = hash
	sess.CreatedAt, sess.LastSeen = parseTime(created), parseTime(seen)
	sess.User.CreatedAt, sess.User.LastLoginAt = parseTime(uCreated), parseTime(uLast)
	sess.User.OIDCSubject = uSubject.String
	now := s.Now()
	if !sess.User.Active || now.Sub(sess.LastSeen) > idle || now.Sub(sess.CreatedAt) > maxAge {
		s.DeleteSession(ctx, hash)
		return Session{}, ErrNotFound
	}
	// Record activity at most once a minute.
	if touch && now.Sub(sess.LastSeen) > time.Minute {
		s.db.ExecContext(ctx, "UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?", s.nowText(), hash)
	}
	return sess, nil
}

// DeleteSession signs a session out.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", tokenHash)
	return err
}

// EndSSOSessions ends the sessions that came from the provider's session sid, or without sid all sessions from single
// sign-on of the person with the subject. It returns the token hashes of the ended sessions. Password sessions stay.
func (s *Store) EndSSOSessions(ctx context.Context, sid, subject string) ([]string, error) {
	where, arg := "oidc_sid = ?", sid
	if sid == "" {
		where, arg = "id_token != '' AND user_id IN (SELECT id FROM users WHERE oidc_subject = ?)", subject
	}
	rows, err := s.db.QueryContext(ctx, "DELETE FROM sessions WHERE "+where+" RETURNING token_hash", arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		out = append(out, hash)
	}
	return out, rows.Err()
}

// DeleteExpiredSessions removes sessions older than maxAge or idle longer than idle.
func (s *Store) DeleteExpiredSessions(ctx context.Context, idle, maxAge time.Duration) error {
	now := s.Now().UTC()
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE last_seen_at < ? OR created_at < ?",
		now.Add(-idle).Format(time.RFC3339), now.Add(-maxAge).Format(time.RFC3339))
	return err
}
