package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/outbox"
)

// Membership says what one user may do for one member.
type Membership struct {
	ID          int64         `json:"id"`
	MemberID    int64         `json:"memberId"`
	MemberName  string        `json:"memberName"`
	Role        identity.Role `json:"role"`
	LastLoginAt *string       `json:"lastLoginAt"`
	// FromPeeringDB says that it was given at a sign-in there, and goes when
	// PeeringDB does not list the network any more.
	FromPeeringDB bool `json:"fromPeeringdb"`
}

// User is an account as others see it. Managers get only the membership in
// their own member; Shared then says that the account is used elsewhere too.
type User struct {
	ID                 int64        `json:"id"`
	Username           string       `json:"username"`
	Name               string       `json:"name"`
	Email              string       `json:"email"`
	Phone              string       `json:"phone"`
	Disabled           bool         `json:"disabled"`
	Language           string       `json:"language"`
	CreatedAt          string       `json:"createdAt"`
	SecondFactor       bool         `json:"secondFactor"`
	SecondFactorLocked bool         `json:"secondFactorLocked"`
	BlockedUntil       string       `json:"blockedUntil"` // too many wrong passwords; empty when not blocked
	HasPassword        bool         `json:"hasPassword"`
	PeeringDB          bool         `json:"peeringdb"` // can sign in with PeeringDB
	Staff              bool         `json:"staff"`     // an operator somewhere
	Shared             bool         `json:"shared"`
	LastLoginAt        *string      `json:"lastLoginAt"`
	Memberships        []Membership `json:"memberships"`
	Version            int64        `json:"version"` // see fresh
}

// Parameters: ?1 the time, ?2 the member a manager is held to, or 0.
var (
	peopleVisible = `(?2 = 0 OR (ms.member_id = ?2 AND ms.role <> 'operator'))`
	peopleColumns = `u.id, u.username, u.name, u.email, coalesce(u.phone,''), u.disabled, ` + peopleReads("u") + `, u.created_at,
	coalesce(t.enabled,0), coalesce(t.enabled = 1 AND t.failures >= 5, 0), coalesce(CASE WHEN l.blocked_until > ?1 THEN l.blocked_until END, ''), u.password_hash <> '', u.peeringdb_id IS NOT NULL,
	EXISTS (SELECT 1 FROM memberships WHERE user_id = u.id AND role = 'operator'), (SELECT count(*) FROM memberships WHERE user_id = u.id) > (SELECT count(*) FROM memberships ms WHERE ms.user_id = u.id AND ` + peopleVisible + `),
	(SELECT max(ms.last_login_at) FROM memberships ms WHERE ms.user_id = u.id AND ` + peopleVisible + `) AS last_login,
	(SELECT json_group_array(json(o)) FROM (SELECT json_object('id', ms.id, 'memberId', m.id, 'memberName', m.display_name, 'role', ms.role, 'lastLoginAt', ms.last_login_at, 'fromPeeringdb', json(iif(ms.source = 'peeringdb', 'true', 'false'))) AS o
		FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id AND ` + peopleVisible + ` ORDER BY m.display_name)), u.version`
	peopleFrom = ` FROM users u LEFT JOIN totp t ON t.user_id = u.id LEFT JOIN login_throttle l ON l.username = u.username
	WHERE (?2 = 0 OR EXISTS (SELECT 1 FROM memberships ms WHERE ms.user_id = u.id AND ` + peopleVisible + `))`
)

func (u *User) scan(row interface{ Scan(...any) error }) error {
	var memberships string
	if err := row.Scan(&u.ID, &u.Username, &u.Name, &u.Email, &u.Phone, &u.Disabled, &u.Language, &u.CreatedAt, &u.SecondFactor, &u.SecondFactorLocked, &u.BlockedUntil, &u.HasPassword, &u.PeeringDB,
		&u.Staff, &u.Shared, &u.LastLoginAt, &memberships, &u.Version); err != nil {
		return err
	}
	return json.Unmarshal([]byte(memberships), &u.Memberships)
}

