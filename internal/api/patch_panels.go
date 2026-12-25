package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// PatchPanelFields is what an operator edits.
type PatchPanelFields struct {
	Name              string  `json:"name"`
	ColoReference     string  `json:"coloReference"` // the facility's own name for it, printed on letters
	RackID            int64   `json:"rackId"`
	Cable             string  `json:"cable"`
	Connector         string  `json:"connector"`
	ColoNumbering     string  `json:"coloNumbering"`
	PortPrefix        string  `json:"portPrefix"`
	InstalledOn       *string `json:"installedOn"`
	DefaultChargeable string  `json:"defaultChargeable"`
	UPosition         *int    `json:"uPosition"`
	Mounted           *string `json:"mounted"`
	Notes             string  `json:"notes"`   // directions for facility staff, included in mail
	Version           int64   `json:"version"` // see fresh
}

type PatchPanel struct {
	ID int64 `json:"id"`
	PatchPanelFields
	Active     bool   `json:"active"`
	Rack       string `json:"rack"`
	FacilityID int64  `json:"facilityId"`
	Facility   string `json:"facility"`
	Total      int    `json:"total"`
	Free       int    `json:"free"`    // available or prewired
	Freeing    int    `json:"freeing"` // waiting for a cease, still occupied
}

// PatchPorts describes ports to add. Numbers follow the highest one in use.
type PatchPorts struct {
	Count  int    `json:"count"`
	Paired bool   `json:"paired"`
	State  string `json:"state"`
}

var (
	patchCharges = []string{"yes", "no", "half", "other"}
	patchOwners  = []string{"member", "ixp", "provider", "facility", "other"}
	patchLinks   = []string{"connected", "disabled", "notconnected", "awaitingxconnect", "quarantine"}
	patchIdle    = []string{patchAvailable, patchReserved, patchOther} // states that need no further details
)

func (p *PatchPanelFields) validate(c check, today string) {
	c.line("name", &p.Name, true, 255)
	c.line("coloReference", &p.ColoReference, true, 255)
	c.line("portPrefix", &p.PortPrefix, false, 20)
	c.text("notes", &p.Notes, false, 65535)
	patchOneOf(c, "cable", p.Cable, "utp", "smf", "mmf", "other")
	patchOneOf(c, "connector", p.Connector, "rj45", "sc", "lc", "mu", "other")
	patchOneOf(c, "coloNumbering", p.ColoNumbering, "simplex", "duplex")
	patchOneOf(c, "defaultChargeable", p.DefaultChargeable, patchCharges...)
	if p.Mounted != nil {
		patchOneOf(c, "mounted", *p.Mounted, "front", "rear")
	}
	if p.UPosition != nil && (*p.UPosition < 1 || *p.UPosition > 100) {
		c["uPosition"] = "range"
	}
	patchDate(c, "installedOn", p.InstalledOn, today)
	if p.RackID == 0 {
		c["rackId"] = "required"
	}
}

func (p *PatchPorts) validate(c check, field string, least int) {
	if p.Count < least || p.Count > 1000 {
		c[field] = "range"
	}
	if p.State == "" {
		p.State = patchAvailable
	}
	patchOneOf(c, "state", p.State, patchIdle...)
}

const patchPanelSelect = `SELECT pa.id, pa.name, pa.colo_reference, pa.rack_id, pa.cable, pa.connector, pa.colo_numbering, pa.port_prefix, pa.installed_on, pa.default_chargeable, pa.u_position, pa.mounted, coalesce(pa.notes,''),
	pa.active, r.name, f.id, f.name, (SELECT count(*) FROM patch_ports WHERE panel_id = pa.id), (SELECT count(*) FROM patch_ports WHERE panel_id = pa.id AND state IN ('available','prewired')),
	(SELECT count(*) FROM patch_ports WHERE panel_id = pa.id AND state = 'awaiting_cease'), pa.version`
const patchPanelFrom = ` FROM patch_panels pa JOIN racks r ON r.id = pa.rack_id JOIN facilities f ON f.id = r.facility_id`

