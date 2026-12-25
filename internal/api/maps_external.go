package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
)

// ExternalMap is a map that another program draws, for example PHP Weathermap.
// Pages show it in a frame.
type ExternalMap struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"` // also in the menu
	URL     string `json:"url"`
	Height  int    `json:"frameHeight"` // in pixels
	MinRole string `json:"minRole"`
	Version int64  `json:"version"` // see fresh
}

const externalMapColumns = `SELECT id, name, url, height, min_role, version FROM external_maps`

func (m *ExternalMap) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&m.ID, &m.Name, &m.URL, &m.Height, &m.MinRole, &m.Version)
}

func getExternalMap(ctx context.Context, q rowQuerier, id int64) (m ExternalMap, err error) {
	err = m.scan(q.QueryRowContext(ctx, externalMapColumns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Map")
	}
	return m, err
}

// mapHost is what a Content-Security-Policy can name: no IPv6 address, and
// names in other scripts only in their form with "xn--".
var mapHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// mapOrigin is the part of an address that the Content-Security-Policy of a
// frame allows.
func mapOrigin(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || !mapHost.MatchString(u.Hostname()) {
		return "", false
	}
	usual := map[string]string{"https": "443", "http": "80"}[u.Scheme]
	port, err := strconv.Atoi(cmp.Or(u.Port(), usual))
	if err != nil || port < 1 || port > 65535 {
		return "", false
	}
	origin := u.Scheme + "://" + strings.ToLower(u.Hostname())
	if n := strconv.Itoa(port); n != usual {
		origin += ":" + n
	}
	return origin, true
}

func (m *ExternalMap) check(site string) check {
	c := check{}
	c.line("name", &m.Name, true, 100)
	c.line("url", &m.URL, true, 2000)
	if m.URL != "" && !strings.Contains(m.URL, "://") {
		m.URL = "https://" + m.URL // people tend to leave it out
	}
	if _, ok := mapOrigin(m.URL); c["url"] == "" && !ok {
		c["url"] = "map_address"
	} else if ok && strings.HasPrefix(strings.ToLower(m.URL), "http:") && strings.HasPrefix(site, "https:") {
		c["url"] = "map_https" // browsers refuse it as a part of an encrypted page
	}
	if m.Height < 100 || m.Height > 5000 {
		c["frameHeight"] = "range"
	}
	if !slices.Contains(documentRank, m.MinRole) {
		c["minRole"] = "choice"
	}
	return c
}

// mapMenu lists the maps of others that the reader may see, in the order of the
// menu. One above the reader's role looks like one that does not exist.
func (a *API) mapMenu(w http.ResponseWriter, r *http.Request) error {
	type entry struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		URL    string `json:"url"`
		Height int    `json:"frameHeight"`
	}
	rs, err := a.DB.QueryContext(r.Context(), externalMapColumns+` ORDER BY position, id`)
	all, err := collect(rs, err, func(rs *sql.Rows, m *ExternalMap) error { return m.scan(rs) })
	if err != nil {
		return err
	}
	out, roles := []entry{}, documentRoles(platformUser(r))
	for _, m := range all {
		if slices.Contains(roles, m.MinRole) {
			out = append(out, entry{m.ID, m.Name, m.URL, m.Height})
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}

// mapFor finds a map for its reader.
func (a *API) mapFor(r *http.Request) (ExternalMap, error) {
	id, err := idParam(r)
	if err != nil {
		return ExternalMap{}, httpx.NotFound("Map")
	}
	m, err := getExternalMap(r.Context(), a.DB, id)
	if err == nil && !slices.Contains(documentRoles(platformUser(r)), m.MinRole) {
		err = httpx.NotFound("Map")
	}
	return m, err
}

// The map may run its scripts and open windows, but not lead the page around it
// somewhere else. One under the address of Peerloom itself is kept apart from
// it, or its scripts could do here whatever the reader can. Behind the map is
// white, which most of these programs count on.
var mapFramePage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>{{.Name}}</title><style>html,body{margin:0;height:100%;background:#fff}iframe{display:block;border:0;width:100%;height:100%}</style></head>
<body><iframe src="{{.URL}}" title="{{.Name}}" sandbox="allow-scripts allow-forms allow-popups{{if not .Own}} allow-same-origin allow-popups-to-escape-sandbox{{end}}"></iframe></body></html>
`))

// mapFrame is a small page of its own around a map. The interface cannot frame
// it directly: its Content-Security-Policy comes with the first page and would
// have to name the servers of all maps, to everybody, and lack those entered
// since. This one names the server of this map, to whoever may see it.
func (a *API) mapFrame(w http.ResponseWriter, r *http.Request) error {
	m, err := a.mapFor(r)
	if err != nil {
		return err
	}
	origin, ok := mapOrigin(m.URL)
	if !ok {
		return httpx.NotFound("Map")
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-src "+origin+"; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	own, _ := mapOrigin(a.BaseURL)
	return mapFramePage.Execute(w, struct {
		ExternalMap
		Own bool
	}{m, origin == own})
}

// OldMap leads from /weather-map/{id} to the page of the map with that number,
// or nowhere when the reader has none.
func (a *API) OldMap(r *http.Request) (string, error) {
	m, err := a.mapFor(r)
	var gone *httpx.Error
	if errors.As(err, &gone) && gone.Status == http.StatusNotFound {
		return "", nil
	}
	return "/traffic/maps/" + strconv.FormatInt(m.ID, 10), err
}

func (a *API) mapList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"menu": "position", "name": "name COLLATE NOCASE"}, "menu")
	const where = ` WHERE name LIKE ?1 ESCAPE '\' OR url LIKE ?1 ESCAPE '\'`
	page := Page[ExternalMap]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*) FROM external_maps`+where, q.Search).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, externalMapColumns+where+` ORDER BY `+q.Order+`, id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, m *ExternalMap) error { return m.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) mapSave(w http.ResponseWriter, r *http.Request, id int64) error {
	var in, out ExternalMap
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, ctx := in.check(a.BaseURL), r.Context()
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var before any
		action, key := "create", any(nil)
		if id != 0 {
			old, err := getExternalMap(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := fresh(ctx, tx, "external_map", id, in.Version, old.Version, old); err != nil {
				return err
			}
			before, action, key = old, "update", id
		}
		if err := c.err(); err != nil {
			return err
		}
		// A new one comes last in the menu.
		err := tx.QueryRowContext(ctx, `INSERT INTO external_maps (id, name, url, height, min_role, position) VALUES (?1,?2,?3,?4,?5,(SELECT 1 + coalesce(max(position), 0) FROM external_maps))
			ON CONFLICT (id) DO UPDATE SET name=?2, url=?3, height=?4, min_role=?5 RETURNING id`, key, in.Name, in.URL, in.Height, in.MinRole).Scan(&id)
		if err != nil {
			return err
		}
		if out, err = getExternalMap(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, action, "external_map", id, 0, out.Name, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) mapDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getExternalMap(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM external_maps WHERE id = ?`, id); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "external_map", id, 0, old.Name, old, nil)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// mapMove changes places with the map before or after it in the menu.
func (a *API) mapMove(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct{ Up bool }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		m, err := getExternalMap(ctx, tx, id)
		if err != nil {
			return err
		}
		from, to, err := changePlaces(ctx, tx, "external_maps", id, in.Up)
		if err != nil || to == 0 {
			return err
		}
		return audit(ctx, tx, "update", "external_map", id, 0, m.Name, map[string]int{"mapOrder": from}, map[string]int{"mapOrder": to})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
