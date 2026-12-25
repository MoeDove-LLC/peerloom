package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// accessMachine registers what RADIUS, TACACS and Mailman servers call. In the
// older system they read its database, or addresses that gave out the password
// people sign in with. That one never leaves Peerloom.
func (a *API) accessMachine(r chi.Router) {
	apps := r.With(a.needs(fnAppPasswords))
	handle(apps, "GET", "/app-passwords", a.accessHashes)
	handle(apps, "POST", "/app-passwords/check", a.accessCheck)
	handle(apps, "POST", "/app-passwords/{id}/used", a.accessUsed)
	for _, path := range []string{"/user/formatted", "/user/formatted/{priv}", "/user/formatted/{priv}/{template}"} {
		handle(apps, "GET", path, a.accessUserText)
		handle(apps, "POST", path, a.accessUserText)
	}
	handle(r, "GET", "/user/json", a.accessUserJSON)
	handle(r, "GET", "/user/json/{priv}", a.accessUserJSON)
	a.accessMailman(r)
}

// accessKeyUses names those addresses on the page of the API keys that give an
// answer at this exchange.
func (a *API) accessKeyUses(ctx context.Context, add func(use, path, about string)) error {
	on, err := a.has(ctx, identity.From(ctx), fnAppPasswords)
	if err != nil {
		return err
	}
	var marked bool
	var list string
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_passwords WHERE devices = 1 AND expires_at > ? AND user_id = ?), coalesce((SELECT handle FROM mailing_lists ORDER BY handle LIMIT 1), '')`, peopleStamp(a.peopleNow()), identity.From(ctx).UserID).Scan(&marked, &list); err != nil {
		return err
	}
	if on {
		add("appPasswords", "/admin/api/v4/app-passwords", "")
	}
	if on && marked {
		add("tacacs", "/admin/api/v4/user/formatted/3?group=admin&bcrypt=2a", "")
	}
	if list != "" {
		add("mailingList", "/admin/api/v4/mailing-list/subscribers/"+url.PathEscape(list), list)
	}
	return nil
}

// accessUsable says in a query that the member m may be used to sign in. at is
// the parameter with the present time.
func accessUsable(at string) string {
	return `m.status <> 'suspended' AND (m.left_on IS NULL OR m.left_on >= ` + settings.DayAt(at) + `)`
}

// accessHas says that the person u may sign in, and has a role that fits.
func accessHas(role, at string) string {
	return `u.disabled = 0 AND EXISTS (SELECT 1 FROM memberships ms JOIN members m ON m.id = ms.member_id WHERE ms.user_id = u.id AND ` + role + ` AND ` + accessUsable(at) + `)`
}

// accessHidden stands for hashes in a browser. They are for programs, which
// come with a key.
const accessHidden = "(hidden)"

func accessInBrowser(ctx context.Context) bool { return identity.From(ctx).SessionDigest() != "" }

type accessHash struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Hash        string `json:"hash"`
	Salt        string `json:"salt"`
	Devices     bool   `json:"devices"`
	Expires     string `json:"expires"`
}

// accessHashes is for programs that check passwords by themselves.
func (a *API) accessHashes(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	list, err := a.accessLoadHashes(ctx, "")
	if err != nil {
		return err
	}
	if accessInBrowser(ctx) {
		for i := range list {
			list[i].Hash, list[i].Salt = accessHidden, ""
		}
	}
	slog.InfoContext(ctx, "hashes of application passwords read", "by", identity.From(ctx).Username, "passwords", len(list))
	return httpx.JSON(w, 200, list)
}

// accessLoadHashes returns what may be used at this moment, for everybody or for
// one name.
func (a *API) accessLoadHashes(ctx context.Context, username string) ([]accessHash, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT p.id, u.username, u.name, u.email, 'operator', p.description, p.kind, p.hash, p.salt, p.devices, p.expires_at FROM app_passwords p JOIN users u ON u.id = p.user_id
		WHERE p.expires_at > ?1 AND (?2 = '' OR u.username = ?2) AND `+accessHas(`ms.role = 'operator'`, `?1`)+` ORDER BY u.username, p.id`, peopleStamp(a.peopleNow()), username)
	return collect(rs, err, func(rs *sql.Rows, h *accessHash) error {
		return rs.Scan(&h.ID, &h.Username, &h.Name, &h.Email, &h.Role, &h.Description, &h.Kind, &h.Hash, &h.Salt, &h.Devices, &h.Expires)
	})
}