func (p *PatchPanel) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&p.ID, &p.Name, &p.ColoReference, &p.RackID, &p.Cable, &p.Connector, &p.ColoNumbering, &p.PortPrefix, &p.InstalledOn, &p.DefaultChargeable, &p.UPosition, &p.Mounted, &p.Notes,
		&p.Active, &p.Rack, &p.FacilityID, &p.Facility, &p.Total, &p.Free, &p.Freeing, &p.Version)
}

func getPatchPanel(ctx context.Context, q patchQuerier, id int64) (p PatchPanel, err error) {
	err = p.scan(q.QueryRowContext(ctx, patchPanelSelect+patchPanelFrom+` WHERE pa.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Patch panel")
	}
	return p, err
}

type patchChoice struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	FacilityID int64  `json:"facilityId,omitempty"`
	CountsFrom string `json:"countsFrom,omitempty"` // of a rack: the end that rack units are counted from
}

func patchChoices(ctx context.Context, q patchQuerier, query string, args ...any) ([]patchChoice, error) {
	rs, err := q.QueryContext(ctx, query, args...)
	return collect(rs, err, func(rs *sql.Rows, c *patchChoice) error { return rs.Scan(&c.ID, &c.Name, &c.FacilityID, &c.CountsFrom) })
}

func (a *API) patchPanelRoutes(r chi.Router) {
	// Names for the panel form and the filters.
	handle(r, "GET", "/patch/places", func(w http.ResponseWriter, r *http.Request) error {
		facilities, err := patchChoices(r.Context(), a.DB, `SELECT id, name, 0, '' FROM facilities ORDER BY name COLLATE NOCASE`)
		if err != nil {
			return err
		}
		racks, err := patchChoices(r.Context(), a.DB, `SELECT id, name, facility_id, coalesce(u_from,'') FROM racks ORDER BY name COLLATE NOCASE`)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"facilities": facilities, "racks": racks})
	})
	handle(r, "GET", "/patch/panels", a.listPatchPanels)
	handle(r, "POST", "/patch/panels", a.createPatchPanel)
	handle(r, "GET", "/patch/panels/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.sendPatchPanel(w, r, id)
	})
	handle(r, "PUT", "/patch/panels/{id}", a.updatePatchPanel)
	handle(r, "DELETE", "/patch/panels/{id}", a.deletePatchPanel)
	handle(r, "POST", "/patch/panels/{id}/ports", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var in PatchPorts
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		c := check{}
		in.validate(c, "count", 1)
		if err := c.err(); err != nil {
			return err
		}
		ctx := r.Context()
		err = a.tx(ctx, func(tx *sql.Tx) error {
			p, err := getPatchPanel(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := addPatchPorts(ctx, tx, p, in); err != nil {
				return err
			}
			return audit(ctx, tx, "add_ports", "patch_panel", id, 0, fmt.Sprintf("%s: %d ports", p.Name, in.Count), map[string]int{"total": p.Total}, map[string]int{"total": p.Total + in.Count})
		})
		if err != nil {
			return err
		}
		return a.sendPatchPanel(w, r, id)
	})
	handle(r, "POST", "/patch/panels/{id}/active", a.setPatchPanelActive)
	handle(r, "POST", "/patch/panels/{id}/bulk", a.bulkPatchPorts)
}

func (a *API) listPatchPanels(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, map[string]string{"name": "pa.name COLLATE NOCASE", "facility": "f.name COLLATE NOCASE", "free": "19", "total": "18", "installedOn": "pa.installed_on"}, "name")
	v := r.URL.Query()
	facility, _ := strconv.ParseInt(v.Get("facility"), 10, 64)
	active := v.Get("active")
	if active != "no" && active != "all" {
		active = "yes"
	}
	const where = ` WHERE (pa.name LIKE ?1 ESCAPE '\' OR pa.colo_reference LIKE ?1 ESCAPE '\' OR r.name LIKE ?1 ESCAPE '\' OR f.name LIKE ?1 ESCAPE '\') AND (?2 = 0 OR f.id = ?2) AND (?3 = 'all' OR pa.active = (?3 = 'yes'))`
	page := Page[PatchPanel]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+patchPanelFrom+where, q.Search, facility, active).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), patchPanelSelect+patchPanelFrom+where+` ORDER BY `+q.Order+`, pa.name COLLATE NOCASE, pa.id LIMIT ?4 OFFSET ?5`, q.Search, facility, active, q.Limit, q.Offset)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, p *PatchPanel) error { return p.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// sendPatchPanel answers with the panel and every port, pairs folded together.
func (a *API) sendPatchPanel(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	var out struct {
		PatchPanel
		History int         `json:"history"`
		Files   int         `json:"files"`
		Ports   []PatchPort `json:"ports"`
	}
	var err error
	if out.PatchPanel, err = getPatchPanel(ctx, a.DB, id); err != nil {
		return err
	}
	if err := patchPanelKeeps(ctx, a.DB, id).Scan(&out.History, &out.Files); err != nil {
		return err
	}
	if out.Ports, err = a.queryPatchPorts(ctx, ` WHERE pp.pair_of_id IS NULL AND pp.panel_id = ? ORDER BY pp.number`, id); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// patchPanelKeeps counts what else goes when a panel goes.
func patchPanelKeeps(ctx context.Context, q patchQuerier, id int64) *sql.Row {
	return q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM patch_history h JOIN patch_ports p ON p.id = h.patch_port_id WHERE p.panel_id = ?1 AND h.lead_id IS NULL),
		(SELECT count(*) FROM patch_files f LEFT JOIN patch_history h ON h.id = f.history_id JOIN patch_ports p ON p.id = coalesce(f.patch_port_id, h.patch_port_id) WHERE p.panel_id = ?1)`, id)
}

func (a *API) createPatchPanel(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PatchPanelFields
		Ports PatchPorts `json:"ports"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	today, err := a.today(r.Context(), a.DB)
	if err != nil {
		return err
	}
	c := check{}
	in.PatchPanelFields.validate(c, today)
	in.Ports.validate(c, "ports", 0)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	var id int64
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if err := patchRack(ctx, tx, in.RackID); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO patch_panels (rack_id, name, colo_reference, cable, connector, colo_numbering, port_prefix, installed_on, default_chargeable, u_position, mounted, notes) VALUES (?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			in.RackID, in.Name, in.ColoReference, in.Cable, in.Connector, in.ColoNumbering, in.PortPrefix, in.InstalledOn, in.DefaultChargeable, in.UPosition, in.Mounted, in.Notes).Scan(&id)
		if err != nil {
			return err
		}
		p, err := getPatchPanel(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := addPatchPorts(ctx, tx, p, in.Ports); err != nil {
			return err
		}
		if p, err = getPatchPanel(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "patch_panel", id, 0, p.Name, nil, p)
	})
	if err != nil {
		return err
	}
	return a.sendPatchPanel(w, r, id)
}

