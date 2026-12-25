package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// Account is what people see and change about themselves.
type Account struct {
	Username        string          `json:"username"`
	Name            string          `json:"name"`
	Email           string          `json:"email"`
	PendingEmail    string          `json:"pendingEmail"` // waits for a click in that mailbox
	Phone           string          `json:"phone"`
	Language        string          `json:"language"`
	CreatedAt       string          `json:"createdAt"`
	DefaultMemberID *int64          `json:"defaultMemberId"`
	SecondFactor    bool            `json:"secondFactor"`
	RecoveryLeft    int             `json:"recoveryLeft"`
	HasPassword     bool            `json:"hasPassword"` // false: created by a sign-in with PeeringDB
	PeeringDB       bool            `json:"peeringdb"`   // connected to an account there
	Members         []AccountMember `json:"members"`
	Version         int64           `json:"version"` // see fresh
}

type AccountMember struct {
	ID          int64         `json:"id"`
	Name        string        `json:"name"`
	Role        identity.Role `json:"role"`
	Usable      bool          `json:"usable"` // false once suspended or gone
	LastLoginAt *string       `json:"lastLoginAt"`
}

func (a *API) peopleLoadAccount(ctx context.Context, q peopleQuerier, id int64) (out Account, err error) {
	now := a.peopleNow()
	var members string
	err = q.QueryRowContext(ctx, `SELECT u.username, u.name, u.email, coalesce((SELECT email FROM email_changes WHERE user_id = u.id AND expires_at > ?2), ''), coalesce(u.phone,''), `+peopleReads("u")+`, u.created_at, u.default_member_id,
		coalesce((SELECT enabled FROM totp WHERE user_id = u.id), 0), (SELECT count(*) FROM recovery_codes WHERE user_id = u.id AND used_at IS NULL), u.password_hash <> '', u.peeringdb_id IS NOT NULL,
		(SELECT json_group_array(json(o)) FROM (SELECT json_object('id', m.id, 'name', m.display_name, 'role', ms.role, 'usable', json(CASE WHEN m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= `+settings.DayAt(`?2`)+`) THEN 'true' ELSE 'false' END), 'lastLoginAt', ms.last_login_at) AS o
			FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id ORDER BY m.display_name COLLATE NOCASE)), u.version
		FROM users u WHERE u.id = ?1`, id, peopleStamp(now)).
		Scan(&out.Username, &out.Name, &out.Email, &out.PendingEmail, &out.Phone, &out.Language, &out.CreatedAt, &out.DefaultMemberID, &out.SecondFactor, &out.RecoveryLeft, &out.HasPassword, &out.PeeringDB, &members, &out.Version)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal([]byte(members), &out.Members)
}

