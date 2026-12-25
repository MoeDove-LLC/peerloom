// Package identity handles sign-in, sessions and who may do what.
package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/settings"
	"peerloom/internal/totp"
)

type Role string

const (
	Viewer   Role = "viewer"   // reads their own member's data
	Manager  Role = "manager"  // also edits it and manages its users
	Operator Role = "operator" // runs the exchange
)

var rank = map[Role]int{Viewer: 1, Manager: 2, Operator: 3}

func (r Role) AtLeast(want Role) bool { return rank[r] >= rank[want] && rank[r] > 0 }

// Principal is the signed-in person acting for one member.
type Principal struct {
	UserID     int64  `json:"userId"`
	Username   string `json:"username"`
	Name       string `json:"name"`
	MemberID   int64  `json:"memberId"`
	MemberName string `json:"memberName"`
	Role       Role   `json:"role"`
	ActorID    int64  `json:"actorId,omitempty"` // the operator behind an impersonated session
	Pending    bool   `json:"secondFactorPending"`
	Setup      bool   `json:"secondFactorSetup"` // the role asks for two-step sign-in and it is still off
	digest     string
	// Locked comes with Pending: only a recovery code helps.
	Locked bool `json:"secondFactorLocked,omitempty"`
}

// Settled reports whether sign-in is complete. Until then a principal may
// finish it and nothing else.
func (p *Principal) Settled() bool { return p != nil && !p.Pending && !p.Setup }

// CanSee reports whether data belonging to the member may be shown.
func (p *Principal) CanSee(member int64) bool {
	return p.Settled() && (p.Role == Operator || p.MemberID == member)
}

const (
	idle          = time.Hour
	remembered    = 30 * 24 * time.Hour
	maxFailures   = 5
	maxBlock      = 15 * time.Minute
	failureMemory = 24 * time.Hour
	step          = 30

	peeringDBLife = 12 * time.Hour   // a session that PeeringDB vouched for, however busy it is
	justSignedIn  = 15 * time.Minute // stands in for the password of people without one
)

type Service struct {
	DB  *sql.DB
	Box *crypt.Box
	Now func() time.Time
	// WeakPassword helps somebody whose imported password is right but breaks the
	// rules for passwords, and returns the answer to the sign-in.
	WeakPassword func(ctx context.Context, user int64) error
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

var (
	errCredentials = &httpx.Error{Status: 401, Code: "bad_credentials", Message: "Wrong username or password"}
	ErrDisabled    = &httpx.Error{Status: 403, Code: "disabled", Message: "This account is disabled"}
	ErrSignedOut   = &httpx.Error{Status: 401, Code: "signed_out", Message: "Sign in to continue"}
	ErrSetup       = &httpx.Error{Status: 403, Code: "second_factor_setup", Message: "Your role needs two-step sign-in. Turn it on to continue"}
	errWeak        = &httpx.Error{Status: 403, Code: "weak_password", Message: "This password does not meet the rules any more. Choose a new one"}
	// ErrAgain answers people without a password where others give theirs.
	ErrAgain  = &httpx.Error{Status: 403, Code: "sign_in_again", Message: "Sign in with PeeringDB again to do this"}
	errCode   = &httpx.Error{Status: 401, Code: "bad_code", Message: "That code is not valid"}
	errLocked = &httpx.Error{Status: 403, Code: "second_factor_locked", Message: "Too many wrong codes. Use a recovery code, or ask a manager of your organisation or the exchange to unlock the account"}
)

type Attempt struct {
	Language string // of the page, see keepLanguage
	Member   int64  // to begin with, for a page that belongs to one already

	Username, Password, IP, UserAgent string
	Remember                          bool
	peeringDB                         bool // see LoginPeeringDB
}

func (s *Service) Login(ctx context.Context, a Attempt) (string, *Principal, error) {
	a.Username = strings.TrimSpace(a.Username)
	if len(a.Username) > 255 || len(a.Password) > 1024 {
		return "", nil, errCredentials
	}
	if err := s.countAttempt(ctx, a.Username); err != nil {
		return "", nil, err
	}
	var id int64
	var hash, email string
	var disabled bool
	err := s.DB.QueryRowContext(ctx, `SELECT id, password_hash, email, disabled FROM users WHERE username = ?`, a.Username).Scan(&id, &hash, &email, &disabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, err
	}
	if err != nil || hash == "" {
		// Spend the same effort as a real check so timing reveals nothing.
		_, _ = auth.Hash(ctx, a.Password)
		return "", nil, errCredentials
	}
	ok, upgrade, err := auth.Verify(ctx, hash, a.Password)
	if err != nil {
		return "", nil, fmt.Errorf("verify password of user %d: %w", id, err)
	}
	if !ok {
		return "", nil, errCredentials
	}
	if disabled {
		return "", nil, ErrDisabled
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM login_throttle WHERE username = ?`, a.Username); err != nil {
		return "", nil, err
	}
	if err := s.keepLanguage(ctx, id, a.Language); err != nil {
		return "", nil, err
	}
	if auth.Imported(hash) {
		// The older system had rules of its own, or none when the password was
		// chosen. This is the one moment to compare it with the rules here: from the
		// next line on it is stored like every password that was chosen here.
		if code, err := s.CheckPassword(ctx, a.Password, a.Username, email); err != nil {
			return "", nil, err
		} else if code != "" && s.WeakPassword != nil {
			return "", nil, s.WeakPassword(ctx, id)
		} else if code != "" {
			return "", nil, errWeak
		}
	}
	if upgrade {
		if fresh, err := auth.Hash(ctx, a.Password); err == nil {
			// Compare-and-set: do not undo a password change made meanwhile.
			if _, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?`, fresh, id, hash); err != nil {
				return "", nil, err
			}
		}
	}
	return s.start(ctx, id, a)
}

