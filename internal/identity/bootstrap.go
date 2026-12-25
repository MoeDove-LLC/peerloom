package identity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"peerloom/internal/auth"
	"peerloom/internal/settings"
)

const minPassword = 12

// Locale is where the exchange is and what is spoken there. Empty: UTC, English.
type Locale struct{ Language, TimeZone string }

// Bootstrap creates the exchange's own member record and its first operator.
// It refuses to run once any user exists.
func (s *Service) Bootstrap(ctx context.Context, exchange, username, email, password string, at Locale) error {
	if exchange == "" || username == "" || email == "" {
		return errors.New("exchange name, username and email are required")
	}
	if code := CheckNewPassword(password, username, email); code == "too_short" {
		return errors.New("the password needs at least 12 characters")
	} else if code != "" || mostlyNames(password, exchange) {
		return errors.New("the password is too easy to guess")
	}
	hash, err := auth.Hash(ctx, password)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var users int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	if users > 0 {
		return errors.New("this database already has users")
	}
	// Only what was said is stored: until somebody chooses a time zone, the settings page asks for one.
	said := map[string]string{}
	if at.TimeZone != "" {
		said["timeZone"] = at.TimeZone
	}
	at.TimeZone, at.Language = cmp.Or(at.TimeZone, "UTC"), cmp.Or(at.Language, "en")
	if at.Language != "en" {
		said["language"] = at.Language
	}
	if !settings.KnownZone(at.TimeZone) {
		return fmt.Errorf("there is no time zone %q, write a name such as Asia/Shanghai", at.TimeZone)
	}
	if at.Language != "en" && at.Language != "zh" {
		return fmt.Errorf("there is no language %q, only en and zh", at.Language)
	}
	if len(said) > 0 {
		value, err := json.Marshal(said)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('exchange', ?)`, string(value)); err != nil {
			return err
		}
	}
	today, err := settings.Day(ctx, tx, s.now())
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO members (name, short_name, display_name, kind, joined_on) VALUES (?1, 'ixp', ?1, 'internal', ?2)`, exchange, today)
	if err != nil {
		return err
	}
	member, _ := res.LastInsertId()
	res, err = tx.ExecContext(ctx, `INSERT INTO users (username, name, email, password_hash, default_member_id, prefs) VALUES (?1, ?1, ?2, ?3, ?4, json_object('language', ?5))`, username, email, hash, member, at.Language)
	if err != nil {
		return err
	}
	user, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (user_id, member_id, role) VALUES (?, ?, 'operator')`, user, member); err != nil {
		return err
	}
	return tx.Commit()
}