// peopleGet hides accounts a manager has nothing to do with behind "not
// found", so ids cannot be used to find out who else exists.
func (a *API) peopleGet(ctx context.Context, q peopleQuerier, id int64) (u User, err error) {
	err = u.scan(q.QueryRowContext(ctx, `SELECT `+peopleColumns+peopleFrom+` AND u.id = ?3`, peopleStamp(a.peopleNow()), peopleScope(identity.From(ctx)), id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("User")
	}
	return u, err
}

func (a *API) peopleList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"name": "lower(coalesce(nullif(u.name,''), u.username))", "username": "u.username", "lastLogin": "last_login", "created": "u.created_at"}, "name")
	v := r.URL.Query()
	member, _ := strconv.ParseInt(v.Get("member"), 10, 64)
	where := peopleFrom + `
		AND (u.username LIKE ?3 ESCAPE '\' OR u.name LIKE ?3 ESCAPE '\' OR u.email LIKE ?3 ESCAPE '\'
			OR (?2 = 0 AND EXISTS (SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id AND (m.name LIKE ?3 ESCAPE '\' OR m.display_name LIKE ?3 ESCAPE '\'))))
		AND (?4 = '' OR EXISTS (SELECT 1 FROM memberships ms WHERE ms.user_id = u.id AND ms.role = ?4 AND ` + peopleVisible + `))
		AND (?5 = 0 OR EXISTS (SELECT 1 FROM memberships ms WHERE ms.user_id = u.id AND ms.member_id = ?5 AND ` + peopleVisible + `))
		AND CASE ?6 WHEN 'locked' THEN l.blocked_until > ?1 OR (t.enabled = 1 AND t.failures >= 5) WHEN 'disabled' THEN u.disabled = 1 WHEN 'single' THEN coalesce(t.enabled,0) = 0
			WHEN 'never' THEN NOT EXISTS (SELECT 1 FROM memberships ms WHERE ms.user_id = u.id AND ms.last_login_at IS NOT NULL AND ` + peopleVisible + `) ELSE 1 END`
	args := []any{peopleStamp(a.peopleNow()), peopleScope(identity.From(ctx)), q.Search, v.Get("role"), member, v.Get("state")}
	page := Page[User]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT `+peopleColumns+where+` ORDER BY `+q.Order+`, u.id LIMIT ?7 OFFSET ?8`, append(args, q.Limit, q.Offset)...)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, u *User) error { return u.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) peopleShow(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	u, err := a.peopleGet(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, u)
}

// peopleMemberOptions feeds the member picker.
func (a *API) peopleMemberOptions(w http.ResponseWriter, r *http.Request) error {
	type option struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		ASN      *int64 `json:"asn"`
		Internal bool   `json:"internal"`
	}
	q := parseList(r, map[string]string{"name": "display_name"}, "name")
	rs, err := a.DB.QueryContext(r.Context(), `SELECT id, display_name, asn, kind = 'internal' FROM members WHERE display_name LIKE ?1 ESCAPE '\' OR name LIKE ?1 ESCAPE '\' OR short_name LIKE ?1 ESCAPE '\' OR 'AS' || asn LIKE ?1 ESCAPE '\'
		ORDER BY kind = 'internal' DESC, display_name COLLATE NOCASE, id LIMIT ?2`, q.Search, q.Limit)
	items, err := collect(rs, err, func(rs *sql.Rows, o *option) error { return rs.Scan(&o.ID, &o.Name, &o.ASN, &o.Internal) })
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, Page[option]{Items: items, Total: len(items)})
}

const (
	peopleAccessLife = 3 * 24 * time.Hour // long enough to survive a weekend
	peopleResetLife  = 12 * time.Hour
)

var errPeopleTooSoon = &httpx.Error{Status: 429, Code: "too_soon", Message: "A message was sent moments ago. Wait a minute before sending another"}

// peopleJustSent holds back a second message for a minute. A time in the future
// comes from a clock that ran ahead and holds nothing back.
func peopleJustSent(at string, now time.Time) bool {
	return at > peopleStamp(now.Add(-time.Minute)) && at <= peopleStamp(now)
}

// peopleNewReset stores a link that lets its holder choose a password. Several
// may be open at once, so that asking for one does not void the one already on
// its way, but not so many that they flood a mailbox. Links whose mail never
// left, because none is set up or the mail server was away for too long, flood
// nothing.
func (a *API) peopleNewReset(ctx context.Context, tx *sql.Tx, user int64, life time.Duration) (string, error) {
	now := a.peopleNow()
	if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ? AND expires_at <= ?`, user, peopleStamp(now)); err != nil {
		return "", err
	}
	var open int
	var last string
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(created_at) FILTER (WHERE created_at <= ?2),'') FROM password_resets p WHERE user_id = ?1 AND EXISTS (SELECT 1 FROM outbox_links WHERE kind = 'password' AND digest = p.digest) AND NOT EXISTS (SELECT 1 FROM outbox_links l JOIN outbox_recipients r ON r.mail_id = l.mail_id
		WHERE l.kind = 'password' AND l.digest = p.digest AND r.status IN ('failed','cancelled') AND r.reason <> 'refused')`, user, peopleStamp(now)).Scan(&open, &last); err != nil {
		return "", err
	}
	if open >= 5 || peopleJustSent(last, now) {
		return "", errPeopleTooSoon
	}
	token, digest, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO password_resets (digest, user_id, created_at, expires_at) VALUES (?,?,?,?)`, digest, user, peopleStamp(now), peopleStamp(now.Add(life)))
	return token, err
}

