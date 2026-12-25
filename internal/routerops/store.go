package routerops

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
)

const (
	keepVersions = 10
	maxReport    = 8 << 10
	layout       = "2006-01-02T15:04:05.000Z" // as routerapi stores it
)

// Recorder watches the calls that router scripts make. It never changes an
// answer to a script, and a failure to record is logged rather than returned.
type Recorder struct {
	DB       *sql.DB
	Box      *crypt.Box
	ClientIP func(*http.Request) string
	Now      func() time.Time
}

func (r *Recorder) stamp() string {
	if r.Now != nil {
		return r.Now().UTC().Format(layout)
	}
	return time.Now().UTC().Format(layout)
}

type tee struct {
	http.ResponseWriter
	status int
	body   *bytes.Buffer
}

func (t *tee) WriteHeader(status int) {
	t.status = status
	t.ResponseWriter.WriteHeader(status)
}

func (t *tee) Write(b []byte) (int, error) {
	if t.body != nil {
		t.body.Write(b)
	}
	return t.ResponseWriter.Write(b)
}

func (t *tee) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// held keeps the body back, so that it can be changed before it is sent.
type held struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (h *held) Write(b []byte) (int, error) { return h.body.Write(b) }

const hiddenKeys = "# MD5 keys are hidden, because this page was opened with a browser session.\n# Requests with an API key get them.\n"

// Record goes in front of the routerapi routes. Only scripts are recorded:
// they send an API key, while a person looking at a config has a session and
// gets it without the MD5 keys.
func (r *Recorder) Record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		call, handle := path.Base(path.Dir(req.URL.Path)), path.Base(req.URL.Path)
		fetch := req.Method == "GET" && (call == "gen-config" || call == "gen_config")
		scripted := req.Header.Get("X-IXP-Manager-API-Key") != "" || strings.HasPrefix(req.Header.Get("Authorization"), "Bearer ")
		if fetch && !scripted {
			h := &held{ResponseWriter: w}
			next.ServeHTTP(h, req)
			body := h.body.String()
			if masked := Mask(body); masked != body {
				body = hiddenKeys + masked
			}
			_, _ = io.WriteString(w, body)
			return
		}
		watched := fetch || req.Method == "POST" && (call == "updated" || call == "get-update-lock" || call == "release-update-lock")
		if !watched || !scripted {
			next.ServeHTTP(w, req)
			return
		}
		t := &tee{ResponseWriter: w, status: 200}
		if fetch {
			t.body = &bytes.Buffer{}
		}
		next.ServeHTTP(t, req)
		if t.status != 200 {
			return
		}
		// The router may hang up as soon as it has the answer.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 10*time.Second)
		defer cancel()
		var err error
		switch call {
		case "updated":
			err = r.applied(ctx, handle)
		case "get-update-lock":
			_, err = r.DB.ExecContext(ctx, `UPDATE routers SET lock_by = ? WHERE handle = ?`, r.ClientIP(req), handle)
		case "release-update-lock":
			_, err = r.DB.ExecContext(ctx, `UPDATE routers SET lock_by = NULL WHERE handle = ?`, handle)
		default:
			err = r.Fetched(ctx, handle, t.body.String())
		}
		if err != nil {
			slog.ErrorContext(ctx, "router activity not recorded", "router", handle, "call", call, "err", err)
		}
	})
}

