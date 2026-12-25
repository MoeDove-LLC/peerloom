package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

func (a *API) patchPortRoutes(r chi.Router) {
	handle(r, "GET", "/patch/ports", a.listPatchPorts)
	handle(r, "GET", "/patch/ports/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		return a.sendPatchPort(w, r, id)
	})
	handle(r, "PATCH", "/patch/ports/{id}", a.correctPatchPort)
	handle(r, "DELETE", "/patch/ports/{id}", a.deletePatchPort)
	handle(r, "GET", "/patch/ports/{id}/choices", a.patchPortChoices)
	handle(r, "GET", "/patch/ports/{id}/targets", a.patchMoveTargets)
	handle(r, "GET", "/patch/ports/{id}/history", a.patchPortHistory)
	handle(r, "GET", "/patch/ports/{id}/timeline", a.patchPortTimeline)
}

// queryPatchPorts loads ports for a list. Notes stay out of lists.
func (a *API) queryPatchPorts(ctx context.Context, tail string, args ...any) ([]PatchPort, error) {
	set, err := loadPatchSettings(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT `+patchColumns+patchTables+tail, args...)
	return collect(rs, err, func(rs *sql.Rows, p *PatchPort) error {
		if err := p.scan(rs); err != nil {
			return err
		}
		p.finish(set.ValidDays)
		p.Notes, p.PrivateNotes = "", ""
		return nil
	})
}

var patchRefPattern = regexp.MustCompile(`(?i)^PPP-?0*([1-9][0-9]{0,17})$`)

const patchNeedsWork = `(pp.state IN ('awaiting_xconnect','awaiting_cease') OR (pp.state = 'connected' AND l.state = 'awaitingxconnect') OR (pp.state = 'prewired' AND l.state = 'connected') OR pp.id IN (SELECT patch_port_id FROM patch_problems) OR (pp.state <> 'other' AND pp.id IN (SELECT patch_port_id FROM patch_leftovers)))`

func (a *API) listPatchPorts(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, map[string]string{
		"reference": "pp.id", "panel": "pa.name COLLATE NOCASE", "facility": "f.name COLLATE NOCASE", "member": "m.display_name COLLATE NOCASE", "state": "pp.state",
		"assignedOn": "pp.assigned_on", "stateChangedOn": "pp.state_changed_on", "coloCircuitRef": "pp.colo_circuit_ref",
	}, "panel")
	v := r.URL.Query()
	num := func(key string) int64 { n, _ := strconv.ParseInt(v.Get(key), 10, 64); return n }
	where := []string{`pp.pair_of_id IS NULL`} // a second strand is never a row of its own
	var args []any
	add := func(cond string, vals ...any) {
		for _, val := range vals {
			args = append(args, val)
			cond = strings.Replace(cond, "?", "?"+strconv.Itoa(len(args)), 1)
		}
		where = append(where, cond)
	}
	for key, col := range map[string]string{"panel": "pp.panel_id", "facility": "f.id", "rack": "r.id", "member": "pp.member_id"} {
		if n := num(key); n > 0 {
			add(col+" = ?", n)
		}
	}
	if s := v.Get("state"); s != "" {
		add("pp.state = ?", s)
	}
	if s := v.Get("cable"); s != "" {
		add("pa.cable = ?", s)
	}
	// Free now and free soon are different answers: a port waiting for its
	// cease still has somebody's cable in it.
	switch v.Get("free") {
	case "now":
		where = append(where, `pp.state IN ('available','prewired') AND pa.active = 1`)
	case "soon":
		where = append(where, `pp.state = 'awaiting_cease' AND pa.active = 1`)
	}
	if v.Get("attention") != "" {
		where = append(where, patchNeedsWork)
	}
	if text := strings.TrimSpace(v.Get("q")); text != "" {
		if m := patchRefPattern.FindStringSubmatch(text); m != nil {
			n, _ := strconv.ParseInt(m[1], 10, 64)
			add(`pp.id = (SELECT coalesce(pair_of_id, id) FROM patch_ports WHERE id = ?)`, n)
		} else {
			// Word by word, so that a port is found by the name on the screen, such as "PP-1 F1/F2".
			typed := q.Search[1 : len(q.Search)-1] // without the signs for "anywhere"
			words := strings.FieldsFunc(typed, func(r rune) bool { return unicode.IsSpace(r) || r == '·' || r == '/' })
			if len(words) == 0 {
				words = []string{typed}
			}
			cols := []string{"pa.name", "pa.colo_reference", portsCrossName, "m.display_name", "m.name", "pp.colo_circuit_ref", "pp.colo_billing_ref", "pp.ticket_ref", "pp.description", "sw.name || ' ' || sp.name"}
			for _, word := range words {
				args = append(args, "%"+word+"%")
				like := ` LIKE ?` + strconv.Itoa(len(args)) + ` ESCAPE '\'`
				where = append(where, "("+strings.Join(cols, like+" OR ")+like+")")
			}
		}
	}
	tail := " WHERE " + strings.Join(where, " AND ")
	page := Page[PatchPort]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+patchTables+tail, args...).Scan(&page.Total); err != nil {
		return err
	}
	var err error
	if page.Items, err = a.queryPatchPorts(r.Context(), fmt.Sprintf(`%s ORDER BY %s, pa.name COLLATE NOCASE, pa.id, pp.number LIMIT %d OFFSET %d`, tail, q.Order, q.Limit, q.Offset), args...); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

