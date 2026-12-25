// Package server wires routes to handlers.
package server

import (
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"peerloom"
	"peerloom/internal/api"
	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/routerapi"
	"peerloom/internal/routerops"
	"peerloom/internal/traffic"
)

type Server struct {
	Cfg config.Config
	DB  *sql.DB
	UI  fs.FS
	ID  *identity.HTTP
	Box *crypt.Box

	Traffic *traffic.Store
}

// API returns the resources behind the interface, for the routes below and for
// background jobs.
func (s *Server) API() *api.API {
	return &api.API{DB: s.DB, Box: s.Box, ID: s.ID, Mail: mail.FromSettings(s.DB, s.Box), BaseURL: s.Cfg.BaseURL, FilesDir: s.Cfg.FilesDir(), Traffic: s.Traffic}
}

func (s *Server) Routes() http.Handler {
	app := s.API()
	missing := httpx.Handler(func(http.ResponseWriter, *http.Request) error { return httpx.NotFound("Endpoint") }).ServeHTTP
	// Rejects cross-site writes from browsers. API clients send neither Origin
	// nor Sec-Fetch-Site and are unaffected. It sits on the root router because
	// chi skips a sub-router's middleware while that router has no routes.
	guard := http.NewCrossOriginProtection()
	guard.SetDenyHandler(httpx.Handler(func(http.ResponseWriter, *http.Request) error {
		return &httpx.Error{Status: 403, Code: "cross_site", Message: "Cross-site request refused"}
	}))
	r := chi.NewRouter()
	// Programs that check links ask with HEAD.
	r.Use(middleware.RequestID, middleware.Recoverer, s.securityHeaders, guard.Handler, middleware.GetHead, middleware.Timeout(60*time.Second))
	r.Method("GET", "/healthz", httpx.Handler(s.health))
	r.Method("GET", "/licenses.txt", httpx.Handler(licenses))
	r.Route("/api", func(r chi.Router) {
		r.Use(s.ID.Load)
		s.ID.Mount(r) // signing in and out and switching member work from every tab
		r.Group(func(r chi.Router) {
			r.Use(identity.SameTab)
			app.Mount(r)
		})
		r.NotFound(missing)
	})
	// Paths that existing scripts call. A wrong one must not get the interface
	// with status 200, so both blocks answer unknown paths themselves.
	script := func(r chi.Router) {
		r.Use(s.ID.Load, s.ID.LoadKey, identity.Require(identity.Operator))
		r.NotFound(missing)
	}
	r.Route("/admin/api/v4", func(r chi.Router) {
		script(r)
		app.MountMachine(r)
	})
	r.Route("/admin/api/v4/router", func(r chi.Router) {
		script(r)
		rec := &routerops.Recorder{DB: s.DB, Box: s.Box, ClientIP: s.ID.ClientIP}
		r.Use(rec.Record)
		(&routerapi.API{DB: s.DB, Box: s.Box}).Mount(r)
		rec.Mount(r)
	})
	app.MountLinks(r.With(s.ID.Load, s.ID.LoadKey))
	// A map of the older system leads to the one with its number here, if there is one.
	r.With(s.ID.Load, s.ID.LoadKey).Method("GET", "/weather-map/{id}", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		to, err := app.OldMap(r)
		if err != nil {
			return err
		}
		if to == "" {
			return s.gone(w, r)
		}
		http.Redirect(w, r, to, http.StatusFound)
		return nil
	}))
	// These pages of the former system have no successor.
	for _, old := range []string{"/public-content/*", "/static/*", "/content/*", "/weather-map/*"} {
		r.Method("GET", old, httpx.Handler(s.gone))
	}
	r.NotFound(s.ui)
	return r
}

// gone answers 404 with the interface, which shows its "not found" page.
func (s *Server) gone(w http.ResponseWriter, _ *http.Request) error {
	page, err := fs.ReadFile(s.UI, "index.html")
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	_, err = w.Write(page)
	return err
}

// licenses goes with the copy of the interface that every reader gets.
func licenses(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err := io.WriteString(w, peerloom.Licenses())
	return err
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	if err := s.DB.PingContext(r.Context()); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"status": "ok"})
}

// ui serves built assets and falls back to index.html for client-side routes.
func (s *Server) ui(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if st, err := fs.Stat(s.UI, name); name == "" || err != nil || st.IsDir() {
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if strings.HasPrefix(r.URL.Path, "/patch-panel-port/") {
		w.Header().Set("X-Robots-Tag", "noindex") // these addresses hold a code
	}
	http.ServeFileFS(w, r, s.UI, name)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if s.Cfg.SecureCookies() {
			// Only for this name: other hosts of the exchange may have no TLS.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
