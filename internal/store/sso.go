package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Identity is a person as the single sign-on provider describes them.
type Identity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Role          Role
	Language      string // for a new user
}

// Errors of LinkIdentity.
var (
	// ErrEmailUnverified means a local user has the email address, but the provider has not verified it, so
	// the person cannot be linked to that user.
	ErrEmailUnverified = errors.New("the email address is in use and the provider has not verified it")
	// ErrEmailLinked means the local user with the email address is linked to another single sign-on account.
	ErrEmailLinked = errors.New("the email address belongs to a user linked to another account")
)

// LinkIdentity finds or creates the local user of a single sign-on identity and brings their name, email and
// role up to date:
//
//  1. the user linked to the subject;
//  2. otherwise the user with the email address, if the provider has verified it (the user gets linked); made-up
//     demo users are never linked;
//  3. otherwise a new user without a password.
//
// The provider decides the role, so the last-administrator check of UpdateUser does not apply. A deactivated
// user stays deactivated; the caller refuses them.
func (s *Store) LinkIdentity(ctx context.Context, id Identity) (User, error) {
	id.Email, id.Name = strings.TrimSpace(id.Email), strings.TrimSpace(id.Name)
	if id.Subject == "" || id.Email == "" || !id.Role.Valid() {
		return User{}, errors.New("identity needs a subject, an email address and a valid role")
	}
	if id.Name == "" {
		id.Name = id.Email
	}
	if id.Language != "en" && id.Language != "fi" {
		id.Language = "en"
	}
	var userID int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var linkedEmail string
		err := tx.QueryRowContext(ctx, "SELECT id, email FROM users WHERE oidc_subject = ?", id.Subject).Scan(&userID, &linkedEmail)
		switch {
		case err == nil:
			email := id.Email
			if !strings.EqualFold(email, linkedEmail) {
				// Take the new address only if no other user has it.
				var other int
				if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE email = ? AND id != ?", email, userID).Scan(&other); err != nil {
					return err
				}
				if other > 0 {
					email = linkedEmail
				}
			}
			_, err = tx.ExecContext(ctx, "UPDATE users SET email = ?, name = ?, role = ? WHERE id = ?", email, id.Name, id.Role, userID)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var subject sql.NullString
		var demo bool
		err = tx.QueryRowContext(ctx, "SELECT id, oidc_subject, demo FROM users WHERE email = ?", id.Email).Scan(&userID, &subject, &demo)
		switch {
		case err == nil:
			if demo {
				return ErrDemoUser
			}
			if subject.Valid && subject.String != "" {
				return ErrEmailLinked
			}
			if !id.EmailVerified {
				return ErrEmailUnverified
			}
			_, err = tx.ExecContext(ctx, "UPDATE users SET oidc_subject = ?, name = ?, role = ? WHERE id = ?",
				id.Subject, id.Name, id.Role, userID)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		res, err := tx.ExecContext(ctx,
			"INSERT INTO users (email, name, password_hash, role, language, active, created_at, oidc_subject) VALUES (?, ?, '', ?, ?, 1, ?, ?)",
			id.Email, id.Name, id.Role, id.Language, s.nowText(), id.Subject)
		if err != nil {
			return err
		}
		userID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return User{}, err
	}
	return s.UserByID(ctx, userID)
}
