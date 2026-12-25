package identity

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/totp"
)

// With returns a context that carries p. Requests get theirs from Load; this
// is for work done in someone's name without a session, such as a reset.
func With(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// SessionDigest is the stored digest of the session in use, empty for API keys.
func (p *Principal) SessionDigest() string { return p.digest }

// Usable says that a member may be used to sign in. It needs the present time
// once, such as 2026-03-01T11:30:00Z.
var Usable = activeMember

// ConfirmPassword asks for the password again before a sensitive change. It
// shares the sign-in limit, so an open session is no way to guess faster. Who has
// no password must have signed in with PeeringDB a moment ago instead.
func (s *Service) ConfirmPassword(ctx context.Context, p *Principal, password string) error {
	user := p.UserID
	var username, hash string
	if err := s.DB.QueryRowContext(ctx, `SELECT username, password_hash FROM users WHERE id = ?`, user).Scan(&username, &hash); err != nil {
		return err
	}
	if hash == "" {
		var recent bool
		now := s.now()
		// A time in the future comes from a clock that ran ahead.
		if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE digest = ? AND user_id = ? AND actor_id IS NULL AND peeringdb_until IS NOT NULL AND created_at > ? AND created_at <= ?)`,
			p.digest, user, stamp(now.Add(-justSignedIn)), stamp(now)).Scan(&recent); err != nil {
			return err
		}
		if !recent {
			return ErrAgain
		}
		return nil
	}
	wrong := httpx.Invalid(map[string]string{"password": "wrong_password"})
	if password == "" {
		return httpx.Invalid(map[string]string{"password": "required"})
	}
	if err := s.countAttempt(ctx, username); err != nil {
		return err
	}
	if len(password) > 1024 {
		return wrong
	}
	ok, _, err := auth.Verify(ctx, hash, password)
	if err != nil {
		return fmt.Errorf("verify password of user %d: %w", user, err)
	}
	if !ok {
		return wrong
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM login_throttle WHERE username = ?`, username)
	return err
}

const maxPassword = 200

// CheckNewPassword holds the rules that need nothing but the password. Use
// CheckPassword where a database is at hand. about lists what a guesser would try first: the username and the address.
func CheckNewPassword(password string, about ...string) string {
	switch n := utf8.RuneCountInString(password); {
	case password == "":
		return "required"
	case n < minPassword:
		return "too_short"
	case n > maxPassword:
		return "too_long"
	}
	plain := strings.ToLower(password)
	for _, a := range about {
		a, _, _ = strings.Cut(strings.ToLower(a), "@")
		if utf8.RuneCountInString(a) >= 4 && strings.Contains(plain, a) {
			return "has_name"
		}
	}
	// Count what carries information: a repeated character or a run such as
	// "cdef" or "5432" adds length without making the password harder to guess.
	seen, fresh := map[rune]bool{}, 0
	var last rune
	for _, r := range plain {
		if d := r - last; d < -1 || d > 1 {
			fresh++
		}
		seen[r], last = true, r
	}
	if len(seen) < 5 || fresh < 6 {
		return "too_simple"
	}
	return ""
}

// MatchCode returns the time step a TOTP code belongs to, or 0. Steps up to
// after have been used already and are refused.
func MatchCode(secret, code string, now time.Time, after int64) int64 {
	code = strings.ReplaceAll(code, " ", "")
	current := now.Unix() / step
	matched := int64(0)
	for c := current - 1; c <= current+1; c++ {
		ok := totp.Valid(code, secret, c)
		if ok && c > after {
			matched = c
		}
	}
	return matched
}

// NewSecret returns a 160-bit TOTP secret in base32.
func NewSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.EncodeToString(b), nil
}

const recoveryCount = 10

// NewRecoveryCodes returns codes to show once and digests to keep. Each code
// carries 80 bits, so guessing is hopeless even from a stolen database.
func NewRecoveryCodes() (codes, digests []string, err error) {
	for range recoveryCount {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			return nil, nil, err
		}
		s := strings.ToLower(base32.StdEncoding.EncodeToString(b))
		code := s[:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:]
		codes, digests = append(codes, code), append(digests, recoveryDigest(code))
	}
	return codes, digests, nil
}

