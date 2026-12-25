package api

import (
	"database/sql"
	"net/http"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// Only switches in service count: a decommissioned one keeps its old data.
const (
	networkOpticPorts  = `s.active = 1 AND coalesce(t.mau->>'type','') <> '' AND t.missing = 0`
	networkUnusedOptic = networkOpticPorts + ` AND s.poll = 1 AND coalesce(t.oper_state,0) <> 1 AND t.role <> 'management'`
)

func (a *API) networkOpticRoutes(r chi.Router) {
	// How many modules of each type are installed.
	handle(r, "GET", "/optics", func(w http.ResponseWriter, r *http.Request) error {
		type kind struct {
			ID     int    `json:"id"` // position in the list
			Type   string `json:"type"`
			Total  int    `json:"total"`
			Unused int    `json:"unused"`
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT row_number() OVER (ORDER BY count(*) DESC, t.mau->>'type'), t.mau->>'type', count(*), count(*) FILTER (WHERE `+networkUnusedOptic+`)
			FROM switch_ports t JOIN switches s ON s.id = t.switch_id WHERE `+networkOpticPorts+` GROUP BY 2 ORDER BY 1`)
		kinds, err := collect(rs, err, func(rs *sql.Rows, k *kind) error { return rs.Scan(&k.ID, &k.Type, &k.Total, &k.Unused) })
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, Page[kind]{kinds, len(kinds)})
	})
	// The ports behind those numbers.
	handle(r, "GET", "/optics/ports", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, networkPortSorts, "switch")
		where := networkPortSearch + ` AND ` + networkOpticPorts
		if r.URL.Query().Get("unused") != "" {
			where = networkPortSearch + ` AND ` + networkUnusedOptic
		}
		where, args := networkWhere(r, where, []any{q.Search}, map[string]string{"type": "t.mau->>'type' = ?", "switch": "t.switch_id = ?"})
		page, err := networkList(r.Context(), a.DB, networkPortFrom, where, q.Order, args, q.Limit, q.Offset, networkScanPort)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
	// Ports whose real speed differs from the agreed one, on all switches.
	handle(r, "GET", "/speed-mismatches", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, networkPortSorts, "switch")
		page, err := networkList(r.Context(), a.DB, networkPortFrom, networkPortSearch+` AND s.active = 1 AND `+networkMismatch, q.Order, []any{q.Search}, q.Limit, q.Offset, networkScanPort)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, page)
	})
}