func (a *API) peopleAccount(w http.ResponseWriter, r *http.Request) error {
	out, err := a.peopleLoadAccount(r.Context(), a.DB, identity.From(r.Context()).UserID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// peopleChange runs one change to the caller's own account and logs it. The
// session is looked up again: a new password ends every session, and nothing that
// was asked for with the old one may still go through afterwards.
func (a *API) peopleChange(ctx context.Context, action string, fn func(*sql.Tx, int64) error) (out Account, err error) {
	id, session := identity.From(ctx).UserID, identity.From(ctx).SessionDigest()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE digest = ?)`, session).Scan(&open); err != nil {
			return err
		}
		if !open {
			return identity.ErrSignedOut
		}
		old, err := a.peopleLoadAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fn(tx, id); err != nil {
			return err
		}
		if out, err = a.peopleLoadAccount(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "user", id, 0, out.Username, old, out)
	})
	return out, err
}

func (a *API) peopleSaveProfile(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name, Phone, Language string
		DefaultMemberID       *int64
		Version               int64
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("name", &in.Name, true, 255)
	c.line("phone", &in.Phone, false, 64)
	c.peopleLanguage(in.Language)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	out, err := a.peopleChange(ctx, "update", func(tx *sql.Tx, id int64) error {
		// Operators edit the same person.
		cur, err := a.peopleLoadAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "user", id, in.Version, cur.Version, cur); err != nil {
			return err
		}
		if in.DefaultMemberID != nil {
			var linked bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE user_id = ? AND member_id = ?)`, id, *in.DefaultMemberID).Scan(&linked); err != nil {
				return err
			}
			if !linked {
				return httpx.Invalid(map[string]string{"defaultMemberId": "invalid"})
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET name = ?1, phone = nullif(?2,''), prefs = json_set(prefs, '$.language', ?3), default_member_id = ?4, follows_peeringdb = follows_peeringdb AND name = ?1, updated_at = ?5 WHERE id = ?6`,
			in.Name, in.Phone, in.Language, in.DefaultMemberID, peopleStamp(a.peopleNow()), id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) peopleSaveUsername(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Username, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.peopleUsername(&in.Username)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.ID.ConfirmPassword(ctx, identity.From(ctx), in.Password); err != nil {
		return err
	}
	out, err := a.peopleChange(ctx, "update", func(tx *sql.Tx, id int64) error {
		_, err := tx.ExecContext(ctx, `UPDATE users SET username = ?, updated_at = ? WHERE id = ?`, in.Username, peopleStamp(a.peopleNow()), id)
		return taken(err, "users.username", "username")
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) peopleSavePassword(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password, NewPassword string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	var email string
	if err := a.DB.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, me.UserID).Scan(&email); err != nil {
		return err
	}
	code := identity.CheckNewPassword(in.NewPassword, me.Username, email)
	if code == "" && in.NewPassword == in.Password {
		code = "same_password"
	}
	if code != "" {
		return httpx.Invalid(map[string]string{"newPassword": code})
	}
	if err := a.ID.ConfirmPassword(ctx, me, in.Password); err != nil {
		return err
	}
	if err := a.peopleCheckPassword(ctx, "newPassword", in.NewPassword, me.Username, email); err != nil {
		return err
	}
	hash, err := auth.Hash(ctx, in.NewPassword)
	if err != nil {
		return err
	}
	if _, err := a.peopleChange(ctx, "password", func(tx *sql.Tx, id int64) error {
		if err := a.peopleStorePassword(ctx, tx, id, me.Username, hash, me.SessionDigest()); err != nil {
			return err
		}
		return a.peopleTellPassword(ctx, tx, id, a.ID.ClientIP(r))
	}); err != nil {
		return err
	}
	a.post().Soon()
	return peopleNoContent(w, nil)
}

const peopleEmailLife = 24 * time.Hour

// peopleRequestEmail asks the new mailbox to confirm. Until then nothing
// changes, so a typing mistake cannot lock anybody out.
func (a *API) peopleRequestEmail(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if c.peopleEmail(&in.Email); c.err() != nil {
		return c.err()
	}
	ctx := r.Context()
	me := identity.From(ctx)
	old, err := a.peopleLoadAccount(ctx, a.DB, me.UserID)
	if err != nil {
		return err
	}
	if strings.EqualFold(old.Email, in.Email) {
		return httpx.Invalid(map[string]string{"email": "same_email"})
	}
	if err := a.ID.ConfirmPassword(ctx, me, in.Password); err != nil {
		return err
	}
	token, digest, err := auth.NewToken()
	if err != nil {
		return err
	}
	now := a.peopleNow()
	var ticket, notice peopleTicket
	out, err := a.peopleChange(ctx, "update", func(tx *sql.Tx, id int64) error {
		n, err := peopleAffected(tx.ExecContext(ctx, `INSERT INTO email_changes (user_id, digest, email, created_at, expires_at) VALUES (?1,?2,?3,?4,?5)
			ON CONFLICT (user_id) DO UPDATE SET digest = ?2, email = ?3, created_at = ?4, expires_at = ?5 WHERE created_at <= ?6 OR created_at > ?4`, id, digest, in.Email, peopleStamp(now), peopleStamp(now.Add(peopleEmailLife)), peopleStamp(now.Add(-time.Minute))))
		if err == nil && n == 0 {
			err = errPeopleTooSoon
		}
		if err != nil {
			return err
		}
		ticket, err = a.peopleQueue(ctx, tx, peopleLetter{To: in.Email, Language: old.Language, Kind: "confirm", Links: []outbox.Link{{Kind: outbox.Address, Digest: digest}}, Life: peopleEmailLife,
			Data: map[string]any{"Username": old.Username, "Link": a.BaseURL + "/email/confirm#" + token, "Hours": int(peopleEmailLife.Hours())}})
		if err == nil && ticket.why == "off" {
			err = peopleMailError(mail.ErrNotConfigured)
		}
		if err != nil {
			return err
		}
		// Said before anything has moved: afterwards mail no longer comes here.
		notice, err = a.peopleQueue(ctx, tx, peopleLetter{To: old.Email, Language: old.Language, Kind: "moving", Data: map[string]any{"Username": old.Username, "HasPassword": old.HasPassword, "Hours": int(peopleEmailLife.Hours())}})
		return err
	})
	if err != nil && ticket.why == "off" {
		// Somebody at the exchange can change the address instead.
		contact, err := a.peopleContact(ctx)
		if err != nil {
			return err
		}
		return &httpx.Error{Status: 409, Code: "mail_off", Message: "This site cannot send mail. Ask the exchange to change the address", Details: contact}
	}
	if err != nil {
		return err
	}
	if how := a.peopleDeliver(ctx, ticket).Mail; how == "failed" || how == "refused" {
		// Nobody will ever get that link, so do not leave the change waiting.
		if err := a.tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM email_changes WHERE digest = ?`, digest); err != nil {
				return err
			}
			// The person has been told, so it need not appear among failed mail.
			_, err := tx.ExecContext(ctx, `DELETE FROM outbox_mails WHERE id IN (?,?)`, ticket.id, notice.id)
			return err
		}); err != nil {
			return err
		}
		if how == "refused" {
			return httpx.Invalid(map[string]string{"email": "refused"})
		}
		return &httpx.Error{Status: 502, Code: "mail_failed", Message: "The message could not be sent"}
	}
	a.post().Soon()
	return httpx.JSON(w, 200, out)
}