// countAttempt records the attempt before the password is checked, so many
// parallel guesses cannot all slip through before the first failure lands.
func (s *Service) countAttempt(ctx context.Context, username string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now()
	var n int
	var last string
	var until sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT failures, last_failure_at, blocked_until FROM login_throttle WHERE username = ?`, username).Scan(&n, &last, &until)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// A later end than any block can have comes from a clock that ran ahead.
	if until.String > stamp(now) && until.String <= stamp(now.Add(maxBlock+time.Minute)) {
		return &httpx.Error{Status: 429, Code: "throttled", Message: "Too many failed sign-ins. Try again later", Fields: map[string]string{"until": until.String}}
	}
	if last < stamp(now.Add(-failureMemory)) {
		n = 0
	}
	n++
	var block any
	if n >= maxFailures {
		block = stamp(now.Add(min(time.Duration(n-maxFailures+1)*time.Minute, maxBlock)))
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO login_throttle (username, failures, last_failure_at, blocked_until) VALUES (?,?,?,?)
		ON CONFLICT (username) DO UPDATE SET failures = excluded.failures, last_failure_at = excluded.last_failure_at, blocked_until = excluded.blocked_until`, username, n, stamp(now), block); err != nil {
		return err
	}
	return tx.Commit()
}

// How a person signed in, as kept in the history. Imported entries may also
// say "remembered", "switched" or "unknown".
const (
	byPassword = "password"
	byHalf     = "unfinished" // the password was right, the code never came
	byCode     = "code"       // password and authenticator
	byRecovery = "recovery"   // password and recovery code
	byPeering  = "peeringdb"  // PeeringDB vouched for the person
)

// completeLogin notes in the history how the second step was done.
func completeLogin(ctx context.Context, tx *sql.Tx, p *Principal, method string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE login_events SET method = ? WHERE method = ? AND id = (SELECT login_id FROM sessions WHERE digest = ? AND second_factor = 0)`, method, byHalf, p.digest); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sessions SET second_factor = 1 WHERE digest = ?`, p.digest)
	return err
}

// activeMember takes the present time once, in the form of stamp.
var activeMember = `m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= ` + settings.DayAt(`?`) + `)`

func (s *Service) start(ctx context.Context, user int64, a Attempt) (string, *Principal, error) {
	now := s.now()
	token, digest, err := auth.NewToken()
	if err != nil {
		return "", nil, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var member int64
	// Somebody may have disconnected the account from PeeringDB since it was looked up.
	err = tx.QueryRowContext(ctx, `SELECT m.id FROM memberships ms JOIN members m ON m.id = ms.member_id JOIN users u ON u.id = ms.user_id
		WHERE ms.user_id = ? AND (u.peeringdb_id IS NOT NULL OR NOT ?) AND `+activeMember+` ORDER BY m.id = ? DESC, m.id = u.default_member_id DESC, ms.last_login_at DESC, m.name LIMIT 1`, user, a.peeringDB, stamp(now), a.Member).Scan(&member)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, &httpx.Error{Status: 403, Code: "no_member", Message: "This account is not linked to an active member"}
	}
	if err != nil {
		return "", nil, err
	}
	life := idle
	if a.Remember {
		life = remembered
	}
	half, whole, until := byHalf, byPassword, any(nil)
	if a.peeringDB {
		half, whole, until = byPeering, byPeering, stamp(now.Add(peeringDBLife))
	}
	var login int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO login_events (user_id, member_id, method, ip, at) VALUES (?1,?2,CASE WHEN EXISTS (SELECT 1 FROM totp WHERE user_id = ?1 AND enabled = 1) THEN ?3 ELSE ?4 END,?5,?6) RETURNING id`,
		user, member, half, whole, a.IP, stamp(now)).Scan(&login); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (digest, user_id, member_id, remember, ip, user_agent, created_at, seen_at, expires_at, login_id, peeringdb_until) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		digest, user, member, a.Remember, a.IP, a.UserAgent[:min(len(a.UserAgent), 300)], stamp(now), stamp(now), stamp(now.Add(life)), login, until); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET last_login_at = ?, last_login_ip = ? WHERE user_id = ? AND member_id = ?`, stamp(now), a.IP, user, member); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	p, err := s.Resolve(ctx, token)
	return token, p, err
}