// Links carry the token after "#". Browsers never send that part, so it does
// not end up in the logs of a proxy.
func (a *API) peopleResetLink(token string) string { return a.BaseURL + "/password/reset#" + token }

// peopleAccessLetter goes to somebody whose account is new. Who knows it already,
// by a password, through PeeringDB or from an earlier visit, gets another letter:
// news of an account they know would look like a trap.
func (a *API) peopleAccessLetter(ctx context.Context, u User, member, token string) peopleLetter {
	kind, by := "access", ""
	if u.HasPassword || u.PeeringDB || u.LastLoginAt != nil {
		kind = "renew"
	}
	if me := identity.From(ctx); me.Role != identity.Operator {
		by = cmp.Or(me.Name, me.Username)
	}
	return peopleLetter{To: u.Email, Language: u.Language, Kind: kind, Links: []outbox.Link{{Kind: outbox.Password, Digest: auth.Digest(token)}}, Life: peopleAccessLife,
		Data: map[string]any{"Username": u.Username, "HasPassword": u.HasPassword, "Member": member, "By": by, "Link": a.peopleResetLink(token), "Days": int(peopleAccessLife.Hours() / 24)}}
}

// peopleCheckRole keeps the operator role inside the exchange's own member.
func peopleCheckRole(ctx context.Context, tx *sql.Tx, member int64, role identity.Role) error {
	bad := func(field, code string) error { return httpx.Invalid(map[string]string{field: code}) }
	if role != identity.Viewer && role != identity.Manager && role != identity.Operator {
		return bad("role", map[bool]string{true: "required", false: "invalid"}[role == ""])
	}
	var kind string
	var leaving bool
	err := tx.QueryRowContext(ctx, `SELECT kind, left_on IS NOT NULL FROM members WHERE id = ?`, member).Scan(&kind, &leaving)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return bad("memberId", "required")
	case err != nil:
		return err
	case role == identity.Operator && kind != "internal":
		return bad("role", "operator_internal")
	case role == identity.Operator && leaving: // see validate in members_model.go
		return bad("role", "operator_leaving")
	}
	return nil
}

