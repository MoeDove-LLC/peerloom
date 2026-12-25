package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

func (a *API) patchActionRoutes(r chi.Router) {
	handle(r, "POST", "/patch/ports/{id}/actions", a.runPatchAction)
	handle(r, "POST", "/patch/ports/{id}/pair", a.pairPatchPort)
	handle(r, "POST", "/patch/ports/{id}/split", a.splitPatchPort)
	handle(r, "POST", "/patch/ports/{id}/move", a.movePatchPort)
}

// patchStep is one step in the life of a port. Which fields apply depends on
// the action; sending any other is an error, not something quietly dropped.
type patchStep struct {
	Action           string  `json:"action"`
	On               *string `json:"on"` // the day it happened, today when absent
	MemberID         *int64  `json:"memberId"`
	SwitchPortID     *int64  `json:"switchPortId"`
	PartnerID        *int64  `json:"partnerId"`
	Connected        bool    `json:"connected"`        // allocate: the cable is already there
	LinkState        *string `json:"linkState"`        // also change the member's link
	WithoutReference bool    `json:"withoutReference"` // connect although the facility's number is unknown
	KeepCable        bool    `json:"keepCable"`        // cease: leave the port prewired
	Reason           string  `json:"reason"`
	Description      string  `json:"description"`
	Notes            string  `json:"notes"`
	PrivateNotes     string  `json:"privateNotes"`
	InternalUse      bool    `json:"internalUse"`
	Chargeable       string  `json:"chargeable"`
	OwnedBy          *string `json:"ownedBy"`
	ColoCircuitRef   string  `json:"coloCircuitRef"`
	ColoBillingRef   string  `json:"coloBillingRef"`
	TicketRef        string  `json:"ticketRef"`
}

var patchStepFields = map[string][]string{
	"allocate": {"memberId", "internalUse", "switchPortId", "partnerId", "connected", "linkState", "withoutReference", "description", "notes", "chargeable", "ownedBy", "coloCircuitRef", "coloBillingRef", "ticketRef"},
	"connect":  {"coloCircuitRef", "withoutReference", "linkState", "notes"}, "request_cease": {"notes"}, "cancel_cease": {"notes"}, "cease": {"keepCable", "linkState", "notes"},
	"prewire": {"switchPortId", "description"}, "unprewire": {}, "reserve": {"reason"}, "unreserve": {}, "break": {"reason"}, "repair": {},
}

func (a *API) runPatchAction(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var sent map[string]json.RawMessage
	if err := httpx.Decode(w, r, &sent); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error { return a.patchAct(ctx, tx, id, sent) }); err != nil {
		return err
	}
	return a.sendPatchPort(w, r, id)
}

// patchAct takes one step with a port and records it. The turn-up of a port
// uses it as well, with the same fields as the request.
func (a *API) patchAct(ctx context.Context, tx *sql.Tx, id int64, sent map[string]json.RawMessage) error {
	p, err := getPatchPort(ctx, tx, id)
	if err != nil {
		return err
	}
	var action string
	json.Unmarshal(sent["action"], &action) // patchApply reports what is wrong with it
	if action == "allocate" {
		if p, err = patchClear(ctx, tx, p); err != nil {
			return err
		}
	}
	// What is not sent keeps its value: a step never wipes a field.
	d := p.details()
	in := patchStep{SwitchPortID: d.SwitchPortID, Description: d.Description, Notes: d.Notes, PrivateNotes: d.PrivateNotes, Chargeable: p.panelCharge, OwnedBy: d.OwnedBy, ColoCircuitRef: d.ColoCircuitRef, ColoBillingRef: d.ColoBillingRef, TicketRef: d.TicketRef}
	if err := patchApply(sent, &in); err != nil {
		return err
	}
	fields, known := patchStepFields[in.Action]
	if !known {
		return httpx.Invalid(map[string]string{"action": "choice"})
	}
	if !slices.Contains(p.Actions, in.Action) {
		return patchConflict("step_not_allowed", "This step is not possible in the port's current state", map[string]any{"state": p.State, "actions": p.Actions})
	}
	c := check{}
	for key := range sent {
		if key != "action" && key != "on" && key != "privateNotes" && !slices.Contains(fields, key) {
			c[key] = "not_applicable"
		}
	}
	if err := a.takePatchStep(ctx, tx, p, in, c); err != nil {
		return err
	}
	now, err := getPatchPort(ctx, tx, p.ID)
	if err != nil {
		return err
	}
	if len(now.Problems) > 0 {
		return patchConflict("inconsistent", "The change does not fit the state of this port", now.Problems)
	}
	return audit(ctx, tx, in.Action, "patch_port", p.ID, max(patchOwner(p), patchOwner(now)), patchLabel(p), patchAudit(p), patchAudit(now))
}

