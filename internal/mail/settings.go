package mail

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"peerloom/internal/crypt"
)

// The setting "mail" holds this object. The password is sealed for sealPlace.
const (
	settingKey = "mail"
	sealPlace  = "settings:mail:password"
)

type stored struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"`
	Username    string `json:"username"`
	PasswordEnc string `json:"passwordEnc"`
	FromName    string `json:"fromName"`
	FromAddress string `json:"fromAddress"`
}

// ErrPassword comes with settings that are complete except for the password.
var ErrPassword = errors.New("the stored password for the mail server cannot be read, because the secret key was changed; enter it again in the mail settings")

type Querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Load returns ErrNotConfigured until Save has been called, and ErrPassword
// next to all other settings when the password cannot be read.
func Load(ctx context.Context, q Querier, box *crypt.Box) (Config, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{}, ErrNotConfigured
	}
	if err != nil {
		return Config{}, err
	}
	var s stored
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return Config{}, fmt.Errorf("read mail settings: %w", err)
	}
	if s.Host == "" {
		return Config{}, ErrNotConfigured
	}
	password, err := box.Open(sealPlace, s.PasswordEnc)
	if err != nil {
		err = ErrPassword
	}
	return Config{Host: s.Host, Port: s.Port, Security: s.Security, Username: s.Username, Password: password, FromName: s.FromName, FromAddress: s.FromAddress}, err
}

func Save(ctx context.Context, tx *sql.Tx, box *crypt.Box, c Config) error {
	raw, err := json.Marshal(stored{Host: c.Host, Port: c.Port, Security: c.Security, Username: c.Username, PasswordEnc: box.Seal(sealPlace, c.Password), FromName: c.FromName, FromAddress: c.FromAddress})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?1, ?2) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')`, settingKey, string(raw))
	return err
}

type fromSettings struct {
	db  *sql.DB
	box *crypt.Box
}

// FromSettings reads the server from the setting for every message, so a
// change takes effect without a restart.
func FromSettings(db *sql.DB, box *crypt.Box) Sender { return fromSettings{db, box} }

// Ready reports ErrNotConfigured before anything is queued for a server that
// does not exist. Senders without a Ready method always count as ready.
func Ready(ctx context.Context, q Querier, s Sender) error {
	if s == nil {
		return ErrNotConfigured
	}
	if r, ok := s.(interface {
		Ready(context.Context, Querier) error
	}); ok {
		return r.Ready(ctx, q)
	}
	return nil
}

// Ready takes mail also while the password is missing: it waits in the outbox
// until somebody has entered it again.
func (f fromSettings) Ready(ctx context.Context, q Querier) error {
	_, err := Load(ctx, q, f.box)
	if errors.Is(err, ErrPassword) {
		return nil
	}
	return err
}

func (f fromSettings) Send(ctx context.Context, m Message) error {
	c, err := Load(ctx, f.db, f.box)
	if err != nil {
		return err
	}
	return (&SMTP{Config: c}).Send(ctx, m)
}
