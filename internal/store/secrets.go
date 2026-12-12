package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The webhook endpoints' signing secrets have to be stored so that the register can sign its deliveries; they are
// stored encrypted with AES-256-GCM. The key is derived from a key file that is made at the first start, next to the
// database by default, and is never stored in the database: a copy of the database alone (a backup, or a file that
// leaks) does not give the secrets away. The endpoint's ID is the additional data, so an encrypted secret is only
// valid for its own endpoint. Secrets are never logged, exported or shown again after they are made.

// encryptedPrefix starts an encrypted secret in the database.
const encryptedPrefix = "enc:v1:"

// KeyFileSize is the size of a key file's key in bytes.
const KeyFileSize = 32

// ErrSecretUnreadable is returned in place of a secret that cannot be decrypted with the key in use.
var ErrSecretUnreadable = errors.New("the signing secret cannot be decrypted: was the key file replaced? Make a new secret")

type secretBox struct{ aead cipher.AEAD }

func newSecretBox(key []byte) (*secretBox, error) {
	if len(key) != KeyFileSize {
		return nil, fmt.Errorf("the key must have %d bytes", KeyFileSize)
	}
	derived, err := hkdf.Key(sha256.New, key, nil, "equipment-checkout webhook secrets v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &secretBox{aead: aead}, nil
}

func (b *secretBox) seal(endpointID, secret string) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(secret), []byte(endpointID))
	return encryptedPrefix + base64.RawStdEncoding.EncodeToString(sealed)
}

func (b *secretBox) open(endpointID, stored string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedPrefix))
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", ErrSecretUnreadable
	}
	plain, err := b.aead.Open(nil, raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():], []byte(endpointID))
	if err != nil {
		return "", ErrSecretUnreadable
	}
	return string(plain), nil
}

// sealSecret returns a secret as it is stored: encrypted when a key is in use.
func (s *Store) sealSecret(endpointID, secret string) string {
	if s.secrets == nil {
		return secret
	}
	return s.secrets.seal(endpointID, secret)
}

// openSecret returns a stored secret in clear text, or ErrSecretUnreadable.
func (s *Store) openSecret(endpointID, stored string) (string, error) {
	if !strings.HasPrefix(stored, encryptedPrefix) {
		return stored, nil // stored before encryption was turned on; UseSecretKey encrypts it
	}
	if s.secrets == nil {
		return "", ErrSecretUnreadable
	}
	return s.secrets.open(endpointID, stored)
}

// UseSecretKey turns on the encryption of the webhook secrets with key (KeyFileSize bytes) and encrypts the
// secrets stored without it, such as those of version 0.1, in one transaction. It returns the number of secrets
// it encrypted. Call it once, before the store is used.
func (s *Store) UseSecretKey(ctx context.Context, key []byte) (int, error) {
	box, err := newSecretBox(key)
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id, secret FROM webhook_endpoints WHERE secret NOT LIKE ?", encryptedPrefix+"%")
		if err != nil {
			return err
		}
		plain := map[string]string{}
		for rows.Next() {
			var id, secret string
			if err := rows.Scan(&id, &secret); err != nil {
				rows.Close()
				return err
			}
			plain[id] = secret
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for id, secret := range plain {
			if _, err := tx.ExecContext(ctx, "UPDATE webhook_endpoints SET secret = ? WHERE id = ?", box.seal(id, secret), id); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.secrets = box
	return n, nil
}

// LoadOrCreateKeyFile reads the key in path (base64), or makes a new random key and writes it there, readable only
// by its owner, when the file does not exist.
func LoadOrCreateKeyFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, KeyFileSize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if _, err := f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err != nil {
			f.Close()
			return nil, err
		}
		return key, f.Close()
	}
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != KeyFileSize {
		return nil, fmt.Errorf("%s does not hold a key: %d random bytes in base64 are expected", path, KeyFileSize)
	}
	return key, nil
}