func (a *API) peopleCancelEmail(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	out, err := a.peopleChange(ctx, "update", func(tx *sql.Tx, id int64) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM email_changes WHERE user_id = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// Sessions --------------------------------------------------------------------

// Session is one signed-in browser. Its id is a part of the stored digest,
// which cannot be turned back into the cookie.
type Session struct {
	ID         string `json:"id"`
	Current    bool   `json:"current"`
	UserAgent  string `json:"userAgent"`
	IP         string `json:"ip"`
	MemberName string `json:"memberName"`
	Remember   bool   `json:"remember"`
	PeeringDB  bool   `json:"peeringdb"` // signed in there, and so without a code
	CreatedAt  string `json:"createdAt"`
	SeenAt     string `json:"seenAt"`
	ExpiresAt  string `json:"expiresAt"`
	ByStaff    bool   `json:"byStaff"`  // the exchange is acting as this person
	ActingAs   string `json:"actingAs"` // this person is acting as someone else
}

const peopleSessionID = 16

func (a *API) peopleSessions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	me := identity.From(ctx)
	rs, err := a.DB.QueryContext(ctx, `SELECT substr(s.digest, 1, ?4), s.digest = ?3, s.user_agent, s.ip, coalesce(m.display_name,''), s.remember, s.peeringdb_until IS NOT NULL, s.created_at, s.seen_at, s.expires_at,
		s.user_id = ?1 AND s.actor_id IS NOT NULL, CASE WHEN s.actor_id = ?1 THEN u.username ELSE '' END
		FROM sessions s JOIN users u ON u.id = s.user_id LEFT JOIN members m ON m.id = s.member_id WHERE (s.user_id = ?1 OR s.actor_id = ?1) AND s.expires_at > ?2 ORDER BY s.digest = ?3 DESC, s.seen_at DESC, s.digest`,
		me.UserID, peopleStamp(a.peopleNow()), me.SessionDigest(), peopleSessionID)
	items, err := collect(rs, err, func(rs *sql.Rows, s *Session) error {
		return rs.Scan(&s.ID, &s.Current, &s.UserAgent, &s.IP, &s.MemberName, &s.Remember, &s.PeeringDB, &s.CreatedAt, &s.SeenAt, &s.ExpiresAt, &s.ByStaff, &s.ActingAs)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, Page[Session]{Items: items, Total: len(items)})
}

// peopleEndSessions ends one session, or without an id all but the current one.
func (a *API) peopleEndSessions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	me := identity.From(ctx)
	sid := chi.URLParam(r, "sid")
	var ended int64
	err := a.tx(ctx, func(tx *sql.Tx) (err error) {
		if ended, err = peopleAffected(tx.ExecContext(ctx, `DELETE FROM sessions WHERE (user_id = ?1 OR actor_id = ?1) AND CASE ?2 WHEN '' THEN digest <> ?3 ELSE substr(digest, 1, ?4) = ?2 END`,
			me.UserID, sid, me.SessionDigest(), peopleSessionID)); err != nil {
			return err
		}
		if ended == 0 && sid != "" {
			return httpx.NotFound("Session")
		}
		if ended == 0 {
			return nil
		}
		return audit(ctx, tx, "end_sessions", "user", me.UserID, 0, me.Username, nil, map[string]int64{"ended": ended})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]int64{"ended": ended})
}

// Sign-in history ---------------------------------------------------------------

type SignIn struct {
	ID         int64  `json:"id"`
	At         string `json:"at"`
	IP         string `json:"ip"`
	Method     string `json:"method"`
	MemberName string `json:"memberName"`
}

func (a *API) peopleOwnLogins(w http.ResponseWriter, r *http.Request) error {
	return a.peopleLogins(w, r, identity.From(r.Context()).UserID)
}

func (a *API) peopleUserLogins(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	if _, err := a.peopleGet(r.Context(), a.DB, id); err != nil {
		return err
	}
	return a.peopleLogins(w, r, id)
}

func (a *API) peopleLogins(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"at": "e.at"}, "at")
	page := Page[SignIn]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*) FROM login_events WHERE user_id = ?`, id).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT e.id, e.at, e.ip, e.method, coalesce(m.display_name,'') FROM login_events e LEFT JOIN members m ON m.id = e.member_id WHERE e.user_id = ? ORDER BY e.at DESC, e.id DESC LIMIT ? OFFSET ?`, id, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, e *SignIn) error { return rs.Scan(&e.ID, &e.At, &e.IP, &e.Method, &e.MemberName) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// API keys --------------------------------------------------------------------

// Key is an API key without its secret, which exists only on the day it is
// made and only on the screen of the person who made it.
type Key struct {
	ID          int64         `json:"id"`
	Description string        `json:"description"`
	Identifier  string        `json:"identifier"` // empty for keys imported from an old format
	MemberID    int64         `json:"memberId"`
	MemberName  string        `json:"memberName"`
	Role        identity.Role `json:"role"`
	Networks    []string      `json:"networks"` // empty means anywhere
	LastDay     string        `json:"lastDay"`
	Expired     bool          `json:"expired"`
	CreatedAt   string        `json:"createdAt"`
	LastUsedAt  *string       `json:"lastUsedAt"`
	LastUsedIP  *string       `json:"lastUsedIp"`
}

const peopleKeySelect = `SELECT k.id, k.description, coalesce(k.identifier,''), m.id, m.display_name, ms.role, k.allowed_networks, k.expires_at, k.expires_at <= ?1, k.created_at, k.last_used_at, k.last_used_ip
	FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id JOIN members m ON m.id = ms.member_id WHERE ms.user_id = ?2`

func (k *Key) scan(row interface{ Scan(...any) error }) error {
	var networks, expires string
	if err := row.Scan(&k.ID, &k.Description, &k.Identifier, &k.MemberID, &k.MemberName, &k.Role, &networks, &expires, &k.Expired, &k.CreatedAt, &k.LastUsedAt, &k.LastUsedIP); err != nil {
		return err
	}
	k.LastDay = peopleLastDay(expires)
	return json.Unmarshal([]byte(networks), &k.Networks)
}

// peopleLastDay turns the moment a key stops working into the last day on
// which it works, which is how people read an expiry date.
func peopleLastDay(expires string) string {
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil {
		return expires
	}
	return t.Add(-time.Second).UTC().Format(time.DateOnly)
}

func (a *API) peopleKeys(w http.ResponseWriter, r *http.Request) error {
	rs, err := a.DB.QueryContext(r.Context(), peopleKeySelect+` ORDER BY k.expires_at <= ?1, k.created_at DESC, k.id DESC`, peopleStamp(a.peopleNow()), identity.From(r.Context()).UserID)
	items, err := collect(rs, err, func(rs *sql.Rows, k *Key) error { return k.scan(rs) })
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, Page[Key]{Items: items, Total: len(items)})
}