// peopleKeepOperator refuses a change that would leave nobody to run the
// exchange. Call it after the change, inside the same transaction.
func (a *API) peopleKeepOperator(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memberships ms JOIN users u ON u.id = ms.user_id JOIN members m ON m.id = ms.member_id WHERE ms.role = 'operator' AND u.disabled = 0 AND `+identity.Usable,
		peopleStamp(a.peopleNow())).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return &httpx.Error{Status: 409, Code: "last_operator", Message: "At least one active operator must remain"}
	}
	return nil
}

var (
	errPeopleStaff  = &httpx.Error{Status: 403, Code: "operator_account", Message: "This account belongs to the exchange. Only operators can change it"}
	errPeopleOwn    = &httpx.Error{Status: 409, Code: "own_account", Message: "Ask another operator or manager to do this to your own account"}
	errPeopleShared = &httpx.Error{Status: 409, Code: "shared_account", Message: "This account is also used for other members, so only the exchange can do that"}
)

// peopleManage loads a user the caller may change. Managers never get to
// touch an operator's account, even one linked to their own member.
func (a *API) peopleManage(ctx context.Context, q peopleQuerier, id int64) (User, error) {
	u, err := a.peopleGet(ctx, q, id)
	if err == nil && peopleScope(identity.From(ctx)) != 0 && u.Staff {
		err = errPeopleStaff
	}
	return u, err
}

type peopleInput struct {
	Username, Name, Email, Phone, Language string
}

func (in *peopleInput) validate(c check) {
	c.peopleUsername(&in.Username)
	c.line("name", &in.Name, true, 255)
	c.line("phone", &in.Phone, false, 64)
	c.peopleEmail(&in.Email)
	c.peopleLanguage(in.Language)
}

func (a *API) peopleCreate(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		peopleInput
		MemberID int64
		Role     identity.Role
		Disabled bool
		Separate bool // make another account although the address is known
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	in.validate(c)
	if in.MemberID < 1 {
		c["memberId"] = "required"
	}
	if in.Role == "" {
		c["role"] = "required"
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	var u User
	ticket := peopleTicket{why: "none"}
	err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := peopleCheckRole(ctx, tx, in.MemberID, in.Role); err != nil {
			return err
		}
		if !in.Separate {
			type known struct {
				ID       int64  `json:"id"`
				Username string `json:"username"`
				Name     string `json:"name"`
			}
			rs, err := tx.QueryContext(ctx, `SELECT id, username, name FROM users WHERE email = ? COLLATE NOCASE ORDER BY username LIMIT 20`, in.Email)
			found, err := collect(rs, err, func(rs *sql.Rows, k *known) error { return rs.Scan(&k.ID, &k.Username, &k.Name) })
			if err != nil {
				return err
			}
			if len(found) > 0 {
				return &httpx.Error{Status: 409, Code: "email_known", Message: "An account with this address exists already", Details: found}
			}
		}
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO users (username, name, email, phone, disabled, default_member_id, prefs) VALUES (?,?,?,nullif(?,''),?,?,json_object('language',?)) RETURNING id`,
			in.Username, in.Name, in.Email, in.Phone, in.Disabled, in.MemberID, in.Language).Scan(&id)
		if err != nil {
			return taken(err, "users.username", "username")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (user_id, member_id, role) VALUES (?,?,?)`, id, in.MemberID, in.Role); err != nil {
			return err
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if !in.Disabled {
			token, err := a.peopleNewReset(ctx, tx, id, peopleAccessLife)
			if err != nil {
				return err
			}
			if ticket, err = a.peopleQueue(ctx, tx, a.peopleAccessLetter(ctx, u, u.Memberships[0].MemberName, token)); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "create", "user", id, in.MemberID, u.Username, nil, u)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		User User `json:"user"`
		peopleDelivery
	}{u, a.peopleDeliver(ctx, ticket)})
}

// peopleUpdate does not decide whether the account is blocked: that has its own
// action, so that no form can undo it in passing.
func (a *API) peopleUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		peopleInput
		Version int64 // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	var old, u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if old, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if err := fresh(ctx, tx, "user", id, in.Version, old.Version, old); err != nil {
			return err
		}
		c := check{}
		in.validate(c)
		// Imported names may break today's rules. They stay valid until changed.
		if in.Username == strings.ToLower(old.Username) {
			delete(c, "username")
			in.Username = old.Username
		}
		if strings.EqualFold(in.Email, old.Email) {
			delete(c, "email")
			in.Email = old.Email
		}
		if in.Name == old.Name {
			delete(c, "name")
		}
		if in.Phone == old.Phone {
			delete(c, "phone")
		}
		own := me.UserID == id || me.ActorID == id
		if own && in.Email != old.Email {
			c["email"] = "own_account" // the account page asks for the password first
		}
		if err := c.err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET username = ?1, name = ?2, email = ?3, phone = nullif(?4,''), prefs = json_set(prefs, '$.language', ?5), follows_peeringdb = follows_peeringdb AND name = ?2 AND email = ?3, updated_at = ?6 WHERE id = ?7`,
			in.Username, in.Name, in.Email, in.Phone, in.Language, peopleStamp(a.peopleNow()), id); err != nil {
			return taken(err, "users.username", "username")
		}
		if in.Email != old.Email {
			// Links already sent to the old address must stop working.
			if err := peopleDropLinks(ctx, tx, id); err != nil {
				return err
			}
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if u.Email != old.Email {
			if err := a.peopleTell(ctx, tx, peopleLetter{To: old.Email, Language: u.Language, Kind: "moved", Data: map[string]any{"Username": u.Username}}); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "update", "user", id, 0, u.Username, old, u)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, u)
}