// patchAudit is the part of a port that a step can change.
func patchAudit(p PatchPort) any {
	return struct {
		PatchDetails
		State      string `json:"state"`
		Reason     string `json:"stateReason"`
		MemberID   *int64 `json:"memberId"`
		Member     string `json:"member"`
		SwitchPort string `json:"switchPort"`
		Pair       *int   `json:"pairNumber"`
	}{p.details(), p.State, p.StateReason, p.MemberID, p.Member, patchSwitchPort(p), p.PairNumber}
}

func patchSwitchPort(p PatchPort) string {
	if p.SwitchPortID == nil {
		return ""
	}
	return p.Switch + " :: " + p.SwitchPort
}

func (a *API) takePatchStep(ctx context.Context, tx *sql.Tx, p PatchPort, in patchStep, c check) error {
	day := p.today
	if in.On != nil {
		patchDate(c, "on", in.On, p.today)
		day = *in.On
	} else if in.Action == "cease" && p.Leftover != nil {
		day = *p.Leftover
	}
	after := func(limits ...*string) {
		for _, d := range limits {
			if d != nil && day < *d && c["on"] == "" {
				c["on"] = "date_order"
			}
		}
	}
	d := p.details()
	d.Notes, d.PrivateNotes = in.Notes, in.PrivateNotes
	state, reason, member := p.State, "", p.MemberID
	letter := false
	reference := func() {
		if d.ColoCircuitRef = in.ColoCircuitRef; d.ColoCircuitRef == "" && !in.WithoutReference {
			c["coloCircuitRef"] = "confirm_blank"
		}
	}
	switch in.Action {
	case "allocate":
		if !p.PanelActive {
			return patchConflict("panel_inactive", "This panel is not in service", nil)
		}
		d = PatchDetails{Description: in.Description, Notes: in.Notes, PrivateNotes: in.PrivateNotes, InternalUse: in.InternalUse, Chargeable: in.Chargeable, OwnedBy: in.OwnedBy, ColoCircuitRef: in.ColoCircuitRef,
			ColoBillingRef: in.ColoBillingRef, TicketRef: in.TicketRef, SwitchPortID: in.SwitchPortID, AssignedOn: &day}
		member, state, letter = in.MemberID, patchAwaiting, in.MemberID != nil
		if member == nil && !in.InternalUse {
			c["memberId"] = "required"
		}
		if in.Connected {
			state, d.ConnectedOn = patchConnected, &day
			reference()
		}
	case "connect":
		state, d.ConnectedOn = patchConnected, &day
		reference()
		after(p.AssignedOn)
	case "request_cease":
		state, d.CeaseRequestedOn = patchCeasing, &day
		after(p.AssignedOn, p.ConnectedOn)
	case "cancel_cease":
		state, d.CeaseRequestedOn = patchConnected, nil
		if p.ConnectedOn == nil {
			state = patchAwaiting
		}
	case "cease":
		if p.Leftover == nil {
			after(p.AssignedOn, p.ConnectedOn, p.CeaseRequestedOn)
		} else {
			// Its old dates cannot be corrected any more, and need not be.
			d.AssignedOn, d.ConnectedOn, d.CeaseRequestedOn = nil, nil, nil
		}
		if in.KeepCable && p.SwitchPortID == nil {
			c["keepCable"] = "no_switch_port"
		}
	case "prewire":
		state, d.Description, d.SwitchPortID = patchPrewired, in.Description, in.SwitchPortID
		if d.SwitchPortID == nil {
			c["switchPortId"] = "required"
		}
	case "unprewire":
		state, d.SwitchPortID = patchAvailable, nil
	case "reserve":
		state, reason = patchReserved, in.Reason
	case "break":
		state, reason, d.SwitchPortID = patchBroken, in.Reason, nil
	case "unreserve", "repair":
		state = patchAvailable
	}
	c.line("reason", &reason, in.Action == "break", 255)
	d.validate(c, p.today)
	if in.LinkState != nil {
		patchOneOf(c, "linkState", *in.LinkState, patchLinks...)
	}
	if err := c.keepLines(p.details(), d); err != nil {
		return err
	}
	if in.Action == "allocate" && member != nil {
		if err := patchCheckMember(ctx, tx, *member); err != nil {
			return err
		}
	}
	if d.SwitchPortID != nil && (in.Action == "allocate" || in.Action == "prewire") {
		if err := patchCheckSwitchPort(ctx, tx, p, *d.SwitchPortID, member); err != nil {
			return err
		}
	}
	if in.LinkState != nil {
		if err := patchSetLink(ctx, tx, d.SwitchPortID, *in.LinkState); err != nil {
			return err
		}
	}
	if in.Action == "cease" {
		p.Notes, p.PrivateNotes = d.Notes, d.PrivateNotes // the last words belong to the connection that ends
		if err := patchArchive(ctx, tx, p, day, "ceased", nil); err != nil {
			return err
		}
		return patchReset(ctx, tx, p, in.KeepCable)
	}
	if in.PartnerID != nil {
		if err := patchJoin(ctx, tx, p, *in.PartnerID); err != nil {
			return err
		}
	}
	return patchStore(ctx, tx, p.ID, d, state, reason, member, letter)
}

