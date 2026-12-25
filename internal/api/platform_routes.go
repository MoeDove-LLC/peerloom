package api

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// platformRoutes registers search, the home page, the audit log, settings,
// background jobs, documents and the exchange-wide public endpoints.
func (a *API) platformRoutes(operator, manager, viewer, public chi.Router) {
	handle(viewer, "GET", "/search", a.platformSearch)
	handle(operator, "GET", "/home/queue", a.platformQueue)
	handle(operator, "GET", "/figures", a.platformFigures)
	handle(viewer, "GET", "/home/member", a.platformMemberHome)

	handle(operator, "GET", "/audit", a.platformAudit)
	handle(operator, "GET", "/audit/filters", a.platformAuditFilters)

	handle(operator, "GET", "/settings", a.platformSettings)
	handle(operator, "PUT", "/settings", a.platformSaveSettings)
	handle(operator, "GET", "/settings/ixf-check", a.platformIXFCheck)
	handle(operator, "GET", "/jobs", a.platformJobs)
	handle(operator, "GET", "/jobs/{name}/runs", a.platformJobRuns)
	handle(operator, "POST", "/jobs/{name}/run", a.platformJobRequest)

	a.platformDocuments(operator, public)

	// Paths and keys that other systems already use. Scripts may send an API
	// key here, and a wrong key is refused rather than ignored.
	v4 := public.With(a.ID.LoadKey)
	for _, path := range []string{"/v4/member-export/ixf", "/v4/member-export/ixf/{version}"} {
		handle(v4, "GET", path, func(w http.ResponseWriter, r *http.Request) error { return a.platformIXF(w, r, platformUser(r)) })
	}
	v4.Handle("/v4/ping", httpx.Handler(a.platformPing))
	v4.Handle("/v4/test", httpx.Handler(a.platformTest))
	v4.With(identity.Require(identity.Viewer)).Handle("/v4/test-auth", httpx.Handler(a.platformTest))
}

// PlatformMachine registers what monitoring and traffic collectors fetch. The
// caller mounts it on /admin/api/v4 and requires the operator role.
func (a *API) PlatformMachine(r chi.Router) {
	a.platformNagios(r)
	a.platformSflow(r)
}

// PlatformLinks registers older addresses at the root of the site. The caller
// loads sessions and keys.
func (a *API) PlatformLinks(r chi.Router) {
	handle(r, "GET", "/participants.json", func(w http.ResponseWriter, r *http.Request) error {
		to := "/api/v4/member-export/ixf"
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
		return nil
	})
	// Bookmarks to the former sign-in pages. A GET request changes nothing, so
	// the old sign-out address does not sign anybody out.
	for old, now := range map[string]string{"/auth/login": "/login", "/auth/logout": "/login", "/auth/lost-username": "/password/forgot", "/auth/lost-password": "/password/forgot"} {
		handle(r, "GET", old, func(w http.ResponseWriter, r *http.Request) error {
			http.Redirect(w, r, now, http.StatusMovedPermanently)
			return nil
		})
	}
	// These two never looked at who was asking, and still do not.
	for _, path := range []string{"/apiv1/member-list/list", "/apiv1/member-list/list/version/{version}"} {
		handle(r, "GET", path, func(w http.ResponseWriter, r *http.Request) error { return a.platformIXF(w, r, nil) })
	}
	handle(r, "GET", "/docstore/file/download/{id}", func(w http.ResponseWriter, r *http.Request) error { return a.documentLink(w, r, false, true) })
	handle(r, "GET", "/docstore/file/view/{id}", func(w http.ResponseWriter, r *http.Request) error { return a.documentLink(w, r, true, true) })
}

// platformUser is the caller, or nil when anonymous or not fully signed in.
func platformUser(r *http.Request) *identity.Principal {
	if p := identity.From(r.Context()); p.Settled() {
		return p
	}
	return nil
}

func platformNow() time.Time { return time.Now().UTC() }

func platformStamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

type platformQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func platformPlain(w http.ResponseWriter, body string) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, err := io.WriteString(w, body)
	return err
}

// Build returns the program's version and the date of its source.
func Build() (version, date string) {
	version = "dev"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version, ""
	}
	if v := strings.TrimPrefix(info.Main.Version, "v"); v != "" && v != "(devel)" {
		version = v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.time" {
			date = s.Value
		}
	}
	return version, date
}

// platformHas reports whether a column exists. Parts of the work queue read
// columns that other modules add, and are left out where those are absent.
func platformHas(ctx context.Context, q platformQuery, table, column string) (ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*) > 0 FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&ok)
	if err != nil {
		err = fmt.Errorf("look for %s.%s: %w", table, column, err)
	}
	return ok, err
}