// LoginPeeringDB opens a session for somebody whom PeeringDB has vouched for.
// As in the older system it asks for no code and sends nobody to set up two-step
// sign-in. That holds for this session only, which says so in peeringdb_until.
func (s *Service) LoginPeeringDB(ctx context.Context, user int64, a Attempt) (string, *Principal, error) {
	if err := s.keepLanguage(ctx, user, a.Language); err != nil {
		return "", nil, err
	}
	a.peeringDB = true
	return s.start(ctx, user, a)
}

// lasts is an SQL expression for when a session ends that is in use now. It takes
// the usual end twice, because a sign-in with PeeringDB sets a limit to it.
const lasts = `min(?, coalesce(peeringdb_until, ?))`

// Resolve checks everything that can end a session on every request, so
// disabling a user or suspending a member takes effect at once.
func (s *Service) Resolve(ctx context.Context, token string) (*Principal, error) {
	now := s.now()
	p := &Principal{digest: auth.Digest(token)}
	var actor sql.NullInt64
	var seen string
	var remember bool
	err := s.DB.QueryRowContext(ctx, `SELECT u.id, u.username, u.name, m.id, m.display_name, ms.role, se.actor_id, se.seen_at, se.remember,
			coalesce(t.enabled, 0) = 1 AND se.second_factor = 0 AND se.actor_id IS NULL AND se.peeringdb_until IS NULL,
			coalesce(t.enabled, 0) = 0 AND se.actor_id IS NULL AND se.peeringdb_until IS NULL AND coalesce((SELECT json_extract(value, CASE ms.role WHEN 'operator' THEN '$.twoStepOperator' WHEN 'manager' THEN '$.twoStepManager' ELSE '$.twoStepViewer' END) FROM settings WHERE key = 'security'), 0)
		FROM sessions se JOIN users u ON u.id = se.user_id JOIN members m ON m.id = se.member_id
		JOIN memberships ms ON ms.user_id = u.id AND ms.member_id = m.id LEFT JOIN totp t ON t.user_id = u.id
		WHERE se.digest = ? AND se.expires_at > ? AND u.disabled = 0 AND `+activeMember, p.digest, stamp(now), stamp(now)).
		Scan(&p.UserID, &p.Username, &p.Name, &p.MemberID, &p.MemberName, &p.Role, &actor, &seen, &remember, &p.Pending, &p.Setup)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSignedOut
	}
	if err != nil {
		return nil, err
	}
	p.ActorID = actor.Int64
	if p.Pending {
		if err := s.DB.QueryRowContext(ctx, `SELECT failures >= ? FROM totp WHERE user_id = ?`, maxFailures, p.UserID).Scan(&p.Locked); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if seen < stamp(now.Add(-time.Minute)) {
		life := idle
		if remember {
			life = remembered
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE sessions SET seen_at = ?, expires_at = `+lasts+` WHERE digest = ?`, stamp(now), stamp(now.Add(life)), stamp(now.Add(life)), p.digest); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (s *Service) Logout(ctx context.Context, p *Principal) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE digest = ?`, p.digest)
	return err
}

// SecondFactor checks a TOTP code. A failure is counted before the comparison
// and each time step is usable once.
func (s *Service) SecondFactor(ctx context.Context, p *Principal, code string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sealed string
	var last int64
	var failures int
	if err := tx.QueryRowContext(ctx, `SELECT secret_enc, last_step, failures FROM totp WHERE user_id = ? AND enabled = 1`, p.UserID).Scan(&sealed, &last, &failures); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errCode
		}
		return err
	}
	if failures >= maxFailures {
		return errLocked
	}
	secret, err := s.Box.Open(fmt.Sprintf("totp:%d", p.UserID), sealed)
	if err != nil {
		return err
	}
	now := s.now().Unix() / step
	matched := int64(0)
	for c := now - 1; c <= now+1; c++ {
		ok := totp.Valid(strings.ReplaceAll(code, " ", ""), secret, c)
		if ok && c > last {
			matched = c
		}
	}
	if matched == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET failures = failures + 1 WHERE user_id = ?`, p.UserID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if failures+1 >= maxFailures {
			return errLocked
		}
		return errCode
	}
	if _, err := tx.ExecContext(ctx, `UPDATE totp SET failures = 0, last_step = ? WHERE user_id = ?`, matched, p.UserID); err != nil {
		return err
	}
	if err := completeLogin(ctx, tx, p, byCode); err != nil {
		return err
	}
	return tx.Commit()
}

// SwitchMember changes the member for this session only.
func (s *Service) SwitchMember(ctx context.Context, p *Principal, member int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET member_id = ? WHERE digest = ? AND EXISTS (
		SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = ? AND m.id = ? AND `+activeMember+`)`,
		member, p.digest, p.UserID, member, stamp(s.now()))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &httpx.Error{Status: 403, Code: "forbidden", Message: "You cannot act for that member"}
	}
	if p.ActorID == 0 { // else the person was not here
		if _, err := tx.ExecContext(ctx, `UPDATE memberships SET last_login_at = ?, last_login_ip = (SELECT ip FROM sessions WHERE digest = ?) WHERE user_id = ? AND member_id = ?`, stamp(s.now()), p.digest, p.UserID, member); err != nil {
			return err
		}
	}
	return tx.Commit()
}