// Version is one config a router fetched.
type Version struct {
	ID        int64
	Body      string
	FetchedAt string
	AppliedAt string // empty until the router reported success
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func place(id int64) string { return fmt.Sprintf("router_config:%d:body", id) }

func pack(s string) (string, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := io.WriteString(z, s); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil { // writes the end of the stream
		return "", err
	}
	return b.String(), nil
}

func unpack(s string) (string, error) {
	z, err := gzip.NewReader(strings.NewReader(s))
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(z)
	return string(b), err
}

func version(ctx context.Context, q querier, box *crypt.Box, router int64, where string) (*Version, error) {
	var v Version
	var sealed string
	var applied sql.NullString
	err := q.QueryRowContext(ctx, `SELECT id, body_enc, fetched_at, applied_at FROM router_configs WHERE router_id = ? `+where+` ORDER BY id DESC LIMIT 1`, router).Scan(&v.ID, &sealed, &v.FetchedAt, &applied)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v.AppliedAt = applied.String
	packed, err := box.Open(place(v.ID), sealed)
	if err != nil {
		return nil, err
	}
	v.Body, err = unpack(packed)
	return &v, err
}

// Applied returns the last config the router confirmed, or nil.
func Applied(ctx context.Context, q querier, box *crypt.Box, router int64) (*Version, error) {
	return version(ctx, q, box, router, `AND applied_at IS NOT NULL`)
}

// Latest returns the last config the router fetched, or nil.
func Latest(ctx context.Context, q querier, box *crypt.Box, router int64) (*Version, error) {
	return version(ctx, q, box, router, ``)
}

// Fetched stores what a router was given. A text with the same effect as the
// newest one is not stored again.
func (r *Recorder) Fetched(ctx context.Context, handle, body string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var router int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM routers WHERE handle = ?`, handle).Scan(&router); err != nil {
		return err
	}
	last, err := Latest(ctx, tx, r.Box, router)
	if err != nil {
		// After a change of key the history is unreadable, but new entries work.
		slog.WarnContext(ctx, "stored router config is unreadable", "router", handle, "err", err)
	}
	if last != nil && err == nil && Same(last.Body, body) {
		if _, err := tx.ExecContext(ctx, `UPDATE router_configs SET fetched_at = ? WHERE id = ?`, r.stamp(), last.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	packed, err := pack(body)
	if err != nil {
		return err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO router_configs (router_id, body_enc, fetched_at) VALUES (?, '', ?) RETURNING id`, router, r.stamp()).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE router_configs SET body_enc = ? WHERE id = ?`, r.Box.Seal(place(id), packed), id); err != nil {
		return err
	}
	// The applied version is kept however old it is, because it is what runs.
	if _, err := tx.ExecContext(ctx, `DELETE FROM router_configs WHERE router_id = ?1 AND id NOT IN (SELECT id FROM router_configs WHERE router_id = ?1 ORDER BY id DESC LIMIT ?2)
		AND id <> coalesce((SELECT max(id) FROM router_configs WHERE router_id = ?1 AND applied_at IS NOT NULL), 0)`, router, keepVersions); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Recorder) applied(ctx context.Context, handle string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE router_configs SET applied_at = coalesce(applied_at, ?1) WHERE id = (SELECT max(c.id) FROM router_configs c JOIN routers x ON x.id = c.router_id WHERE x.handle = ?2)`, r.stamp(), handle); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routers SET last_error = NULL, last_error_at = NULL, last_error_stage = NULL, lock_by = NULL WHERE handle = ?`, handle); err != nil {
		return err
	}
	return tx.Commit()
}

var stages = map[string]bool{"fetch": true, "check": true, "reload": true, "confirm": true}

// Mount adds the calls that Peerloom's own script makes on top of the shared
// contract. The caller must have required the operator role.
func (r *Recorder) Mount(m chi.Router) {
	m.Method("POST", "/update-failed/{handle}", httpx.Handler(func(w http.ResponseWriter, req *http.Request) error {
		stage := req.URL.Query().Get("stage")
		if !stages[stage] {
			return httpx.Invalid(map[string]string{"stage": "invalid"})
		}
		b, err := io.ReadAll(io.LimitReader(req.Body, maxReport))
		if err != nil {
			return err
		}
		message := Mask(strings.TrimSpace(strings.Map(func(c rune) rune {
			if c == unicode.ReplacementChar || unicode.IsControl(c) && c != '\n' && c != '\t' {
				return -1
			}
			return c
		}, string(b))))
		if message == "" {
			message = "-"
		}
		res, err := r.DB.ExecContext(req.Context(), `UPDATE routers SET last_error = ?, last_error_stage = ?, last_error_at = ? WHERE handle = ?`, message, stage, r.stamp(), chi.URLParam(req, "handle"))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.NotFound("Router")
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	m.Method("GET", "/update-script", httpx.Handler(func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="peerloom-router-update"`)
		_, err := io.WriteString(w, Script)
		return err
	}))
}