// recoveryDigest forgives what people change when they copy a code by hand:
// case, spaces, dashes, and the digits base32 leaves out because they look
// like letters.
func recoveryDigest(code string) string {
	code = strings.Map(func(r rune) rune {
		switch {
		case r == '-' || unicode.IsSpace(r):
			return -1
		case r == '0':
			return 'o'
		case r == '1':
			return 'l'
		case r == '8':
			return 'b'
		}
		return unicode.ToLower(r)
	}, code)
	return auth.Digest("recovery:" + code)
}

// UseRecoveryCode spends one code and completes the second factor of this
// session. It also works while the authenticator is locked, and lifts the
// lock: the owner need not wait for an administrator, and an attacker gains
// nothing because codes cannot be guessed. It returns how many are left.
func (s *Service) UseRecoveryCode(ctx context.Context, p *Principal, code string) (int, error) {
	if len(code) > 100 {
		return 0, errCode
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM totp WHERE user_id = ?`, p.UserID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !enabled) {
		return 0, errCode
	}
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND digest = ? AND used_at IS NULL`, stamp(s.now()), p.UserID, recoveryDigest(code))
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Wrong recovery codes count like wrong authenticator codes, but never
		// past the limit, so the count keeps its meaning.
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET failures = min(failures + 1, ?) WHERE user_id = ?`, maxFailures, p.UserID); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, errCode
	}
	if _, err := tx.ExecContext(ctx, `UPDATE totp SET failures = 0 WHERE user_id = ?`, p.UserID); err != nil {
		return 0, err
	}
	if err := completeLogin(ctx, tx, p, byRecovery); err != nil {
		return 0, err
	}
	var left int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, p.UserID).Scan(&left); err != nil {
		return 0, err
	}
	return left, tx.Commit()
}

// ProveSecondFactor accepts either kind of code. The two cannot be confused:
// an authenticator code has six digits, a recovery code sixteen characters.
func (s *Service) ProveSecondFactor(ctx context.Context, p *Principal, code string) error {
	if len(strings.ReplaceAll(strings.TrimSpace(code), " ", "")) <= 8 {
		return s.SecondFactor(ctx, p, code)
	}
	_, err := s.UseRecoveryCode(ctx, p, code)
	return err
}

// MaxFailures is the number of wrong passwords or codes that starts a lock.
const MaxFailures = maxFailures

// IssueKey makes a new API key. Only the identifier and digest may be stored.
func IssueKey() (key, identifier, digest string, err error) {
	if identifier, err = random(idLen); err != nil {
		return "", "", "", err
	}
	secret, err := random(secretLen)
	if err != nil {
		return "", "", "", err
	}
	body := keyPrefix + "_" + identifier + "_" + secret
	return body + checksum(body), identifier, auth.Digest(secret), nil
}

var errActing = &httpx.Error{Status: 409, Code: "already_acting", Message: "Return to your own account first"}

// ActAs turns the operator's session into one that acts as user for member.
// Only this session changes, and it ends after an hour without use.
func (s *Service) ActAs(ctx context.Context, tx *sql.Tx, p *Principal, user, member int64) error {
	if p.ActorID != 0 || p.digest == "" {
		return errActing
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET actor_id = user_id, actor_member_id = member_id, actor_remember = remember, user_id = ?, member_id = ?, remember = 0, seen_at = ?, expires_at = `+lasts+`
		WHERE digest = ? AND actor_id IS NULL`, user, member, stamp(s.now()), stamp(s.now().Add(idle)), stamp(s.now().Add(idle)), p.digest)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errActing
	}
	return nil
}

// StopActing gives the session back to the operator behind it.
func (s *Service) StopActing(ctx context.Context, tx *sql.Tx, p *Principal) error {
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET user_id = actor_id, member_id = actor_member_id, remember = actor_remember, actor_id = NULL, actor_member_id = NULL, actor_remember = 0, seen_at = ?1,
		expires_at = CASE actor_remember WHEN 1 THEN ?2 ELSE min(?3, coalesce(peeringdb_until, ?3)) END WHERE digest = ?4 AND actor_id IS NOT NULL`, stamp(s.now()), stamp(s.now().Add(remembered)), stamp(s.now().Add(idle)), p.digest)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &httpx.Error{Status: 409, Code: "not_acting", Message: "You are using your own account"}
	}
	return nil
}