// patchStore writes a port after a step. A new letter gets a new code, so the
// address on any earlier letter stops working.
func patchStore(ctx context.Context, tx *sql.Tx, id int64, d PatchDetails, state, reason string, member *int64, letter bool) error {
	_, err := tx.ExecContext(ctx, `UPDATE patch_ports SET description=nullif(?,''), notes=nullif(?,''), private_notes=nullif(?,''), internal_use=?, chargeable=?, owned_by=?, colo_circuit_ref=nullif(?,''), colo_billing_ref=nullif(?,''), ticket_ref=nullif(?,''),
		switch_port_id=?, assigned_on=?, connected_on=?, cease_requested_on=?, state=?, state_reason=nullif(?,''), state_changed_on=`+settings.Today+`, member_id=? WHERE id=?`, d.Description, d.Notes, d.PrivateNotes, d.InternalUse, d.Chargeable, d.OwnedBy,
		d.ColoCircuitRef, d.ColoBillingRef, d.TicketRef, d.SwitchPortID, d.AssignedOn, d.ConnectedOn, d.CeaseRequestedOn, state, reason, member, id)
	if err != nil {
		return taken(err, "patch_ports.switch_port_id", "switchPortId")
	}
	if letter {
		return patchIssue(ctx, tx, id)
	}
	return nil
}