func (a *API) peopleGetKey(ctx context.Context, tx *sql.Tx, id int64) (k Key, err error) {
	err = k.scan(tx.QueryRowContext(ctx, peopleKeySelect+` AND k.id = ?3`, peopleStamp(a.peopleNow()), identity.From(ctx).UserID, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("API key")
	}
	return k, err
}

const (
	peopleMaxKeys     = 10
	peopleMaxNetworks = 20
)

// peopleNetworks accepts prefixes and single addresses and stores them in
// canonical form.
func (c check) peopleNetworks(in []string) []string {
	out := []string{}
	if len(in) > peopleMaxNetworks {
		c["networks"] = "too_many"
		return out
	}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		p, err := netip.ParsePrefix(v)
		if err != nil {
			var ip netip.Addr
			if ip, err = netip.ParseAddr(v); err == nil && ip.Zone() == "" {
				ip = ip.Unmap()
				p = netip.PrefixFrom(ip, ip.BitLen())
			}
		}
		if err != nil || !p.IsValid() || p.Addr().Is4In6() {
			c["networks"] = "network"
			return out
		}
		out = append(out, p.Masked().String())
	}
	return out
}

func (a *API) peopleCreateKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Description, LastDay string
		MemberID             int64
		Networks             []string
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("description", &in.Description, true, 255)
	networks := c.peopleNetworks(in.Networks)
	last := c.lastDay(in.LastDay, a.peopleNow())
	if err := c.err(); err != nil {
		return err
	}
	allowed, err := json.Marshal(networks)
	if err != nil {
		return err
	}
	secret, identifier, digest, err := identity.IssueKey()
	if err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	if in.MemberID == 0 {
		in.MemberID = me.MemberID
	}
	var k Key
	err = a.tx(ctx, func(tx *sql.Tx) error {
		var membership int64
		var open int
		err := tx.QueryRowContext(ctx, `SELECT ms.id, (SELECT count(*) FROM api_keys k JOIN memberships o ON o.id = k.membership_id WHERE o.user_id = ms.user_id AND k.expires_at > ?) FROM memberships ms WHERE ms.user_id = ? AND ms.member_id = ?`,
			peopleStamp(a.peopleNow()), me.UserID, in.MemberID).Scan(&membership, &open)
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.Invalid(map[string]string{"memberId": "invalid"})
		}
		if err != nil {
			return err
		}
		if open >= peopleMaxKeys {
			return &httpx.Error{Status: 409, Code: "too_many_keys", Message: "You already have ten API keys. Delete one first"}
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO api_keys (membership_id, identifier, digest, description, allowed_networks, expires_at, created_at) VALUES (?,?,?,?,?,?,?) RETURNING id`,
			membership, identifier, digest, in.Description, string(allowed), peopleStamp(last.AddDate(0, 0, 1)), peopleStamp(a.peopleNow())).Scan(&id); err != nil {
			return err
		}
		if k, err = a.peopleGetKey(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "api_key", id, k.MemberID, k.Description, nil, k)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"key": secret, "item": k})
}

func (a *API) peopleUpdateKey(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Description string
		Networks    []string
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("description", &in.Description, true, 255)
	networks := c.peopleNetworks(in.Networks)
	if err := c.err(); err != nil {
		return err
	}
	allowed, err := json.Marshal(networks)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var k Key
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := a.peopleGetKey(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET description = ?, allowed_networks = ? WHERE id = ?`, in.Description, string(allowed), id); err != nil {
			return err
		}
		if k, err = a.peopleGetKey(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "api_key", id, k.MemberID, k.Description, old, k)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, k)
}

func (a *API) peopleDeleteKey(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		k, err := a.peopleGetKey(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "api_key", id, k.MemberID, k.Description, k, nil)
	}))
}
