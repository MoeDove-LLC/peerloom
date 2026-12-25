package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/ixf"
	"peerloom/internal/settings"
)

// platformIXF serves the member export. A signed-in caller also gets contact
// details; an access key only opens a closed export.
func (a *API) platformIXF(w http.ResponseWriter, r *http.Request, p *identity.Principal) error {
	ctx, v := r.Context(), r.URL.Query()
	var set ixf.Settings
	if err := settings.Read(ctx, a.DB, "ixf", &set); err != nil {
		return err
	}
	switch {
	case v.Has("access_key"):
		want, err := settings.OpenSecret(ctx, a.DB, a.Box, "ixf.accessKey")
		if err != nil {
			return err
		}
		got, have := sha256.Sum256([]byte(v.Get("access_key"))), sha256.Sum256([]byte(want))
		if want == "" || subtle.ConstantTimeCompare(got[:], have[:]) != 1 {
			return &httpx.Error{Status: 401, Code: "bad_access_key", Message: "Invalid access key"}
		}
	case p == nil && !set.Public:
		return &httpx.Error{Status: 401, Code: "export_closed", Message: "This export needs an API key or an access key"}
	}
	version, _ := Build()
	q := ixf.Request{Version: chi.URLParam(r, "version"), Contacts: p != nil, Tags: v.Get("withtags") == "1", InternalTags: p != nil && p.Role == identity.Operator,
		IXFIDs: map[int64]int64{}, AllowNoIXFID: v.Get("ignore_missing_ixfid") == "1", Generator: "Peerloom " + version, Now: platformNow()}
	for name := range v {
		if s, ok := strings.CutPrefix(name, "ixfid_"); ok {
			id, err := strconv.ParseInt(s, 10, 64)
			n, err2 := strconv.ParseUint(v.Get(name), 10, 31)
			if err != nil || err2 != nil {
				return httpx.Invalid(map[string]string{name: "type"})
			}
			q.IXFIDs[id] = int64(n)
		}
	}
	var err error
	if q.LookingGlass, err = a.platformGlass(ctx); err != nil {
		return err
	}
	doc, err := ixf.Build(ctx, a.DB, q)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Vary", "Cookie, Authorization, X-IXP-Manager-API-Key")
	h.Set("ETag", doc.ETag)
	h.Set("Cache-Control", "no-cache")
	if p != nil {
		h.Set("Cache-Control", "private, no-cache")
	}
	for tag := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimSpace(tag) == doc.ETag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	_, err = w.Write(doc.JSON)
	return err
}

// platformGlass is the address of the looking glass here, or nothing when a visitor
// would find no router there.
func (a *API) platformGlass(ctx context.Context) (string, error) {
	set, err := routingLoadSettings(ctx, a.DB)
	if err != nil || !set.LookingGlass {
		return "", err
	}
	var open bool
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (`+routingGlassSelect+`AND r.quarantine = 0 AND r.looking_glass_access = 'public')`).Scan(&open); err != nil || !open {
		return "", err
	}
	return a.BaseURL + "/looking-glass", nil
}

// platformIXFCheck tells operators what the public export leaves out and why.
func (a *API) platformIXFCheck(w http.ResponseWriter, r *http.Request) error {
	doc, err := ixf.Build(r.Context(), a.DB, ixf.Request{Now: platformNow()})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"members": doc.Members, "omissions": doc.Omissions, "missingSettings": doc.Missing, "bytes": len(doc.JSON)})
}

func (a *API) platformPing(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var set ixf.Settings
	if err := settings.Read(ctx, a.DB, "ixf", &set); err != nil {
		return err
	}
	who, err := settings.ReadExchange(ctx, a.DB)
	if err != nil {
		return err
	}
	type infrastructure struct {
		Name      string `json:"name"`
		ShortName string `json:"shortname"`
		IXF       *int64 `json:"ixf_ix_id"`
		PeeringDB *int64 `json:"peeringdb_ix_id"`
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT name, short_name, ixf_id, peeringdb_id FROM infrastructures WHERE hide_from_ixf = 0 ORDER BY id`)
	list, err := collect(rs, err, func(rs *sql.Rows, x *infrastructure) error {
		return rs.Scan(&x.Name, &x.ShortName, &x.IXF, &x.PeeringDB)
	})
	if err != nil {
		return err
	}
	version, date := Build()
	w.Header().Set("Access-Control-Allow-Origin", "*")
	return httpx.JSON(w, 200, struct {
		Software        string            `json:"software"`
		Version         string            `json:"version"`
		Date            string            `json:"verdate"`
		URL             string            `json:"url"`
		Export          bool              `json:"ixf-export"`
		Infrastructures []infrastructure  `json:"infrastructures"`
		Identity        map[string]string `json:"identity"`
	}{"Peerloom", version, date, a.BaseURL, set.Public, list, map[string]string{"sitename": who.SiteName, "legalname": who.LegalName, "orgname": who.OrgName, "corp_url": who.Website, "city": who.City, "country": who.Country}})
}

var platformRoleNumber = map[identity.Role]int{identity.Viewer: 1, identity.Manager: 2, identity.Operator: 3}

// platformTest lets the owner of an API key check that it works.
func (a *API) platformTest(w http.ResponseWriter, r *http.Request) error {
	p := platformUser(r)
	if r.FormValue("format") == "json" {
		if p == nil {
			return httpx.JSON(w, 200, map[string]bool{"authenticated": false})
		}
		return httpx.JSON(w, 200, struct {
			OK       bool   `json:"authenticated"`
			UserID   int64  `json:"user_id"`
			Username string `json:"username"`
			Role     int    `json:"priv"`
			MemberID int64  `json:"current_customer_id"`
			Member   string `json:"current_customer"`
		}{true, p.UserID, p.Username, platformRoleNumber[p.Role], p.MemberID, p.MemberName})
	}
	answer := "No"
	if p != nil {
		answer = "Yes, as: " + p.Username
	}
	return platformPlain(w, "Peerloom API\n\nAuthenticated: "+answer+"\n\n")
}