// patchIssue gives a port a fresh letter that counts from today.
func patchIssue(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE patch_ports SET loa_code = ?, loa_issued_on = `+settings.Today+` WHERE id = ?`, patchCode(), id)
	return err
}

// patchCode is as long as the codes on imported letters, about 149 bits.
func patchCode() string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 0, 25)
	var b [64]byte
	for len(out) < cap(out) {
		rand.Read(b[:]) // never fails: the runtime stops the program instead
		for _, v := range b {
			if v < 248 && len(out) < cap(out) { // 248 = 4 * 62, anything above would favour some letters
				out = append(out, letters[v%62])
			}
		}
	}
	return string(out)
}

func patchCheckMember(ctx context.Context, tx *sql.Tx, id int64) error {
	var kind string
	var left bool
	err := tx.QueryRowContext(ctx, `SELECT kind, left_on IS NOT NULL AND left_on < `+settings.Today+` FROM members WHERE id = ?`, id).Scan(&kind, &left)
	code := ""
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code = "gone"
	case err != nil:
		return err
	case left:
		code = "member_left"
	case kind == "associate":
		code = "member_associate"
	default:
		return nil
	}
	return httpx.Invalid(map[string]string{"memberId": code})
}

// patchSetLink changes the link that uses the switch port, so both records can
// be brought up to date in one step.
func patchSetLink(ctx context.Context, tx *sql.Tx, switchPort *int64, state string) error {
	var link, member int64
	var old, place string
	var follows bool
	err := sql.ErrNoRows
	if switchPort != nil {
		err = tx.QueryRowContext(ctx, `SELECT l.id, l.state, p.member_id, EXISTS (SELECT 1 FROM port_links WHERE fanout_link_id = l.id), s.name || ' ' || coalesce(nullif(sp.if_name,''), sp.name) FROM port_links l JOIN ports p ON p.id = l.port_id JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.switch_port_id = ?`, *switchPort).Scan(&link, &old, &member, &follows, &place)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.Invalid(map[string]string{"linkState": "no_link"})
	}
	if err != nil || old == state {
		return err
	}
	if follows { // the reseller's side of a resold member's link, see portsMirror
		return httpx.Invalid(map[string]string{"linkState": "fanout_side"})
	}
	if _, err := tx.ExecContext(ctx, `UPDATE port_links SET state = ? WHERE id = ?`, state, link); err != nil {
		return err
	}
	if err := audit(ctx, tx, "update", "port_link", link, member, place, map[string]string{"state": old}, map[string]string{"state": state}); err != nil {
		return err
	}
	return portsBeside(ctx, tx, link, nil, func() error { return portsMirror(ctx, tx, link) })
}

// PatchSnapshot is a past connection exactly as it was when it ended.
type PatchSnapshot struct {
	Reference        string       `json:"reference"`
	Panel            string       `json:"panel"`
	PanelColo        string       `json:"panelColo"`
	Name             string       `json:"name"`
	Number           int          `json:"number"`
	Facility         string       `json:"facility"`
	Rack             string       `json:"rack"`
	RackColo         string       `json:"rackColo"`
	Cable            string       `json:"cable"`
	Connector        string       `json:"connector"`
	State            string       `json:"state"` // before it ended
	Description      string       `json:"description"`
	Notes            string       `json:"notes"`
	PrivateNotes     string       `json:"privateNotes"`
	InternalUse      bool         `json:"internalUse"`
	Chargeable       string       `json:"chargeable"`
	OwnedBy          *string      `json:"ownedBy"`
	ColoCircuitRef   string       `json:"coloCircuitRef"`
	ColoBillingRef   string       `json:"coloBillingRef"`
	TicketRef        string       `json:"ticketRef"`
	AssignedOn       *string      `json:"assignedOn"`
	ConnectedOn      *string      `json:"connectedOn"`
	CeaseRequestedOn *string      `json:"ceaseRequestedOn"`
	CeasedOn         string       `json:"ceasedOn"`
	MovedTo          *patchTarget `json:"movedTo,omitempty"`
}

type patchTarget struct {
	ID        int64  `json:"id"`
	Reference string `json:"reference"`
	Panel     string `json:"panel"`
	Name      string `json:"name"`
}

// patchArchive writes the connection to history, one row per strand, and hands
// over its files and mail with their privacy unchanged.
func patchArchive(ctx context.Context, tx *sql.Tx, p PatchPort, day, cause string, moved *patchTarget) error {
	snap := PatchSnapshot{Reference: p.Reference, Panel: p.Panel, PanelColo: p.PanelColo, Name: p.Name, Number: p.Number, Facility: p.Facility, Rack: p.Rack, RackColo: p.RackColo, Cable: p.Cable, Connector: p.Connector, State: p.State,
		Description: p.Description, Notes: p.Notes, PrivateNotes: p.PrivateNotes, InternalUse: p.InternalUse, Chargeable: p.Chargeable, OwnedBy: p.OwnedBy, ColoCircuitRef: p.ColoCircuitRef, ColoBillingRef: p.ColoBillingRef, TicketRef: p.TicketRef,
		AssignedOn: p.AssignedOn, ConnectedOn: p.ConnectedOn, CeaseRequestedOn: p.CeaseRequestedOn, CeasedOn: day, MovedTo: moved}
	insert := func(port int64, lead any) (id int64, err error) {
		b, err := json.Marshal(snap)
		if err != nil {
			return 0, err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO patch_history (patch_port_id, member_id, member_name, switch_port, archived_at, snapshot, lead_id, cause) VALUES (?,?,nullif(?,''),nullif(?,''),?,?,?,?) RETURNING id`,
			port, p.MemberID, p.Member, patchSwitchPort(p), patchStamp(), string(b), lead, cause).Scan(&id)
		return id, err
	}
	lead, err := insert(p.ID, nil)
	if err != nil {
		return err
	}
	if p.PairID != nil {
		snap.Reference, snap.Number = patchReference(*p.PairID), *p.PairNumber
		if _, err := insert(*p.PairID, lead); err != nil {
			return err
		}
	}
	for _, table := range []string{"patch_files", "patch_mails"} {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET history_id = ?, patch_port_id = NULL WHERE patch_port_id = ?`, lead, p.ID); err != nil {
			return err
		}
	}
	return nil
}

// patchReset clears everything that belonged to the connection. The pair stays
// joined, because the strands are still in the same connector. A broken port is
// still broken, and a reservation outlives what the port held before.
func patchReset(ctx context.Context, tx *sql.Tx, p PatchPort, keepCable bool) error {
	state, reason, port := patchAvailable, "", (*int64)(nil)
	switch p.State {
	case patchBroken:
		state, reason = p.State, p.StateReason
	case patchReserved:
		state, reason = p.State, cmp.Or(p.StateReason, p.Member)
	}
	if keepCable {
		state, reason, port = patchPrewired, "", p.SwitchPortID
	}
	_, err := tx.ExecContext(ctx, `UPDATE patch_ports SET state=?1, state_changed_on=CASE WHEN state = ?1 AND state_changed_on IS NOT NULL THEN state_changed_on ELSE `+settings.Today+` END, state_reason=nullif(?2,''), switch_port_id=?3, chargeable=?4, internal_use=0, member_id=NULL, description=NULL, notes=NULL, private_notes=NULL, owned_by=NULL, colo_circuit_ref=NULL, colo_billing_ref=NULL,
		ticket_ref=NULL, loa_code=NULL, loa_issued_on=NULL, assigned_on=NULL, connected_on=NULL, cease_requested_on=NULL, ceased_on=NULL WHERE id=?5`, state, reason, port, p.panelCharge, p.ID)
	return err
}

// patchClear moves what an earlier connection left on a port that is not in use
// to the history, and returns the port as it is then.
func patchClear(ctx context.Context, tx *sql.Tx, p PatchPort) (PatchPort, error) {
	if p.Leftover == nil {
		return p, nil
	}
	if err := patchArchive(ctx, tx, p, *p.Leftover, "ceased", nil); err != nil {
		return p, err
	}
	if err := patchReset(ctx, tx, p, p.State == patchPrewired); err != nil {
		return p, err
	}
	now, err := getPatchPort(ctx, tx, p.ID)
	if err != nil {
		return p, err
	}
	return now, audit(ctx, tx, "cease", "patch_port", p.ID, patchOwner(p), patchLabel(p), patchAudit(p), patchAudit(now))
}

// patchJoin makes another free port of the panel the second strand of p.
func patchJoin(ctx context.Context, tx *sql.Tx, p PatchPort, partner int64) error {
	bad := func(code string) error { return httpx.Invalid(map[string]string{"partnerId": code}) }
	if p.PairID != nil {
		if *p.PairID == partner {
			return nil
		}
		return bad("already_paired")
	}
	s, err := getPatchPort(ctx, tx, partner)
	var missing *httpx.Error
	switch {
	case errors.As(err, &missing) && missing.Status == 404:
		return bad("gone")
	case err != nil:
		return err
	case s.ID == p.ID:
		return bad("same_port")
	case s.PanelID != p.PanelID:
		return bad("other_panel")
	case s.PairID != nil || s.ID != partner:
		return bad("already_paired")
	case s.State != patchAvailable || s.Leftover != nil:
		return bad("not_free")
	}
	_, err = tx.ExecContext(ctx, `UPDATE patch_ports SET pair_of_id = ? WHERE id = ?`, p.ID, s.ID)
	return err
}

func (a *API) pairPatchPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		PartnerID int64 `json:"partnerId"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	return a.changePatchPair(w, r, id, "pair", func(ctx context.Context, tx *sql.Tx, p PatchPort) error {
		if p.State == patchBroken {
			return patchConflict("step_not_allowed", "A broken port cannot be paired", map[string]any{"state": p.State, "actions": p.Actions})
		}
		return patchJoin(ctx, tx, p, in.PartnerID)
	})
}

