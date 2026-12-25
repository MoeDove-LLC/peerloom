package api

import (
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/logo"
	"peerloom/internal/settings"
)

// siteLogo is the row of the logo of the exchange. It holds the picture itself,
// like the one for letters, so that it is part of every copy of the database.
// After a removal the row stays and is empty.
type siteLogo struct {
	File     string `json:"file"` // the end of its address, which changes with the picture
	Name     string `json:"name"` // of the file that was uploaded
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Backdrop string `json:"backdrop"`
	PNG      []byte `json:"png"`
}

func loadSiteLogo(ctx context.Context, q rowQuerier) (l siteLogo, err error) {
	var raw string
	err = q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settings.LogoKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return l, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &l)
	}
	return l, err
}

func (a *API) siteLogoGet(w http.ResponseWriter, r *http.Request) error {
	l, err := settings.ExchangeLogo(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"logo": l})
}

func (a *API) siteLogoUpload(w http.ResponseWriter, r *http.Request) error {
	name, data, err := contentReceive(w, r, logo.MaxBytes)
	if err != nil {
		return err
	}
	pic, err := logo.Exchange(data)
	if err != nil {
		return logoRefused(err)
	}
	if err := a.siteLogoSave(r.Context(), siteLogo{File: fmt.Sprintf("%x.png", sha1.Sum(pic.PNG)), Name: name, Width: pic.Width, Height: pic.Height, Backdrop: pic.Backdrop, PNG: pic.PNG}); err != nil {
		return err
	}
	return a.siteLogoGet(w, r)
}

func (a *API) siteLogoDelete(w http.ResponseWriter, r *http.Request) error {
	if err := a.siteLogoSave(r.Context(), siteLogo{}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) siteLogoSave(ctx context.Context, l siteLogo) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	said := func(l siteLogo) map[string]any {
		if l.File == "" {
			return map[string]any{settings.LogoKey: nil}
		}
		return map[string]any{settings.LogoKey: fmt.Sprintf("%s (%d × %d)", l.Name, l.Width, l.Height)}
	}
	return a.tx(ctx, func(tx *sql.Tx) error {
		old, err := loadSiteLogo(ctx, tx)
		if err != nil || old.File == l.File {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1,?2,?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')`, settings.LogoKey, string(b), identity.From(ctx).UserID); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "settings", 0, 0, settings.LogoKey, said(old), said(l))
	})
}

func (a *API) siteLogoFile(w http.ResponseWriter, r *http.Request) error {
	l, err := loadSiteLogo(r.Context(), a.DB)
	if err != nil {
		return err
	}
	if l.File == "" || l.File != chi.URLParam(r, "file") {
		return httpx.NotFound("Logo")
	}
	contentPicture(w, "image/png", contentForGood)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(l.PNG))
	return nil
}
