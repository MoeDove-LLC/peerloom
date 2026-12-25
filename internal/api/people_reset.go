package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// peopleContact is whom to turn to when this installation cannot help by mail.
type peopleContact struct {
	SupportEmail string `json:"supportEmail"`
	SupportPhone string `json:"supportPhone"`
}

func (a *API) peopleContact(ctx context.Context) (peopleContact, error) {
	x, err := settings.ReadExchange(ctx, a.DB)
	return peopleContact{SupportEmail: x.SupportEmail, SupportPhone: x.SupportPhone}, err
}

// peopleForgot takes a username or a mail address. The answer is the same and
// comes equally fast whether or not anybody matches; the work happens later.
// Without a mail server it says so, for every name alike.
func (a *API) peopleForgot(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Login string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	c.text("login", &in.Login, true, 255)
	if err := c.err(); err != nil {
		return err
	}
	if errors.Is(mail.Ready(r.Context(), a.DB, a.Mail), mail.ErrNotConfigured) {
		contact, err := a.peopleContact(r.Context())
		if err != nil {
			return err
		}
		return &httpx.Error{Status: 409, Code: "mail_off", Message: "This site cannot send mail. Ask the exchange to set a new password", Details: contact}
	}
	a.peopleLater("password reset", func(ctx context.Context) error { return a.peopleSendReset(ctx, in.Login) })
	w.WriteHeader(http.StatusAccepted)
	return nil
}