func peopleDropLinks(ctx context.Context, tx *sql.Tx, user int64) error {
	for _, q := range []string{`DELETE FROM password_resets WHERE user_id = ?`, `DELETE FROM email_changes WHERE user_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, user); err != nil {
			return err
		}
	}
	return nil
}

// peopleBlock ends every session of the account and keeps it from signing in,
// or lets it in again. Saying it twice changes nothing.
func (a *API) peopleBlock(blocked bool) httpx.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		withdraw, err := peopleWithdrawals(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		me := identity.From(ctx)
		var u User
		err = a.tx(ctx, func(tx *sql.Tx) error {
			if u, err = a.peopleGet(ctx, tx, id); err != nil {
				return err
			}
			if blocked {
				if me.UserID == id || me.ActorID == id {
					return errPeopleOwn
				}
				if err := a.peopleWithdraw(ctx, tx, id, withdraw); err != nil {
					return err
				}
			}
			if u.Disabled == blocked {
				return nil
			}
			old, action := u, "unblock"
			if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled = ?, updated_at = ? WHERE id = ?`, blocked, peopleStamp(a.peopleNow()), id); err != nil {
				return err
			}
			if blocked {
				action = "block"
				if _, err := peopleEndAll(ctx, tx, id, ""); err != nil {
					return err
				}
				if err := a.peopleKeepOperator(ctx, tx); err != nil {
					return err
				}
			}
			if u, err = a.peopleGet(ctx, tx, id); err != nil {
				return err
			}
			return audit(ctx, tx, action, "user", id, 0, u.Username, old, u)
		})
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, u)
	}
}

func (a *API) peopleDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	withdraw, err := peopleWithdrawals(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		u, err := a.peopleManage(ctx, tx, id)
		if err != nil {
			return err
		}
		if me.UserID == id || me.ActorID == id {
			return errPeopleOwn
		}
		if peopleScope(me) != 0 && u.Shared {
			return errPeopleShared
		}
		if err := a.peopleWithdraw(ctx, tx, id, withdraw); err != nil {
			return err
		}
		if err := pdbKeepAway(ctx, tx, id, 0, ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		if err := a.peopleKeepOperator(ctx, tx); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "user", id, peopleScope(me), u.Username, u, nil)
	}))
}