// splitPatchPort separates a pair. The lead strand keeps the connection.
func (a *API) splitPatchPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	return a.changePatchPair(w, r, id, "split", func(ctx context.Context, tx *sql.Tx, p PatchPort) error {
		if p.PairID == nil {
			return patchConflict("not_paired", "This port is not part of a pair", nil)
		}
		state := patchAvailable // the other strand is no longer in use
		if p.State == patchBroken || p.State == patchReserved || p.State == patchOther {
			state = p.State
		}
		_, err := tx.ExecContext(ctx, `UPDATE patch_ports SET pair_of_id = NULL, state = ?, state_reason = nullif(?,''), state_changed_on = `+settings.Today+` WHERE id = ?`, state, p.StateReason, *p.PairID)
		return err
	})
}

// changePatchPair records the change on both ports.
func (a *API) changePatchPair(w http.ResponseWriter, r *http.Request, id int64, action string, change func(context.Context, *sql.Tx, PatchPort) error) error {
	ctx := r.Context()
	err := a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPort(ctx, tx, id)
		if err != nil {
			return err
		}
		id = p.ID // answer with the lead, also when the second strand was named
		if err := change(ctx, tx, p); err != nil {
			return err
		}
		now, err := getPatchPort(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		second := p.PairID
		if second == nil {
			second = now.PairID
		}
		before, after := map[string]string{"name": p.Name}, map[string]string{"name": now.Name}
		if err := audit(ctx, tx, action, "patch_port", *second, 0, patchReference(*second)+" "+p.Panel, before, after); err != nil {
			return err
		}
		return audit(ctx, tx, action, "patch_port", p.ID, patchOwner(p), patchLabel(p), before, after)
	})
	if err != nil {
		return err
	}
	return a.sendPatchPort(w, r, id)
}

