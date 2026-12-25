// Package routerapi is the HTTP contract used by scripts on router hosts.
// Paths, status codes and JSON keys match what deployed scripts expect.
package routerapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/routerconf"
)

type API struct {
	DB  *sql.DB
	Box *crypt.Box
	Now func() time.Time
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

// Milliseconds let a new lock sort after an update in the same second.
const layout = "2006-01-02T15:04:05.000Z"

type state struct {
	id               int64
	handle           string
	pair             sql.NullInt64
	paused           bool
	started, updated sql.NullString
}

func (s state) updating() bool {
	return s.started.Valid && (!s.updated.Valid || s.started.String > s.updated.String)
}

func (s state) json() map[string]any {
	out := map[string]any{"last_update_started": nil, "last_update_started_unix": nil, "last_updated": nil, "last_updated_unix": nil}
	for key, v := range map[string]sql.NullString{"last_update_started": s.started, "last_updated": s.updated} {
		if t, err := time.Parse(time.RFC3339, v.String); err == nil {
			out[key], out[key+"_unix"] = t.Format("2006-01-02T15:04:05-07:00"), t.Unix()
		}
	}
	return out
}

const columns = `SELECT id, handle, pair_id, paused, update_started_at, updated_at FROM routers `

func scan(row interface{ Scan(...any) error }) (s state, err error) {
	return s, row.Scan(&s.id, &s.handle, &s.pair, &s.paused, &s.started, &s.updated)
}

var errUnknown = errors.New("Unknown router handle")
var errBusy = errors.New("Router not available for update")

// change runs fn on one router inside a write transaction, so two routers of a
// pair can never both pass the check.
func (a *API) change(ctx context.Context, handle string, fn func(*sql.Tx, *state) error) (state, error) {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return state{}, err
	}
	defer tx.Rollback()
	s, err := scan(tx.QueryRowContext(ctx, columns+`WHERE handle = ?`, handle))
	if errors.Is(err, sql.ErrNoRows) {
		return s, errUnknown
	}
	if err != nil {
		return s, err
	}
	if err := fn(tx, &s); err != nil {
		return s, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routers SET update_started_at = ?, updated_at = ? WHERE id = ?`, s.started, s.updated, s.id); err != nil {
		return s, err
	}
	return s, tx.Commit()
}

// Lock has no expiry on purpose: a router that failed to load its config keeps
// the lock, and its pair then stays on the last config known to work.
func (a *API) Lock(ctx context.Context, handle string) (state, error) {
	return a.change(ctx, handle, func(tx *sql.Tx, s *state) error {
		if s.paused || s.updating() {
			return errBusy
		}
		// Look both ways, in case only one side of the pair names the other.
		rs, err := tx.QueryContext(ctx, columns+`WHERE id <> ?1 AND (id = ?2 OR pair_id = ?1)`, s.id, s.pair)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			other, err := scan(rs)
			if err != nil {
				return err
			}
			if other.updating() {
				return errBusy
			}
		}
		at := a.now().Format(layout)
		if s.updated.Valid && at <= s.updated.String {
			last, err := time.Parse(time.RFC3339, s.updated.String)
			if err != nil {
				return fmt.Errorf("router %s: %w", handle, err)
			}
			at = last.Add(time.Millisecond).Format(layout)
		}
		s.started = sql.NullString{String: at, Valid: true}
		return rs.Err()
	})
}

func (a *API) Release(ctx context.Context, handle string) (state, error) {
	return a.change(ctx, handle, func(_ *sql.Tx, s *state) error {
		if s.updating() {
			s.started = s.updated
		}
		return nil
	})
}

func (a *API) Updated(ctx context.Context, handle string) (state, error) {
	return a.change(ctx, handle, func(_ *sql.Tx, s *state) error {
		at := a.now().Format(layout)
		if s.started.Valid && at < s.started.String {
			at = s.started.String // the clock stepped back; the update still finished
		}
		s.updated = sql.NullString{String: at, Valid: true}
		return nil
	})
}

func plain(w http.ResponseWriter, status int, body string) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, err := fmt.Fprint(w, body)
	return err
}

func reply(w http.ResponseWriter, s state, err error) error {
	switch {
	case errors.Is(err, errUnknown):
		return plain(w, 404, errUnknown.Error())
	case errors.Is(err, errBusy):
		return plain(w, 423, errBusy.Error())
	case err != nil:
		return err
	}
	return httpx.JSON(w, 200, s.json())
}

// Mount expects the caller to have required the operator role already.
func (a *API) Mount(r chi.Router) {
	config := httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		body, err := routerconf.Load(r.Context(), a.DB, a.Box, chi.URLParam(r, "handle"), a.now())
		var e *httpx.Error
		if errors.As(err, &e) && e.Status == 404 {
			return plain(w, 404, errUnknown.Error())
		}
		if err != nil {
			// The operator must learn what is wrong, and the router must not
			// mistake the message for a config.
			return &httpx.Error{Status: 422, Code: "config_invalid", Message: err.Error()}
		}
		return plain(w, 200, body)
	})
	r.Method("GET", "/gen-config/{handle}", config)
	r.Method("GET", "/gen_config/{handle}", config)
	for path, op := range map[string]func(context.Context, string) (state, error){"/get-update-lock/{handle}": a.Lock, "/release-update-lock/{handle}": a.Release, "/updated/{handle}": a.Updated} {
		r.Method("POST", path, httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
			s, err := op(r.Context(), chi.URLParam(r, "handle"))
			return reply(w, s, err)
		}))
	}
	r.Method("GET", "/updated/{handle}", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		s, err := scan(a.DB.QueryRowContext(r.Context(), columns+`WHERE handle = ?`, chi.URLParam(r, "handle")))
		if errors.Is(err, sql.ErrNoRows) {
			err = errUnknown
		}
		return reply(w, s, err)
	}))
	r.Method("GET", "/updated", a.list(func(state, time.Time) bool { return true }))
	r.Method("GET", "/updated-before/{seconds}", a.list(func(s state, limit time.Time) bool { return s.updated.Valid && s.updated.String < limit.Format(layout) }))
	r.Method("GET", "/locked-longer-than/{seconds}", a.list(func(s state, limit time.Time) bool {
		return !s.paused && s.updating() && s.started.String < limit.Format(layout)
	}))
}

func (a *API) list(keep func(state, time.Time) bool) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		limit := a.now()
		if v := chi.URLParam(r, "seconds"); v != "" {
			n, err := strconv.ParseUint(v, 10, 31)
			if err != nil {
				return plain(w, 404, "Not found")
			}
			limit = limit.Add(-time.Duration(n) * time.Second)
		}
		rs, err := a.DB.QueryContext(r.Context(), columns)
		if err != nil {
			return err
		}
		defer rs.Close()
		out := map[string]any{}
		for rs.Next() {
			s, err := scan(rs)
			if err != nil {
				return err
			}
			if keep(s, limit) {
				out[s.handle] = s.json()
			}
		}
		if err := rs.Err(); err != nil {
			return err
		}
		if len(out) == 0 {
			// Deployed scripts compare the body with the two characters [], so
			// it must not end with the line break that httpx.JSON adds.
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, err := w.Write([]byte("[]"))
			return err
		}
		return httpx.JSON(w, 200, out)
	})
}