// peopleUnlock lifts what wrong passwords and codes have set. Managers can only
// lift the second kind: the first ends by itself within minutes, and a manager
// who could reset it at will could also keep guessing.
func (a *API) peopleUnlock(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := a.peopleManage(ctx, tx, id)
		if err != nil {
			return err
		}
		if scope := peopleScope(identity.From(ctx)); scope == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM login_throttle WHERE username = ?`, old.Username); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM app_password_throttle WHERE username = ?`, old.Username); err != nil {
				return err
			}
		} else if old.Shared {
			return errPeopleShared
		}
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET failures = 0, notified_at = NULL WHERE user_id = ?`, id); err != nil {
			return err
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "unlock", "user", id, peopleScope(identity.From(ctx)), u.Username, old, u)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, u)
}

// peopleAccessMail sends a link to choose a password, for people who lost the
// first message or cannot sign in.
func (a *API) peopleAccessMail(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var ticket peopleTicket
	err = a.tx(ctx, func(tx *sql.Tx) error {
		u, err := a.peopleManage(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.Disabled {
			return &httpx.Error{Status: 409, Code: "disabled", Message: "This account is disabled"}
		}
		token, err := a.peopleNewReset(ctx, tx, id, peopleAccessLife)
		if err != nil {
			return err
		}
		// Staff help somebody who cannot get in. A change of address that is still
		// waiting may be the reason: confirming it would void this very link.
		if _, err := tx.ExecContext(ctx, `DELETE FROM email_changes WHERE user_id = ?`, id); err != nil {
			return err
		}
		member := ""
		if len(u.Memberships) == 1 {
			member = u.Memberships[0].MemberName
		}
		if ticket, err = a.peopleQueue(ctx, tx, a.peopleAccessLetter(ctx, u, member, token)); err != nil {
			return err
		}
		return audit(ctx, tx, "access_mail", "user", id, peopleScope(identity.From(ctx)), u.Username, nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, a.peopleDeliver(ctx, ticket))
}

func (a *API) peopleDropSecondFactor(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := a.peopleGet(ctx, tx, id)
		if err != nil {
			return err
		}
		if me := identity.From(ctx); me.UserID == id || me.ActorID == id {
			return errPeopleOwn // the account page asks for the password and a code
		}
		if err := peopleClearSecondFactor(ctx, tx, id); err != nil {
			return err
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if err := a.peopleNotice(ctx, tx, id, "totp-off", nil); err != nil {
			return err
		}
		return audit(ctx, tx, "second_factor_removed", "user", id, 0, u.Username, old, u)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, u)
}

func peopleClearSecondFactor(ctx context.Context, tx *sql.Tx, user int64) error {
	for _, q := range []string{`DELETE FROM totp WHERE user_id = ?`, `DELETE FROM recovery_codes WHERE user_id = ?`,
		// Otherwise sessions that passed the old check would skip the next one.
		`UPDATE sessions SET second_factor = 0 WHERE user_id = ? AND actor_id IS NULL`} {
		if _, err := tx.ExecContext(ctx, q, user); err != nil {
			return err
		}
	}
	return nil
}

// Memberships -----------------------------------------------------------------

func (a *API) peopleAddMembership(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		MemberID int64
		Role     identity.Role
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if _, err := a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if err := peopleCheckRole(ctx, tx, in.MemberID, in.Role); err != nil {
			return err
		}
		m := Membership{MemberID: in.MemberID, Role: in.Role}
		if err := tx.QueryRowContext(ctx, `INSERT INTO memberships (user_id, member_id, role) VALUES (?,?,?) RETURNING id, (SELECT display_name FROM members WHERE id = member_id)`, id, in.MemberID, in.Role).Scan(&m.ID, &m.MemberName); err != nil {
			return taken(err, "memberships.user_id", "memberId")
		}
		if u, err = a.peopleGet(ctx, tx, id); err != nil {
			return err
		}
		if !u.Disabled {
			if err := a.peopleNotice(ctx, tx, id, "added", map[string]any{"Member": m.MemberName}); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "create", "membership", m.ID, in.MemberID, u.Username+" @ "+m.MemberName, nil, m)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, u)
}

// peopleMembership finds a membership the caller may change, with its user.
func (a *API) peopleMembership(ctx context.Context, tx *sql.Tx, id int64) (Membership, User, error) {
	var user int64
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM memberships WHERE id = ?`, id).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return Membership{}, User{}, httpx.NotFound("Membership")
	}
	if err != nil {
		return Membership{}, User{}, err
	}
	u, err := a.peopleManage(ctx, tx, user)
	// The list holds only what the caller may see, so look there before
	// saying anything else about the account.
	at := slices.IndexFunc(u.Memberships, func(m Membership) bool { return m.ID == id })
	if at < 0 && (err == nil || err == errPeopleStaff) {
		err = httpx.NotFound("Membership")
	}
	if err != nil {
		return Membership{}, User{}, err
	}
	return u.Memberships[at], u, nil
}

// peopleKeepManager stops managers from leaving their member without one.
func peopleKeepManager(ctx context.Context, tx *sql.Tx, member int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ? AND ms.role IN ('manager','operator') AND u.disabled = 0`, member).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return &httpx.Error{Status: 409, Code: "last_manager", Message: "Make someone else a manager first"}
	}
	return nil
}

func (a *API) peopleChangeRole(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	withdraw, err := peopleWithdrawals(r)
	if err != nil {
		return err
	}
	var in struct{ Role identity.Role }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	var u User
	err = a.tx(ctx, func(tx *sql.Tx) error {
		m, before, err := a.peopleMembership(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Role == identity.Operator && me.Role != identity.Operator {
			return &httpx.Error{Status: 403, Code: "forbidden", Message: "Only operators can do that"}
		}
		if err := peopleCheckRole(ctx, tx, m.MemberID, in.Role); err != nil {
			return err
		}
		if err := a.peopleWithdraw(ctx, tx, before.ID, withdraw); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE memberships SET role = ? WHERE id = ?`, in.Role, id); err != nil {
			return err
		}
		if err := a.peopleAfterRoleLoss(ctx, tx, before.ID, m, in.Role); err != nil {
			return err
		}
		if in.Role == identity.Viewer {
			if err := pdbKeepAway(ctx, tx, before.ID, m.MemberID, in.Role); err != nil {
				return err
			}
		}
		if u, err = a.peopleGet(ctx, tx, before.ID); err != nil {
			return err
		}
		next := m
		next.Role = in.Role
		return audit(ctx, tx, "update", "membership", id, m.MemberID, u.Username+" @ "+m.MemberName, m, next)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, u)
}

