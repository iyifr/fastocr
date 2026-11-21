// Package account holds sign-in (email codes via Plunk), dashboard sessions,
// and API keys for the OCR data plane. State lives in a single SQLite file.
package account

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound    = errors.New("not found")
	ErrInvalidCode = errors.New("invalid or expired code")
	ErrKeyLimit    = errors.New("api key limit reached")
)

const (
	codeTTL         = 10 * time.Minute
	maxCodeAttempts = 5
	sessionTTL      = 30 * 24 * time.Hour
	maxActiveKeys   = 10
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id         TEXT PRIMARY KEY,
  email      TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS login_codes (
  email      TEXT PRIMARY KEY,
  code_hash  BLOB NOT NULL,
  expires_at INTEGER NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  sent_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash BLOB PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS api_keys (
  id            TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          TEXT NOT NULL,
  secret_hash   BLOB NOT NULL,
  created_at    INTEGER NOT NULL,
  last_used_at  INTEGER,
  revoked_at    INTEGER,
  request_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS api_keys_user ON api_keys(user_id);
`

type User struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	CreatedAt int64  `json:"created_at"`
}

type APIKey struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Preview      string `json:"preview"`
	CreatedAt    int64  `json:"created_at"`
	LastUsedAt   *int64 `json:"last_used_at"`
	RequestCount int64  `json:"request_count"`
}

// keyRecord is what the data plane needs to authorize a request.
type keyRecord struct {
	UserID     string
	SecretHash []byte
	Revoked    bool
}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	// One connection serializes writes and removes SQLITE_BUSY; the data plane
	// reads keys from an in-memory cache, so this is not on the hot path.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + requestLogSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// LastCodeSentAt reports when a code was last sent to email (zero if never).
func (s *Store) LastCodeSentAt(ctx context.Context, email string) (time.Time, error) {
	var sent int64
	err := s.db.QueryRowContext(ctx, `SELECT sent_at FROM login_codes WHERE email = ?`, email).Scan(&sent)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sent, 0), nil
}

// PutCode replaces any pending code for email, resetting the attempt counter.
func (s *Store) PutCode(ctx context.Context, email string, codeHash []byte) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO login_codes (email, code_hash, expires_at, attempts, sent_at) VALUES (?, ?, ?, 0, ?)
		ON CONFLICT(email) DO UPDATE SET code_hash = excluded.code_hash, expires_at = excluded.expires_at,
		  attempts = 0, sent_at = excluded.sent_at`,
		email, codeHash, now.Add(codeTTL).Unix(), now.Unix())
	return err
}

func (s *Store) DeleteCode(ctx context.Context, email string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_codes WHERE email = ?`, email)
	return err
}

// ConsumeCode checks codeHash against the pending code for email. A wrong
// guess burns an attempt; the code is deleted on success, expiry, or the
// final failed attempt. On success the user is created if new.
func (s *Store) ConsumeCode(ctx context.Context, email string, codeHash []byte, newUserID string) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	var stored []byte
	var expires, attempts int64
	err = tx.QueryRowContext(ctx, `SELECT code_hash, expires_at, attempts FROM login_codes WHERE email = ?`, email).
		Scan(&stored, &expires, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrInvalidCode
	}
	if err != nil {
		return User{}, err
	}

	now := s.now()
	if now.Unix() >= expires || attempts >= maxCodeAttempts {
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_codes WHERE email = ?`, email); err != nil {
			return User{}, err
		}
		return User{}, commitThen(tx, ErrInvalidCode)
	}
	if subtle.ConstantTimeCompare(stored, codeHash) != 1 {
		if attempts+1 >= maxCodeAttempts {
			_, err = tx.ExecContext(ctx, `DELETE FROM login_codes WHERE email = ?`, email)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE login_codes SET attempts = attempts + 1 WHERE email = ?`, email)
		}
		if err != nil {
			return User{}, err
		}
		return User{}, commitThen(tx, ErrInvalidCode)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM login_codes WHERE email = ?`, email); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, email, created_at) VALUES (?, ?, ?) ON CONFLICT(email) DO NOTHING`,
		newUserID, email, now.Unix()); err != nil {
		return User{}, err
	}
	var u User
	if err := tx.QueryRowContext(ctx, `SELECT id, email, created_at FROM users WHERE email = ?`, email).
		Scan(&u.ID, &u.Email, &u.CreatedAt); err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

func commitThen(tx *sql.Tx, result error) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	return result
}

func (s *Store) CreateSession(ctx context.Context, tokenHash []byte, userID string) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		tokenHash, userID, now.Unix(), now.Add(sessionTTL).Unix())
	return err
}

func (s *Store) SessionUser(ctx context.Context, tokenHash []byte) (User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.created_at FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, tokenHash, s.now().Unix()).
		Scan(&u.ID, &u.Email, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// CreateKey inserts a key unless the user already has maxActiveKeys active keys.
func (s *Store) CreateKey(ctx context.Context, userID, keyID, name string, secretHash []byte) (APIKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return APIKey{}, err
	}
	defer tx.Rollback()

	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE user_id = ? AND revoked_at IS NULL`, userID).
		Scan(&active); err != nil {
		return APIKey{}, err
	}
	if active >= maxActiveKeys {
		return APIKey{}, ErrKeyLimit
	}
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO api_keys (id, user_id, name, secret_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
		keyID, userID, name, secretHash, now); err != nil {
		return APIKey{}, err
	}
	return APIKey{ID: keyID, Name: name, Preview: keyPreview(keyID), CreatedAt: now}, tx.Commit()
}

func (s *Store) ListKeys(ctx context.Context, userID string) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, created_at, last_used_at, request_count FROM api_keys
		WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []APIKey{}
	for rows.Next() {
		var k APIKey
		var last sql.NullInt64
		if err := rows.Scan(&k.ID, &k.Name, &k.CreatedAt, &last, &k.RequestCount); err != nil {
			return nil, err
		}
		if last.Valid {
			k.LastUsedAt = &last.Int64
		}
		k.Preview = keyPreview(k.ID)
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// RevokeKey revokes keyID only if it belongs to userID.
func (s *Store) RevokeKey(ctx context.Context, userID, keyID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		s.now().Unix(), keyID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) lookupKey(ctx context.Context, keyID string) (keyRecord, error) {
	var r keyRecord
	var revoked sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, secret_hash, revoked_at FROM api_keys WHERE id = ?`, keyID).
		Scan(&r.UserID, &r.SecretHash, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return keyRecord{}, ErrNotFound
	}
	r.Revoked = revoked.Valid
	return r, err
}

// AddUsage adds request counts and bumps last_used_at for each key.
func (s *Store) AddUsage(ctx context.Context, counts map[string]int64, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, n := range counts {
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET request_count = request_count + ?, last_used_at = ? WHERE id = ?`,
			n, at.Unix(), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PurgeExpired removes stale codes, sessions and old request logs.
func (s *Store) PurgeExpired(ctx context.Context) error {
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_codes WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	return s.purgeRequestLogs(ctx)
}