// accessFields reads JSON or a form. A form suits scripts: curl then takes care
// of quotes in a password.
func accessFields(w http.ResponseWriter, r *http.Request, names ...string) (map[string]string, error) {
	out := map[string]string{}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "application/x-www-form-urlencoded" {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			return nil, &httpx.Error{Status: 400, Code: "bad_form", Message: "The form cannot be read"}
		}
		for _, n := range names {
			out[n] = r.PostForm.Get(n)
		}
		return out, nil
	}
	var in map[string]json.RawMessage
	if err := httpx.Decode(w, r, &in); err != nil {
		return nil, err
	}
	for _, n := range names {
		var s *string
		if raw := in[n]; raw != nil && json.Unmarshal(raw, &s) != nil {
			return nil, httpx.Invalid(map[string]string{n: "type"})
		}
		if s != nil {
			out[n] = *s
		}
	}
	return out, nil
}

// accessNote cuts down what another program says about itself. A login must not
// fail over it.
func accessNote(s string) string {
	s = strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == unicode.ReplacementChar {
			return ' '
		}
		return c
	}, s))
	if r := []rune(s); len(r) > 100 {
		s = strings.TrimSpace(string(r[:100]))
	}
	return s
}

const (
	// accessAnswer is how long the answer takes at least, right, wrong or not even
	// looked at: as long as a refused sign-in, see refusal in package identity. The
	// time would tell otherwise who has passwords here, and how many. One hash from
	// the older system takes up to a second, and several guesses wait for each other.
	accessAnswer = 2 * time.Second
	// accessAtOnce is how many checks for one name run at the same time. Scripts
	// log in to many switches at once, and so may somebody who guesses.
	accessAtOnce = 4
)

// accessSeats lets the checks for one name wait for each other, so that no more
// guesses than that pass before the first failure counts.
type accessSeats struct {
	mu sync.Mutex
	by map[string]*accessSeat
}
type accessSeat struct {
	waiting int
	free    chan struct{}
}

func (s *accessSeats) take(ctx context.Context, name string) (leave func(), err error) {
	s.mu.Lock()
	if s.by == nil {
		s.by = map[string]*accessSeat{}
	}
	seat := s.by[name]
	if seat == nil {
		seat = &accessSeat{free: make(chan struct{}, accessAtOnce)}
		s.by[name] = seat
	}
	seat.waiting++
	s.mu.Unlock()
	rise := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if seat.waiting--; seat.waiting == 0 {
			delete(s.by, name)
		}
	}
	select {
	case seat.free <- struct{}{}:
		return func() { <-seat.free; rise() }, nil
	case <-ctx.Done():
		rise()
		return nil, ctx.Err()
	}
}

var accessQueue accessSeats

// accessCheck says whether a password belongs to a name. Only a yes has the
// status 200: a program that looks at nothing else must not let everybody in.
func (a *API) accessCheck(w http.ResponseWriter, r *http.Request) error {
	in, err := accessFields(w, r, "username", "password", "from", "service")
	if err != nil {
		return err
	}
	began, ctx := time.Now(), r.Context()
	name := strings.TrimSpace(in["username"])
	if name == "" || in["password"] == "" {
		return httpx.Invalid(map[string]string{map[bool]string{true: "username", false: "password"}[name == ""]: "required"})
	}
	found, err := a.accessTry(ctx, name, in)
	select {
	case <-time.After(time.Until(began.Add(accessAnswer))):
	case <-ctx.Done():
	}
	if err != nil {
		return err
	}
	if found == nil {
		return httpx.JSON(w, 401, map[string]any{"valid": false, "error": httpx.Error{Code: "bad_credentials", Message: "Wrong username or password"}})
	}
	return httpx.JSON(w, 200, map[string]any{"valid": true, "app_password_id": found.ID, "username": found.Username, "name": found.Name, "role": found.Role})
}