// peopleAfterRoleLoss applies the rules shared by a lower role and a removed
// membership; role is empty for the latter.
func (a *API) peopleAfterRoleLoss(ctx context.Context, tx *sql.Tx, user int64, m Membership, role identity.Role) error {
	if m.Role == identity.Operator && role != identity.Operator {
		if err := a.peopleKeepOperator(ctx, tx); err != nil {
			return err
		}
		// They may be acting as someone right now, which only operators may.
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE actor_id = ?1 AND NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = ?1 AND role = 'operator')`, user); err != nil {
			return err
		}
	}
	if identity.From(ctx).UserID == user && m.Role == identity.Manager && role != identity.Manager && role != identity.Operator {
		return peopleKeepManager(ctx, tx, m.MemberID)
	}
	return nil
}

func (a *API) peopleRemoveMembership(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	withdraw, err := peopleWithdrawals(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		m, u, err := a.peopleMembership(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(u.Memberships) == 1 && !u.Shared {
			// An account without a member cannot sign in and would only linger.
			return &httpx.Error{Status: 409, Code: "last_membership", Message: "This is the only member of the account. Delete the account instead"}
		}
		if err := a.peopleWithdraw(ctx, tx, u.ID, withdraw); err != nil {
			return err
		}
		if err := pdbKeepAway(ctx, tx, u.ID, m.MemberID, ""); err != nil {
			return err
		}
		if err := peopleDropMembership(ctx, tx, u.ID, m.MemberID); err != nil {
			return err
		}
		if err := a.peopleAfterRoleLoss(ctx, tx, u.ID, m, ""); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "membership", id, m.MemberID, u.Username+" @ "+m.MemberName, m, nil)
	}))
}

// peopleDropMembership also ends the sessions that act for the member.
func peopleDropMembership(ctx context.Context, tx *sql.Tx, user, member int64) error {
	for _, q := range []string{`DELETE FROM memberships WHERE user_id = ? AND member_id = ?`, `UPDATE users SET default_member_id = NULL WHERE id = ? AND default_member_id = ?`, `DELETE FROM sessions WHERE user_id = ? AND member_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, user, member); err != nil {
			return err
		}
	}
	return nil
}

// Acting as someone -------------------------------------------------------------

func (a *API) peopleActAs(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		MemberID int64
		Reason   string
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if c.line("reason", &in.Reason, true, 255); in.MemberID < 1 {
		c["memberId"] = "required"
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		if me.UserID == id {
			return errPeopleOwn
		}
		u, err := a.peopleGet(ctx, tx, id)
		if err != nil {
			return err
		}
		var usable bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = ? AND ms.member_id = ? AND `+identity.Usable+`)`,
			id, in.MemberID, peopleStamp(a.peopleNow())).Scan(&usable); err != nil {
			return err
		}
		if u.Disabled || !usable {
			return &httpx.Error{Status: 409, Code: "cannot_act", Message: "This account cannot sign in for that member, so nobody can act as it"}
		}
		if err := a.ID.ActAs(ctx, tx, me, id, in.MemberID); err != nil {
			return err
		}
		both := identity.With(ctx, &identity.Principal{UserID: id, ActorID: me.UserID})
		return audit(both, tx, "act_as", "user", id, in.MemberID, u.Username+": "+in.Reason, nil, nil)
	}))
}

func (a *API) peopleStopActing(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	me := identity.From(ctx)
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		if err := a.ID.StopActing(ctx, tx, me); err != nil {
			return err
		}
		return audit(ctx, tx, "act_as_end", "user", me.UserID, me.MemberID, me.Username, nil, nil)
	}))
}