// peopleSendReset writes one message per address, naming every account that
// uses it, so it also helps people who forgot their username.
func (a *API) peopleSendReset(ctx context.Context, login string) error {
	column := "username"
	if strings.Contains(login, "@") {
		column = "email"
	}
	type account struct {
		id              int64
		Username, Link  string
		email, language string
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, username, email, `+peopleReads("users")+` FROM users WHERE `+column+` = ? COLLATE NOCASE AND disabled = 0 AND email <> '' ORDER BY username LIMIT 10`, login)
	found, err := collect(rs, err, func(rs *sql.Rows, u *account) error { return rs.Scan(&u.id, &u.Username, &u.email, &u.language) })
	if err != nil || len(found) == 0 {
		return err
	}
	var open []account
	err = a.tx(ctx, func(tx *sql.Tx) error {
		l := peopleLetter{Kind: "reset", Life: peopleResetLife}
		for _, u := range found {
			token, err := a.peopleNewReset(ctx, tx, u.id, peopleResetLife)
			if err == errPeopleTooSoon {
				continue // a message is on its way already
			}
			if err != nil {
				return err
			}
			u.Link = a.peopleResetLink(token)
			open, l.Links = append(open, u), append(l.Links, outbox.Link{Kind: outbox.Password, Digest: auth.Digest(token)})
		}
		if len(open) == 0 {
			return nil
		}
		l.To, l.Language, l.Data = open[0].email, open[0].language, map[string]any{"Accounts": open, "Hours": int(peopleResetLife.Hours())}
		return a.peopleTell(ctx, tx, l)
	})
	if err == nil && len(open) > 0 {
		a.post().Soon()
	}
	return err
}

// peopleWeakPassword answers somebody whose password from the older system is
// right but breaks the rules here. It is no proof any more, since whoever guesses
// it would get this far too, so the way to a new one leads through the mailbox.
// Without mail an operator hands out a link, and an operator, who may be the only
// one, has the command on the server.
func (a *API) peopleWeakPassword(ctx context.Context, user int64) error {
	var out struct {
		Mail  bool `json:"mail"`  // a link is on its way
		Staff bool `json:"staff"` // may have a shell on the server
		peopleContact
	}
	var err error
	if out.peopleContact, err = a.peopleContact(ctx); err != nil {
		return err
	}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		l := peopleLetter{Kind: "weak", Life: peopleResetLife}
		var username string
		if err := tx.QueryRowContext(ctx, `SELECT username, email, `+peopleReads("users")+`, EXISTS (SELECT 1 FROM memberships WHERE user_id = users.id AND role = 'operator') FROM users WHERE id = ?`, user).Scan(&username, &l.To, &l.Language, &out.Staff); err != nil {
			return err
		}
		if l.To == "" || errors.Is(mail.Ready(ctx, tx, a.Mail), mail.ErrNotConfigured) {
			return nil
		}
		out.Mail = true
		token, err := a.peopleNewReset(ctx, tx, user, peopleResetLife)
		if err == errPeopleTooSoon {
			return nil // a message is on its way already
		}
		if err != nil {
			return err
		}
		l.Links = []outbox.Link{{Kind: outbox.Password, Digest: auth.Digest(token)}}
		l.Data = map[string]any{"Username": username, "Link": a.peopleResetLink(token), "Hours": int(peopleResetLife.Hours())}
		return a.peopleTell(ctx, tx, l)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return &httpx.Error{Status: 403, Code: "weak_password", Message: "This password does not meet the rules any more. Choose a new one", Details: out}
}

var errPeopleLink = &httpx.Error{Status: 410, Code: "link_expired", Message: "This link has expired or was used already"}

func (a *API) peopleResetTarget(ctx context.Context, token string) (id int64, username, email string, err error) {
	err = a.DB.QueryRowContext(ctx, `SELECT u.id, u.username, u.email FROM password_resets p JOIN users u ON u.id = p.user_id WHERE p.digest = ? AND p.expires_at > ? AND u.disabled = 0`,
		auth.Digest(token), peopleStamp(a.peopleNow())).Scan(&id, &username, &email)
	if errors.Is(err, sql.ErrNoRows) {
		err = errPeopleLink
	}
	return id, username, email, err
}

// peopleCheckReset tells the page early whether the link still works. It is a
// POST so the token stays out of access logs.
func (a *API) peopleCheckReset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id, username, _, err := a.peopleResetTarget(r.Context(), in.Token)
	if err != nil {
		return err
	}
	var first bool // nobody has signed in with this account yet
	if err := a.DB.QueryRowContext(r.Context(), `SELECT password_hash = '' AND NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = users.id AND last_login_at IS NOT NULL) FROM users WHERE id = ?`, id).Scan(&first); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"username": username, "first": first})
}

// peopleReset sets a password with a link from a message. It ends every
// session but leaves two-step sign-in alone: a mailbox is not a second factor.
func (a *API) peopleReset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	id, username, email, err := a.peopleResetTarget(ctx, in.Token)
	if err != nil {
		return err
	}
	if err := a.peopleCheckPassword(ctx, "password", in.Password, username, email); err != nil {
		return err
	}
	hash, err := auth.Hash(ctx, in.Password)
	if err != nil {
		return err
	}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		// Deleting the row is the check: of two requests only one finds it.
		n, err := peopleAffected(tx.ExecContext(ctx, `DELETE FROM password_resets WHERE digest = ? AND user_id = ? AND expires_at > ?`, auth.Digest(in.Token), id, peopleStamp(a.peopleNow())))
		if err != nil {
			return err
		}
		if n == 0 {
			return errPeopleLink
		}
		if err := a.peopleStorePassword(ctx, tx, id, username, hash, ""); err != nil {
			return err
		}
		if err := a.peopleTellPassword(ctx, tx, id, a.ID.ClientIP(r)); err != nil {
			return err
		}
		return audit(identity.With(ctx, &identity.Principal{UserID: id}), tx, "password_reset", "user", id, 0, username, nil, nil)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, map[string]string{"username": username})
}

// peopleCheckPassword reports a password that must not be used next to the
// field it was typed into. It may ask another service, so call it only once
// everything else about the request is in order.
func (a *API) peopleCheckPassword(ctx context.Context, field, password string, about ...string) error {
	code, err := a.ID.CheckPassword(ctx, password, about...)
	if err == nil && code != "" {
		err = httpx.Invalid(map[string]string{field: code})
	}
	return err
}

// peopleStorePassword replaces the password and ends every session except the
// one with the given digest.
func (a *API) peopleStorePassword(ctx context.Context, tx *sql.Tx, id int64, username, hash, except string) error {
	n, err := peopleAffected(tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ? AND disabled = 0`, hash, peopleStamp(a.peopleNow()), id))
	if err != nil {
		return err
	}
	if n == 0 {
		return errPeopleLink
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_throttle WHERE username = ?`, username); err != nil {
		return err
	}
	_, err = peopleEndAll(ctx, tx, id, except)
	return err
}

func (a *API) peopleTellPassword(ctx context.Context, tx *sql.Tx, id int64, ip string) error {
	return a.peopleNotice(ctx, tx, id, "password", map[string]any{"When": a.peopleWhen(), "IP": ip})
}

func (a *API) peopleWhen() string { return postTime(a.peopleNow()) }

// peopleNotice queues a letter to the address the account has now.
func (a *API) peopleNotice(ctx context.Context, tx *sql.Tx, id int64, kind string, data map[string]any) error {
	l := peopleLetter{Kind: kind, Data: data}
	if kind == "blocked" {
		l.Life = time.Hour // the pause is over long before
	}
	var username string
	if err := tx.QueryRowContext(ctx, `SELECT username, email, `+peopleReads("users")+` FROM users WHERE id = ?`, id).Scan(&username, &l.To, &l.Language); err != nil {
		return err
	}
	if l.Data == nil {
		l.Data = map[string]any{}
	}
	l.Data["Username"] = username
	return a.peopleTell(ctx, tx, l)
}

func (a *API) peopleConfirmEmail(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var username, email string
	err := a.tx(ctx, func(tx *sql.Tx) error {
		old := peopleLetter{Kind: "moved"}
		var id int64
		err := tx.QueryRowContext(ctx, `DELETE FROM email_changes WHERE digest = ? AND expires_at > ? RETURNING user_id, email`, auth.Digest(in.Token), peopleStamp(a.peopleNow())).Scan(&id, &email)
		if errors.Is(err, sql.ErrNoRows) {
			return errPeopleLink
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT username, email, `+peopleReads("users")+` FROM users WHERE id = ?`, id).Scan(&username, &old.To, &old.Language); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET email = ?, follows_peeringdb = 0, updated_at = ? WHERE id = ?`, email, peopleStamp(a.peopleNow()), id); err != nil {
			return err
		}
		var version int64
		if err := tx.QueryRowContext(ctx, `SELECT version FROM users WHERE id = ?`, id).Scan(&version); err != nil {
			return err
		}
		// Links sent to the old address must not outlive it.
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE user_id = ?`, id); err != nil {
			return err
		}
		old.Data = map[string]any{"Username": username}
		if err := a.peopleTell(ctx, tx, old); err != nil {
			return err
		}
		return audit(identity.With(ctx, &identity.Principal{UserID: id}), tx, "update", "user", id, 0, username, map[string]string{"email": old.To}, map[string]any{"email": email, "version": version})
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, map[string]string{"username": username, "email": email})
}

