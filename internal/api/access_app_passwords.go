package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
)

// accessRoutes covers the application passwords of operators and the mailing
// lists. What other programs call is in accessMachine.
func (a *API) accessRoutes(operator, viewer chi.Router) {
	apps := operator.With(a.needs(fnAppPasswords))
	handle(apps, "GET", "/account/app-passwords", a.accessApps)
	handle(apps, "POST", "/account/app-passwords", peopleSelf(a.accessCreateApp))
	handle(apps, "PUT", "/account/app-passwords/{id}", peopleSelf(a.accessUpdateApp))
	handle(apps, "DELETE", "/account/app-passwords/{id}", peopleSelf(a.accessDeleteApp))
	handle(apps, "GET", "/account/app-passwords/{id}/uses", a.accessAppUses)
	a.accessListRoutes(operator, viewer)
}

// AppPassword is a password for systems that check it themselves, such as a
// RADIUS server. It opens nothing here, and only its owner sees it, once.
type AppPassword struct {
	ID           int64   `json:"id"`
	Description  string  `json:"description"`
	Kind         string  `json:"kind"`    // of the hash
	Devices      bool    `json:"devices"` // the lists for network devices carry its hash
	LastDay      string  `json:"lastDay"`
	Expired      bool    `json:"expired"`
	CreatedAt    string  `json:"createdAt"`
	LastUsedAt   *string `json:"lastUsedAt"`
	LastUsedFrom *string `json:"lastUsedFrom"`
}

const (
	accessMaxApps    = 50
	accessRemindDays = 14
	accessAppSelect  = `SELECT id, description, kind, devices, expires_at, expires_at <= ?1, created_at, last_used_at, last_used_from FROM app_passwords WHERE user_id = ?2`
)

func (p *AppPassword) scan(row interface{ Scan(...any) error }) error {
	var expires string
	err := row.Scan(&p.ID, &p.Description, &p.Kind, &p.Devices, &expires, &p.Expired, &p.CreatedAt, &p.LastUsedAt, &p.LastUsedFrom)
	p.LastDay = peopleLastDay(expires)
	return err
}

// accessGetApp finds one of the user's own. Those of others do not exist here.
func (a *API) accessGetApp(ctx context.Context, q rowQuerier, user, id int64) (p AppPassword, err error) {
	err = p.scan(q.QueryRowContext(ctx, accessAppSelect+` AND id = ?3`, peopleStamp(a.peopleNow()), user, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Application password")
	}
	return p, err
}

// accessOwn runs a change to what belongs to the caller. Like peopleChange it
// looks the session up again, because making a hash takes a moment.
func (a *API) accessOwn(ctx context.Context, fn func(tx *sql.Tx, user int64) error) error {
	me := identity.From(ctx)
	return a.tx(ctx, func(tx *sql.Tx) error {
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE digest = ?)`, me.SessionDigest()).Scan(&open); err != nil {
			return err
		}
		if !open {
			return identity.ErrSignedOut
		}
		return fn(tx, me.UserID)
	})
}

func (a *API) accessApps(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	me, now := identity.From(ctx), peopleStamp(a.peopleNow())
	out := struct {
		Page[AppPassword]
		BlockedUntil string `json:"blockedUntil"` // too many wrong ones under this name
	}{}
	rs, err := a.DB.QueryContext(ctx, accessAppSelect+` ORDER BY expires_at <= ?1, devices DESC, created_at DESC, id DESC`, now, me.UserID)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, p *AppPassword) error { return p.scan(rs) }); err != nil {
		return err
	}
	out.Total = len(out.Items)
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT blocked_until FROM app_password_throttle WHERE username = ? AND blocked_until > ?), '')`, me.Username, now).Scan(&out.BlockedUntil); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) accessCreateApp(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Description, LastDay string
		Devices              bool
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("description", &in.Description, true, 255)
	last := c.lastDay(in.LastDay, a.peopleNow())
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	password, err := auth.NewAppPassword()
	if err != nil {
		return err
	}
	hash, err := auth.HashApp(ctx, password)
	if err != nil {
		return err
	}
	expires, now := last.AddDate(0, 0, 1), a.peopleNow()
	var reminded any // who takes a few days only need not hear of it a minute later
	if !expires.After(now.AddDate(0, 0, accessRemindDays)) {
		reminded = peopleStamp(now)
	}
	var p AppPassword
	err = a.accessOwn(ctx, func(tx *sql.Tx, user int64) error {
		var held int // also those that have run out, as in the older system
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM app_passwords WHERE user_id = ?`, user).Scan(&held); err != nil {
			return err
		}
		if held >= accessMaxApps {
			return &httpx.Error{Status: 409, Code: "too_many_app_passwords", Message: "You already have 50 application passwords. Delete one first"}
		}
		if in.Devices {
			if err := a.accessUnmark(ctx, tx, user, 0); err != nil {
				return err
			}
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO app_passwords (user_id, description, kind, hash, devices, expires_at, created_at, reminded_at) VALUES (?,?,'bcrypt',?,?,?,?,?) RETURNING id`,
			user, in.Description, hash, in.Devices, peopleStamp(expires), peopleStamp(now), reminded).Scan(&id); err != nil {
			return err
		}
		if p, err = a.accessGetApp(ctx, tx, user, id); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "app_password", id, 0, p.Description, nil, p)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"password": password, "item": p})
}