// sendPatchPort answers with everything the port panel shows.
func (a *API) sendPatchPort(w http.ResponseWriter, r *http.Request, id int64) error {
	p, err := getPatchPort(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	files, err := patchFilesOf(r.Context(), a.DB, `f.patch_port_id = ?`, p.ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		PatchPort
		FileList []PatchFile `json:"fileList"`
	}{p, files})
}

// PatchDetails are facts that can be corrected without taking a step. State
// and member are not among them: those change through actions only.
type PatchDetails struct {
	Description      string  `json:"description"`
	Notes            string  `json:"notes"`
	PrivateNotes     string  `json:"privateNotes"`
	InternalUse      bool    `json:"internalUse"`
	Chargeable       string  `json:"chargeable"`
	OwnedBy          *string `json:"ownedBy"`
	ColoCircuitRef   string  `json:"coloCircuitRef"`
	ColoBillingRef   string  `json:"coloBillingRef"`
	TicketRef        string  `json:"ticketRef"`
	SwitchPortID     *int64  `json:"switchPortId"`
	AssignedOn       *string `json:"assignedOn"`
	ConnectedOn      *string `json:"connectedOn"`
	CeaseRequestedOn *string `json:"ceaseRequestedOn"`
}

func (d *PatchDetails) validate(c check, today string) {
	c.line("description", &d.Description, false, 255)
	c.text("notes", &d.Notes, false, 65535)
	c.text("privateNotes", &d.PrivateNotes, false, 65535)
	c.line("coloCircuitRef", &d.ColoCircuitRef, false, 255)
	c.line("coloBillingRef", &d.ColoBillingRef, false, 255)
	c.line("ticketRef", &d.TicketRef, false, 255)
	patchOneOf(c, "chargeable", d.Chargeable, patchCharges...)
	if d.OwnedBy != nil {
		patchOneOf(c, "ownedBy", *d.OwnedBy, patchOwners...)
	}
	patchDate(c, "assignedOn", d.AssignedOn, today)
	patchDate(c, "connectedOn", d.ConnectedOn, today)
	patchDate(c, "ceaseRequestedOn", d.CeaseRequestedOn, today)
	before := func(first, second *string) bool { return first != nil && second != nil && *second < *first }
	if c["connectedOn"] == "" && before(d.AssignedOn, d.ConnectedOn) {
		c["connectedOn"] = "date_order"
	}
	if c["ceaseRequestedOn"] == "" && (before(d.AssignedOn, d.CeaseRequestedOn) || before(d.ConnectedOn, d.CeaseRequestedOn)) {
		c["ceaseRequestedOn"] = "date_order"
	}
}