// accessTry returns the password that fits, or nil.
func (a *API) accessTry(ctx context.Context, name string, in map[string]string) (*accessHash, error) {
	if len(name) > 255 || len(in["password"]) > 1024 {
		return nil, nil
	}
	leave, err := accessQueue.take(ctx, strings.ToLower(name))
	if err != nil {
		return nil, err
	}
	defer leave()
	now := a.peopleNow()
	var until string
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT blocked_until FROM app_password_throttle WHERE username = ? AND blocked_until > ?), '')`, name, peopleStamp(now)).Scan(&until); err != nil {
		return nil, err
	}
	if until != "" {
		return nil, &httpx.Error{Status: 429, Code: "throttled", Message: "Too many wrong passwords for this name. Try again later", Fields: map[string]string{"until": until}}
	}
	held, err := a.accessLoadHashes(ctx, name)
	if err != nil {
		return nil, err
	}
	// Every hash is looked at, also after one that fits: the order says something too.
	fits, failed := make([]bool, len(held)), make([]error, len(held))
	var all sync.WaitGroup
	for i, h := range held {
		all.Go(func() { fits[i], failed[i] = auth.VerifyApp(ctx, h.Kind, h.Hash, h.Salt, in["password"]) })
	}
	all.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := errors.Join(failed...); err != nil { // the others still count
		slog.ErrorContext(ctx, "an application password cannot be checked", "username", held[0].Username, "err", err)
	}
	for i := range held {
		if fits[i] {
			return &held[i], a.tx(ctx, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `DELETE FROM app_password_throttle WHERE username = ?`, name); err != nil {
					return err
				}
				return accessNoteUse(ctx, tx, held[i].ID, now, in["from"], in["service"])
			})
		}
	}
	return nil, a.accessFailed(ctx, name, in["from"], in["service"], now)
}

// accessFailed counts a wrong password. The pauses are those of the sign-in page.
// The log says where the last one came from, for whoever has to look into it.
func (a *API) accessFailed(ctx context.Context, name, from, service string, now time.Time) error {
	var n int
	var pause time.Duration
	err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO app_password_throttle (username, failures, last_failure_at) VALUES (?1, 1, ?2)
			ON CONFLICT (username) DO UPDATE SET failures = iif(last_failure_at < ?3, 1, failures + 1), last_failure_at = ?2 RETURNING failures`, name, peopleStamp(now), peopleStamp(now.Add(-24*time.Hour))).Scan(&n); err != nil {
			return err
		}
		if n < identity.MaxFailures {
			return nil
		}
		pause = min(time.Duration(n-identity.MaxFailures+1), 15) * time.Minute
		_, err := tx.ExecContext(ctx, `UPDATE app_password_throttle SET blocked_until = ? WHERE username = ?`, peopleStamp(now.Add(pause)), name)
		return err
	})
	if err == nil && pause > 0 {
		slog.WarnContext(ctx, "checks of application passwords are paused for a name", "username", accessNote(name), "failures", n, "minutes", int(pause.Minutes()), "from", accessNote(from), "service", accessNote(service))
	}
	return err
}

// accessNoteUse writes the history, and the last use unless a later one is known.
func accessNoteUse(ctx context.Context, tx *sql.Tx, id int64, at time.Time, from, service string) error {
	from, service = accessNote(from), accessNote(service)
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_password_uses (app_password_id, at, source, service) VALUES (?,?,?,?)`, id, peopleStamp(at), from, service); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE app_passwords SET last_used_at = ?1, last_used_from = nullif(?2,'') WHERE id = ?3 AND coalesce(last_used_at, '') <= ?1`, peopleStamp(at), from, id)
	return err
}

// accessUsed is told about a use by a program that checked by itself.
func (a *API) accessUsed(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	in, err := accessFields(w, r, "from", "at", "service")
	if err != nil {
		return err
	}
	now := a.peopleNow()
	at := now
	if s := in["at"]; s != "" {
		if at, err = time.Parse(time.RFC3339, s); err != nil || at.After(now.Add(5*time.Minute)) {
			return httpx.Invalid(map[string]string{"at": "invalid"})
		}
	}
	ctx := r.Context()
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_passwords WHERE id = ?)`, id).Scan(&known); err != nil {
			return err
		}
		if !known {
			return httpx.NotFound("Application password")
		}
		return accessNoteUse(ctx, tx, id, at, in["from"], in["service"])
	}))
}