// accessUnmark takes the mark for network devices from the password that has it,
// unless that is keep. There is one for each person.
func (a *API) accessUnmark(ctx context.Context, tx *sql.Tx, user, keep int64) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM app_passwords WHERE user_id = ? AND devices = 1 AND id <> ?`, user, keep).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	old, err := a.accessGetApp(ctx, tx, user, id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE app_passwords SET devices = 0 WHERE id = ?`, id); err != nil {
		return err
	}
	next := old
	next.Devices = false
	return audit(ctx, tx, "update", "app_password", id, 0, old.Description, old, next)
}

// accessUpdateApp changes the description and the mark. When a password ends is
// fixed: whoever needs it for longer makes a new one.
func (a *API) accessUpdateApp(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Description string
		Devices     bool
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.line("description", &in.Description, true, 255)
	ctx := r.Context()
	var p AppPassword
	err = a.accessOwn(ctx, func(tx *sql.Tx, user int64) error {
		old, err := a.accessGetApp(ctx, tx, user, id)
		if err != nil {
			return err
		}
		switch {
		case !in.Devices || old.Devices:
		case old.Expired:
			c["devices"] = "expired"
		case old.Kind != "bcrypt": // the lists have no way to say another kind
			c["devices"] = "needs_bcrypt"
		}
		if err := c.err(); err != nil {
			return err
		}
		if in.Devices {
			if err := a.accessUnmark(ctx, tx, user, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_passwords SET description = ?, devices = ? WHERE id = ?`, in.Description, in.Devices, id); err != nil {
			return err
		}
		if p, err = a.accessGetApp(ctx, tx, user, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "app_password", id, 0, p.Description, old, p)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, p)
}

func (a *API) accessDeleteApp(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return peopleNoContent(w, a.accessOwn(ctx, func(tx *sql.Tx, user int64) error {
		p, err := a.accessGetApp(ctx, tx, user, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM app_passwords WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "app_password", id, 0, p.Description, p, nil)
	}))
}

// AppPasswordUse is one use that another system reported or asked about.
type AppPasswordUse struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	From    string `json:"from"`
	Service string `json:"service"`
}

func (a *API) accessAppUses(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := a.accessGetApp(ctx, a.DB, identity.From(ctx).UserID, id); err != nil {
		return err
	}
	q := parseList(r, map[string]string{"at": "at"}, "at")
	page := Page[AppPasswordUse]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*) FROM app_password_uses WHERE app_password_id = ?`, id).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, at, source, service FROM app_password_uses WHERE app_password_id = ? ORDER BY at DESC, id DESC LIMIT ? OFFSET ?`, id, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, u *AppPasswordUse) error { return rs.Scan(&u.ID, &u.At, &u.From, &u.Service) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

var accessTexts = map[string]map[string]string{
	"app-passwords": {
		"en": `Application passwords about to expire
These application passwords of your account {{.Username}} at {{.Site}} will soon stop working:
{{range .Passwords}}
{{.Description}}, last day {{.LastDay}}{{if .Devices}} (this one is for network devices){{end}}{{end}}

Create new ones in time and enter them where you use the old ones:
{{.URL}}/account/app-passwords`,
		"zh": `应用密码即将过期
你在 {{.Site}} 的账号 {{.Username}} 有以下应用密码即将失效：
{{range .Passwords}}
{{.Description}}，最后有效日 {{.LastDay}}{{if .Devices}}（用于网络设备）{{end}}{{end}}

请及时新建，并在使用旧密码的地方替换：
{{.URL}}/account/app-passwords`,
	},
}

// accessMaintenance warns two weeks before application passwords end, in one
// mail for each person, and forgets old failures. Without a mail server, or while
// the function is off, nothing counts as announced, so the reminder is late then
// instead of lost.
func (a *API) accessMaintenance(ctx context.Context) error {
	now := a.peopleNow()
	if _, err := a.DB.ExecContext(ctx, `DELETE FROM app_password_throttle WHERE last_failure_at <= ?`, peopleStamp(now.Add(-24*time.Hour))); err != nil {
		return err
	}
	if on, err := a.has(ctx, &identity.Principal{Role: identity.Operator}, fnAppPasswords); err != nil || !on || mail.Ready(ctx, a.DB, a.Mail) != nil {
		return err
	}
	type due struct {
		user                 int64
		Description, LastDay string
		Devices              bool
	}
	const ending = ` WHERE reminded_at IS NULL AND expires_at > ?1 AND expires_at <= ?2 AND user_id IN (SELECT id FROM users WHERE disabled = 0 AND email <> '')`
	return a.tx(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT user_id, description, expires_at, devices FROM app_passwords`+ending+` ORDER BY expires_at, id`, peopleStamp(now), peopleStamp(now.AddDate(0, 0, accessRemindDays)))
		all, err := collect(rs, err, func(rs *sql.Rows, p *due) error {
			var expires string
			err := rs.Scan(&p.user, &p.Description, &expires, &p.Devices)
			p.LastDay = peopleLastDay(expires)
			return err
		})
		if err != nil || len(all) == 0 {
			return err
		}
		each := map[int64][]due{}
		for _, p := range all {
			each[p.user] = append(each[p.user], p)
		}
		for user, list := range each {
			if err := a.peopleNotice(ctx, tx, user, "app-passwords", map[string]any{"Passwords": list}); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE app_passwords SET reminded_at = ?1`+ending, peopleStamp(now), peopleStamp(now.AddDate(0, 0, accessRemindDays)))
		return err
	})
}