// PeopleMaintenance writes due notices and removes what has run out. Run it
// every minute; running it more or less often is harmless.
func (a *API) PeopleMaintenance(ctx context.Context) error {
	err := errors.Join(a.peopleTellBlocked(ctx), a.peopleTellLocked(ctx), a.peopleRemindKeys(ctx), a.peoplePrune(ctx), a.accessMaintenance(ctx))
	a.post().Soon()
	return err
}

func (a *API) peopleTellBlocked(ctx context.Context) error {
	now := a.peopleNow()
	return a.tx(ctx, func(tx *sql.Tx) error {
		// A row whose count started over belongs to a new episode.
		if _, err := tx.ExecContext(ctx, `UPDATE login_throttle SET notified_at = NULL WHERE notified_at IS NOT NULL AND failures < ?`, identity.MaxFailures); err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `UPDATE login_throttle SET notified_at = ?1 WHERE notified_at IS NULL AND failures >= ?2 AND blocked_until > ?1 RETURNING (SELECT id FROM users WHERE username = login_throttle.username AND disabled = 0 AND email <> '')`, peopleStamp(now), identity.MaxFailures)
		return a.peopleTellEach(ctx, tx, rs, err, "blocked", nil)
	})
}

func (a *API) peopleTellLocked(ctx context.Context) error {
	return a.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET notified_at = NULL WHERE notified_at IS NOT NULL AND failures < ?`, identity.MaxFailures); err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `UPDATE totp SET notified_at = ? WHERE notified_at IS NULL AND enabled = 1 AND failures >= ? RETURNING (SELECT id FROM users WHERE id = totp.user_id AND disabled = 0 AND email <> '')`, peopleStamp(a.peopleNow()), identity.MaxFailures)
		return a.peopleTellEach(ctx, tx, rs, err, "locked", func(id int64) (map[string]any, error) {
			// Managers can unlock only accounts that belong to their member alone.
			var helpers string
			err := tx.QueryRowContext(ctx, `SELECT coalesce(group_concat(name, ', '), '') FROM (SELECT coalesce(nullif(u.name,''), u.username) AS name FROM memberships mine JOIN memberships ms ON ms.member_id = mine.member_id AND ms.role = 'manager' AND ms.user_id <> mine.user_id
				JOIN users u ON u.id = ms.user_id AND u.disabled = 0 WHERE mine.user_id = ?1 AND mine.role <> 'operator' AND (SELECT count(*) FROM memberships WHERE user_id = ?1) = 1 ORDER BY 1 LIMIT 5)`, id).Scan(&helpers)
			return map[string]any{"Helpers": helpers}, err
		})
	})
}

func (a *API) peopleTellEach(ctx context.Context, tx *sql.Tx, rs *sql.Rows, err error, kind string, more func(int64) (map[string]any, error)) error {
	ids, err := collect(rs, err, func(rs *sql.Rows, id *sql.NullInt64) error { return rs.Scan(id) })
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !id.Valid {
			continue // nobody has that username
		}
		data := map[string]any{}
		if more != nil {
			if data, err = more(id.Int64); err != nil {
				return err
			}
		}
		if err := a.peopleNotice(ctx, tx, id.Int64, kind, data); err != nil {
			return err
		}
	}
	return nil
}

// peopleRemindKeys warns two weeks ahead, once per key and in one message per
// person. Without a mail server the keys do not count as announced, so the
// reminder is late then instead of lost.
func (a *API) peopleRemindKeys(ctx context.Context) error {
	if mail.Ready(ctx, a.DB, a.Mail) != nil {
		return nil // the settings page says so; the log need not every minute
	}
	now := a.peopleNow()
	type due struct {
		id, user                     int64
		Description, Member, LastDay string
	}
	return a.tx(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT k.id, ms.user_id, k.description, m.display_name, k.expires_at FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id JOIN members m ON m.id = ms.member_id JOIN users u ON u.id = ms.user_id
			WHERE k.reminded_at IS NULL AND k.expires_at > ?1 AND k.expires_at <= ?2 AND u.disabled = 0 AND u.email <> '' ORDER BY ms.user_id, k.expires_at, k.id`, peopleStamp(now), peopleStamp(now.AddDate(0, 0, 14)))
		keys, err := collect(rs, err, func(rs *sql.Rows, k *due) error {
			var expires string
			err := rs.Scan(&k.id, &k.user, &k.Description, &k.Member, &expires)
			k.LastDay = peopleLastDay(expires)
			return err
		})
		if err != nil {
			return err
		}
		for len(keys) > 0 {
			n := 1
			for n < len(keys) && keys[n].user == keys[0].user {
				n++
			}
			if err := a.peopleNotice(ctx, tx, keys[0].user, "keys", map[string]any{"Keys": keys[:n]}); err != nil {
				return err
			}
			for _, k := range keys[:n] {
				if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET reminded_at = ? WHERE id = ?`, peopleStamp(now), k.id); err != nil {
					return err
				}
			}
			keys = keys[n:]
		}
		return nil
	})
}

func (a *API) peoplePrune(ctx context.Context) error {
	now := a.peopleNow()
	at := func(d time.Duration) string { return peopleStamp(now.Add(-d)) }
	day := 24 * time.Hour
	var failed []error
	for _, q := range []struct{ sql, before string }{
		{`DELETE FROM sessions WHERE expires_at <= ?`, at(0)},
		{`DELETE FROM password_resets WHERE expires_at <= ?`, at(0)},
		{`DELETE FROM email_changes WHERE expires_at <= ?`, at(0)},
		{`DELETE FROM invitations WHERE expires_at <= ?`, at(30 * day)},
		{`DELETE FROM login_throttle WHERE last_failure_at <= ?`, at(day)},
		{`DELETE FROM api_keys WHERE expires_at <= ?`, at(28 * day)},
	} {
		if _, err := a.DB.ExecContext(ctx, q.sql, q.before); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