// movePatchPort puts a live connection on another port, with its files and
// mail, and leaves a history entry behind that says where it went.
func (a *API) movePatchPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		TargetID int64  `json:"targetId"`
		SecondID *int64 `json:"secondId"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	bad := func(field, code string) error { return httpx.Invalid(map[string]string{field: code}) }
	var to PatchPort
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := getPatchPort(ctx, tx, id)
		if err != nil {
			return err
		}
		if !patchInUse(p.State) {
			return patchConflict("step_not_allowed", "Only a connection in use can be moved", map[string]any{"state": p.State, "actions": p.Actions})
		}
		to, err = getPatchPort(ctx, tx, in.TargetID)
		var missing *httpx.Error
		switch {
		case errors.As(err, &missing) && missing.Status == 404:
			return bad("targetId", "gone")
		case err != nil:
			return err
		case to.ID == p.ID:
			return bad("targetId", "same_port")
		case to.State != patchAvailable && to.State != patchPrewired:
			return bad("targetId", "not_free")
		case !to.PanelActive:
			return bad("targetId", "panel_inactive")
		case to.FacilityID != p.FacilityID:
			return bad("targetId", "other_facility")
		case to.Cable != p.Cable:
			return bad("targetId", "other_cable")
		case p.PairID == nil && to.PairID != nil:
			return bad("targetId", "already_paired")
		case p.PairID != nil && to.PairID == nil && in.SecondID == nil:
			return bad("secondId", "required")
		case in.SecondID != nil && (p.PairID == nil || to.PairID != nil):
			return bad("secondId", "not_applicable")
		}
		if to, err = patchClear(ctx, tx, to); err != nil {
			return err
		}
		if in.SecondID != nil {
			if err := patchJoin(ctx, tx, to, *in.SecondID); err != nil {
				var e *httpx.Error
				if errors.As(err, &e) && e.Fields["partnerId"] != "" {
					return bad("secondId", e.Fields["partnerId"])
				}
				return err
			}
			if to, err = getPatchPort(ctx, tx, to.ID); err != nil {
				return err
			}
		}
		for _, table := range []string{"patch_files", "patch_mails"} {
			if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET patch_port_id = ? WHERE patch_port_id = ?`, to.ID, p.ID); err != nil {
				return err
			}
		}
		if err := patchArchive(ctx, tx, p, p.today, "moved", &patchTarget{to.ID, to.Reference, to.Panel, to.Name}); err != nil {
			return err
		}
		if err := patchReset(ctx, tx, p, false); err != nil {
			return err
		}
		d := p.details()
		if to.PrivateNotes != "" { // remarks about the port itself
			if d.PrivateNotes != "" {
				d.PrivateNotes += "\n\n"
			}
			d.PrivateNotes += to.PrivateNotes
		}
		if err := patchStore(ctx, tx, to.ID, d, p.State, "", p.MemberID, p.MemberID != nil); err != nil {
			return err
		}
		now, err := getPatchPort(ctx, tx, to.ID)
		if err != nil {
			return err
		}
		if len(now.Problems) > 0 {
			return patchConflict("inconsistent", "The change does not fit the state of this port", now.Problems)
		}
		old, err := getPatchPort(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if err := audit(ctx, tx, "move_away", "patch_port", p.ID, patchOwner(p), patchLabel(p)+" > "+patchLabel(now), patchAudit(p), patchAudit(old)); err != nil {
			return err
		}
		return audit(ctx, tx, "move_here", "patch_port", now.ID, patchOwner(now), patchLabel(p)+" > "+patchLabel(now), patchAudit(to), patchAudit(now))
	})
	if err != nil {
		return err
	}
	return a.sendPatchPort(w, r, to.ID)
}