func patchRack(ctx context.Context, tx *sql.Tx, id int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM racks WHERE id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return httpx.Invalid(map[string]string{"rackId": "gone"})
	}
	return nil
}

func addPatchPorts(ctx context.Context, tx *sql.Tx, p PatchPanel, in PatchPorts) error {
	var last int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(number), 0) FROM patch_ports WHERE panel_id = ?`, p.ID).Scan(&last); err != nil {
		return err
	}
	var lead int64
	for i := 1; i <= in.Count; i++ {
		var pair any
		if in.Paired && i%2 == 0 {
			pair = lead
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO patch_ports (panel_id, number, pair_of_id, state, chargeable, state_changed_on) VALUES (?,?,?,?,?,`+settings.Today+`) RETURNING id`,
			p.ID, last+i, pair, in.State, p.DefaultChargeable).Scan(&lead); err != nil {
			return err
		}
	}
	return nil
}

func (a *API) updatePatchPanel(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in PatchPanelFields
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	today, err := a.today(r.Context(), a.DB)
	if err != nil {
		return err
	}
	c, known := check{}, check{}
	in.validate(c, today)
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getPatchPanel(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "patch_panel", id, in.Version, old.Version, old); err != nil {
			return err
		}
		was := old.PatchPanelFields
		was.validate(known, today)
		if err := c.keep(known, was, in); err != nil {
			return err
		}
		if err := patchRack(ctx, tx, in.RackID); err != nil {
			return err
		}
		// A cable cannot run to a switch in another building.
		var apart int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM patch_ports p JOIN switch_ports sp ON sp.id = p.switch_port_id JOIN switches sw ON sw.id = sp.switch_id JOIN racks r ON r.id = sw.rack_id
			WHERE p.panel_id = ? AND r.facility_id <> (SELECT facility_id FROM racks WHERE id = ?)`, id, in.RackID).Scan(&apart); err != nil {
			return err
		}
		if apart > 0 && in.RackID != old.RackID {
			return httpx.Invalid(map[string]string{"rackId": "other_facility"})
		}
		if _, err := tx.ExecContext(ctx, `UPDATE patch_panels SET rack_id=?, name=?, colo_reference=?, cable=?, connector=?, colo_numbering=?, port_prefix=?, installed_on=?, default_chargeable=?, u_position=?, mounted=?, notes=? WHERE id=?`,
			in.RackID, in.Name, in.ColoReference, in.Cable, in.Connector, in.ColoNumbering, in.PortPrefix, in.InstalledOn, in.DefaultChargeable, in.UPosition, in.Mounted, in.Notes, id); err != nil {
			return err
		}
		now, err := getPatchPanel(ctx, tx, id)
		if err != nil {
			return err
		}
		return audit(ctx, tx, "update", "patch_panel", id, 0, now.Name, old, now)
	})
	if err != nil {
		return err
	}
	return a.sendPatchPanel(w, r, id)
}

// setPatchPanelActive retires a panel or brings it back. Only a panel whose
// ports are all free may be retired, and the reply names the ones in the way.
func (a *API) setPatchPanelActive(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Active *bool `json:"active"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Active == nil {
		return httpx.Invalid(map[string]string{"active": "required"})
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPanel(ctx, tx, id)
		if err != nil || p.Active == *in.Active {
			return err
		}
		action := "activate"
		if !*in.Active {
			action = "deactivate"
			rs, err := tx.QueryContext(ctx, `SELECT 'patch_port', p.id, a.port_prefix || p.number FROM patch_ports p JOIN patch_panels a ON a.id = p.panel_id WHERE p.panel_id = ? AND p.pair_of_id IS NULL AND p.state NOT IN ('available','prewired') ORDER BY p.number LIMIT 20`, id)
			busy, err := collect(rs, err, func(rs *sql.Rows, b *Blocker) error { return rs.Scan(&b.Kind, &b.ID, &b.Label) })
			if err != nil {
				return err
			}
			if len(busy) > 0 {
				return patchConflict("panel_busy", "Some ports of this panel are not free", busy)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE patch_panels SET active = ? WHERE id = ?`, *in.Active, id); err != nil {
			return err
		}
		now := p
		now.Active = *in.Active
		return audit(ctx, tx, action, "patch_panel", id, 0, p.Name, p, now)
	})
	if err != nil {
		return err
	}
	return a.sendPatchPanel(w, r, id)
}

// bulkPatchPorts changes many unused ports at once. With "preview" it only
// says how many would change.
func (a *API) bulkPatchPorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Action  string `json:"action"`
		State   string `json:"state"`
		Preview bool   `json:"preview"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	// Unused: no member, no switch port, nobody working on it and nothing left
	// of an earlier connection. A broken port stays broken until somebody says
	// it is repaired.
	const unused = `l.panel_id = ?1 AND l.pair_of_id IS NULL AND l.member_id IS NULL AND l.switch_port_id IS NULL AND l.internal_use = 0 AND l.id NOT IN (SELECT patch_port_id FROM patch_leftovers)`
	// The first query yields the ports to change, the second changes one.
	var find, change string
	args := []any{id}
	c := check{}
	patchOneOf(c, "action", in.Action, "state", "pair", "split")
	switch in.Action {
	case "state":
		patchOneOf(c, "state", in.State, patchIdle...)
		find = `SELECT l.id FROM patch_ports l WHERE ` + unused + ` AND l.state IN ('available','reserved','other') AND l.state <> ?2`
		change = `UPDATE patch_ports SET state = ?2, state_reason = NULL, state_changed_on = ` + settings.Today + ` WHERE id = ?1`
		args = append(args, in.State)
	case "pair":
		find = `SELECT l.id FROM patch_ports l JOIN patch_ports n ON n.panel_id = l.panel_id AND n.number = l.number + 1 WHERE ` + unused + ` AND l.number % 2 = 1 AND l.state = 'available' AND n.state = 'available' AND n.pair_of_id IS NULL AND n.id NOT IN (SELECT patch_port_id FROM patch_leftovers)
			AND NOT EXISTS (SELECT 1 FROM patch_ports x WHERE x.pair_of_id IN (l.id, n.id))`
		change = `UPDATE patch_ports SET pair_of_id = ?1 WHERE panel_id = (SELECT panel_id FROM patch_ports WHERE id = ?1) AND number = (SELECT number + 1 FROM patch_ports WHERE id = ?1)`
	case "split":
		find = `SELECT l.id FROM patch_ports l WHERE ` + unused + ` AND EXISTS (SELECT 1 FROM patch_ports s WHERE s.pair_of_id = l.id)`
		change = `UPDATE patch_ports SET pair_of_id = NULL, state_reason = (SELECT state_reason FROM patch_ports WHERE id = ?1) WHERE pair_of_id = ?1`
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	changed := 0
	err = a.portsStep(ctx, in.Preview, func(tx *sql.Tx) error {
		p, err := getPatchPanel(ctx, tx, id)
		if err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, find, args...)
		ids, err := collect(rs, err, func(rs *sql.Rows, n *int64) error { return rs.Scan(n) })
		if err != nil {
			return err
		}
		changed = len(ids)
		if in.Preview || changed == 0 {
			return nil
		}
		for _, n := range ids {
			do := []any{n}
			if in.Action == "state" {
				do = append(do, in.State)
			}
			if _, err := tx.ExecContext(ctx, change, do...); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "bulk_"+in.Action, "patch_panel", id, 0, fmt.Sprintf("%s: %d ports", p.Name, changed), nil, map[string]any{"ports": changed, "state": in.State})
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]int{"changed": changed})
}

// deletePatchPanel removes a retired panel with its ports, history and files.
func (a *API) deletePatchPanel(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var keys []string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPanel(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Active {
			return patchConflict("panel_active", "Deactivate the panel first", nil)
		}
		// Imported panels can be inactive and still in use.
		if err := refuseIfUsed(ctx, tx, id, `SELECT 'patch_port', p.id, a.port_prefix || p.number FROM patch_ports p JOIN patch_panels a ON a.id = p.panel_id WHERE p.state IN ('awaiting_xconnect','connected','awaiting_cease') AND p.pair_of_id IS NULL AND p.panel_id = ?`); err != nil {
			return err
		}
		var history, files int
		if err := patchPanelKeeps(ctx, tx, id).Scan(&history, &files); err != nil {
			return err
		}
		if err := patchConfirm(r, p.Name, p.Total > 0, map[string]int{"ports": p.Total, "history": history, "files": files}); err != nil {
			return err
		}
		if keys, err = patchFileKeys(ctx, tx, `p.panel_id = ?`, id); err != nil {
			return err
		}
		// Second strands first, so no pair is left without its lead.
		for _, q := range []string{`DELETE FROM patch_ports WHERE panel_id = ? AND pair_of_id IS NOT NULL`, `DELETE FROM patch_ports WHERE panel_id = ?`, `DELETE FROM patch_panels WHERE id = ?`} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "delete", "patch_panel", id, 0, fmt.Sprintf("%s: %d ports, %d past connections, %d files", p.Name, p.Total, history, files), p, nil)
	})
	if err != nil {
		return err
	}
	return a.patchGone(w, keys)
}

// patchConfirm asks for the exact name before something with content goes.
func patchConfirm(r *http.Request, name string, needed bool, loses any) error {
	if !needed || r.URL.Query().Get("confirm") == name {
		return nil
	}
	return patchConflict("confirm_name", "Type the name to confirm", loses)
}

// patchGone deletes stored files once their records are gone. The records stay
// deleted when that fails, and the reply says how many files are left over.
func (a *API) patchGone(w http.ResponseWriter, keys []string) error {
	left := 0
	for _, k := range keys {
		if err := os.Remove(a.patchPath(k)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Error("stored file could not be deleted", "path", a.patchPath(k), "err", err)
			left++
		}
	}
	return httpx.JSON(w, 200, map[string]int{"filesLeft": left})
}