func (p *PatchPort) details() PatchDetails {
	return PatchDetails{Description: p.Description, Notes: p.Notes, PrivateNotes: p.PrivateNotes, InternalUse: p.InternalUse, Chargeable: p.Chargeable, OwnedBy: p.OwnedBy, ColoCircuitRef: p.ColoCircuitRef,
		ColoBillingRef: p.ColoBillingRef, TicketRef: p.TicketRef, SwitchPortID: p.SwitchPortID, AssignedOn: p.AssignedOn, ConnectedOn: p.ConnectedOn, CeaseRequestedOn: p.CeaseRequestedOn}
}

// correctPatchPort changes only the fields that are sent.
func (a *API) correctPatchPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var sent map[string]json.RawMessage
	if err := httpx.Decode(w, r, &sent); err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		old, err := getPatchPort(ctx, tx, id)
		if err != nil {
			return err
		}
		d := old.details()
		if err := patchApply(sent, &d); err != nil {
			return err
		}
		c := check{}
		d.validate(c, old.today)
		used := patchInUse(old.State)
		if !used {
			// Members read these, so nothing written on a free port may wait
			// there for whoever gets it next.
			for field, set := range map[string]bool{"notes": d.Notes != old.Notes, "coloCircuitRef": d.ColoCircuitRef != old.ColoCircuitRef, "coloBillingRef": d.ColoBillingRef != old.ColoBillingRef, "ticketRef": d.TicketRef != old.TicketRef,
				"internalUse": d.InternalUse && !old.InternalUse, "assignedOn": !patchSame(d.AssignedOn, old.AssignedOn), "connectedOn": !patchSame(d.ConnectedOn, old.ConnectedOn), "ceaseRequestedOn": !patchSame(d.CeaseRequestedOn, old.CeaseRequestedOn)} {
				if set {
					c[field] = "not_allocated"
				}
			}
		}
		required := func(when bool, field string, v *string) {
			if when && v == nil && c[field] == "" {
				c[field] = "required"
			}
		}
		_, dated := sent["assignedOn"]
		required(used && dated, "assignedOn", d.AssignedOn)
		_, dated = sent["connectedOn"]
		required(old.State == patchConnected && dated, "connectedOn", d.ConnectedOn)
		_, dated = sent["ceaseRequestedOn"]
		required(old.State == patchCeasing && dated, "ceaseRequestedOn", d.CeaseRequestedOn)
		if err := c.keepLines(old.details(), d); err != nil {
			return err
		}
		if !patchSame(d.SwitchPortID, old.SwitchPortID) && d.SwitchPortID != nil {
			if err := patchCheckSwitchPort(ctx, tx, old, *d.SwitchPortID, old.MemberID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE patch_ports SET description=nullif(?,''), notes=nullif(?,''), private_notes=nullif(?,''), internal_use=?, chargeable=?, owned_by=?, colo_circuit_ref=nullif(?,''), colo_billing_ref=nullif(?,''), ticket_ref=nullif(?,''),
			switch_port_id=?, assigned_on=?, connected_on=?, cease_requested_on=? WHERE id=?`, d.Description, d.Notes, d.PrivateNotes, d.InternalUse, d.Chargeable, d.OwnedBy, d.ColoCircuitRef, d.ColoBillingRef, d.TicketRef,
			d.SwitchPortID, d.AssignedOn, d.ConnectedOn, d.CeaseRequestedOn, old.ID); err != nil {
			return taken(err, "patch_ports.switch_port_id", "switchPortId")
		}
		now, err := getPatchPort(ctx, tx, old.ID)
		if err != nil {
			return err
		}
		// Imported data may already be wrong. A correction may leave it so, but
		// must not add a new problem.
		for _, problem := range now.Problems {
			if !slices.Contains(old.Problems, problem) {
				return patchConflict("inconsistent", "The change does not fit the state of this port", now.Problems)
			}
		}
		return audit(ctx, tx, "update", "patch_port", old.ID, patchOwner(old), patchLabel(old), old.details(), now.details())
	})
	if err != nil {
		return err
	}
	return a.sendPatchPort(w, r, id)
}

// patchApply lays the sent fields over v and rejects names v does not have.
func patchApply(sent map[string]json.RawMessage, v any) error {
	b, err := json.Marshal(sent)
	if err != nil {
		return err
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return &httpx.Error{Status: 400, Code: "bad_json", Message: "Invalid request body: " + err.Error()}
	}
	return nil
}

func patchSame[T comparable](a, b *T) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func patchOwner(p PatchPort) int64 {
	if p.MemberID == nil {
		return 0
	}
	return *p.MemberID
}

func patchLabel(p PatchPort) string { return p.Reference + " " + p.Panel + " " + p.Name }

// patchCheckSwitchPort makes sure a cable from the panel can end there and that
// it does not land on another member's port.
func patchCheckSwitchPort(ctx context.Context, q patchQuerier, p PatchPort, id int64, member *int64) error {
	var facility int64
	var holder *int64
	err := q.QueryRowContext(ctx, `SELECT r.facility_id, po.member_id FROM switch_ports sp JOIN switches sw ON sw.id = sp.switch_id JOIN racks r ON r.id = sw.rack_id
		LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports po ON po.id = l.port_id WHERE sp.id = ?`, id).Scan(&facility, &holder)
	code := ""
	switch {
	case err == sql.ErrNoRows:
		code = "gone"
	case err != nil:
		return err
	case facility != p.FacilityID:
		code = "other_facility"
	case member != nil && holder != nil && *holder != *member:
		code = "other_member"
	default:
		return nil
	}
	return httpx.Invalid(map[string]string{"switchPortId": code})
}

func (a *API) deletePatchPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var keys []string
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPort(ctx, tx, id)
		if err != nil {
			return err
		}
		if patchInUse(p.State) || p.State == patchPrewired || p.MemberID != nil {
			return patchConflict("port_in_use", "Cease the cross-connect or remove its cabling first", nil)
		}
		if err := patchConfirm(r, p.Name, p.History > 0 || p.Files > 0, map[string]int{"history": p.History, "files": p.Files}); err != nil {
			return err
		}
		if keys, err = patchFileKeys(ctx, tx, `? IN (p.id, p.pair_of_id)`, p.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM patch_ports WHERE pair_of_id = ?`, p.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM patch_ports WHERE id = ?`, p.ID); err != nil {
			return err
		}
		return audit(ctx, tx, "delete", "patch_port", p.ID, 0, patchLabel(p), p.details(), nil)
	})
	if err != nil {
		return err
	}
	return a.patchGone(w, keys)
}

// patchPortChoices lists what the allocation form offers. Switch ports that
// cannot be used are included with the reason, so nobody has to guess.
func (a *API) patchPortChoices(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := getPatchPort(ctx, a.DB, id)
	if err != nil {
		return err
	}
	type member struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Short string `json:"short"`
		ASN   *int64 `json:"asn"`
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name, coalesce(short_name,''), asn FROM members WHERE kind <> 'associate' AND (left_on IS NULL OR left_on >= `+settings.Today+`) ORDER BY display_name COLLATE NOCASE`)
	members, err := collect(rs, err, func(rs *sql.Rows, m *member) error { return rs.Scan(&m.ID, &m.Name, &m.Short, &m.ASN) })
	if err != nil {
		return err
	}
	type switchPort struct {
		ID        int64   `json:"id"`
		SwitchID  int64   `json:"switchId"`
		Switch    string  `json:"switch"`
		Name      string  `json:"name"`
		MemberID  *int64  `json:"memberId"`
		Member    string  `json:"member"`
		LinkState *string `json:"linkState"`
		UsedBy    string  `json:"usedBy"` // reference of the cross-connect that has it
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT sp.id, sw.id, sw.name, sp.name, po.member_id, coalesce(m.display_name,''), l.state, u.id
		FROM switch_ports sp JOIN switches sw ON sw.id = sp.switch_id JOIN racks r ON r.id = sw.rack_id LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports po ON po.id = l.port_id LEFT JOIN members m ON m.id = po.member_id
		LEFT JOIN patch_ports u ON u.switch_port_id = sp.id AND u.id <> ?2 WHERE r.facility_id = ?1 AND ((sw.active = 1 AND sp.active = 1) OR sp.id = ?3) ORDER BY sw.name COLLATE NOCASE, sp.if_index, sp.id`, p.FacilityID, p.ID, p.SwitchPortID)
	ports, err := collect(rs, err, func(rs *sql.Rows, s *switchPort) error {
		var used *int64
		err := rs.Scan(&s.ID, &s.SwitchID, &s.Switch, &s.Name, &s.MemberID, &s.Member, &s.LinkState, &used)
		if used != nil {
			s.UsedBy = patchReference(*used)
		}
		return err
	})
	if err != nil {
		return err
	}
	partners, err := a.queryPatchPorts(ctx, ` WHERE pp.panel_id = ? AND pp.id <> ? AND pp.pair_of_id IS NULL AND s.id IS NULL AND pp.state = 'available' AND pp.id NOT IN (SELECT patch_port_id FROM patch_leftovers) ORDER BY pp.number`, p.PanelID, p.ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"members": members, "switchPorts": ports, "partners": patchSlots(partners), "chargeable": p.panelCharge})
}

type patchSlot struct {
	ID      int64  `json:"id"`
	PanelID int64  `json:"panelId"`
	Panel   string `json:"panel"`
	Name    string `json:"name"`
	Number  int    `json:"number"`
	Paired  bool   `json:"paired"`
	State   string `json:"state"`
}

func patchSlots(ports []PatchPort) []patchSlot {
	out := make([]patchSlot, 0, len(ports))
	for _, p := range ports {
		out = append(out, patchSlot{p.ID, p.PanelID, p.Panel, p.Name, p.Number, p.PairID != nil, p.State})
	}
	return out
}

// patchMoveTargets lists free ports that the same cable can reach.
func (a *API) patchMoveTargets(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	p, err := getPatchPort(r.Context(), a.DB, id)
	if err != nil {
		return err
	}
	ports, err := a.queryPatchPorts(r.Context(), ` WHERE pp.pair_of_id IS NULL AND pp.id <> ?1 AND pp.state IN ('available','prewired') AND pa.active = 1 AND f.id = ?2 AND pa.cable = ?3 AND (?4 OR s.id IS NULL) ORDER BY pa.name COLLATE NOCASE, pa.id, pp.number`,
		p.ID, p.FacilityID, p.Cable, p.PairID != nil)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"targets": patchSlots(ports)})
}

// patchPortTimeline merges changes and mail, newest first.
func (a *API) patchPortTimeline(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := getPatchPort(ctx, a.DB, id)
	if err != nil {
		return err
	}
	type event struct {
		ID      int64           `json:"id"`
		At      string          `json:"at"`
		Who     string          `json:"who"`
		Action  string          `json:"action"`
		Summary string          `json:"summary"`
		Changes json.RawMessage `json:"changes"`
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT l.id, l.at, `+auditActor+`, l.action, l.summary, l.changes FROM audit_log l LEFT JOIN users u ON u.id = l.actor_id WHERE l.entity = 'patch_port' AND l.entity_id = ? ORDER BY l.id DESC LIMIT 100`, p.ID)
	events, err := collect(rs, err, func(rs *sql.Rows, e *event) error {
		var changes string
		err := rs.Scan(&e.ID, &e.At, &e.Who, &e.Action, &e.Summary, &changes)
		e.Changes = json.RawMessage(changes)
		return err
	})
	if err != nil {
		return err
	}
	mails, err := patchMailsOf(ctx, a.DB, `patch_port_id = ?`, p.ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"events": events, "mails": mails})
}
