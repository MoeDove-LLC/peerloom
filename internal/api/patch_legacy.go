package api

import (
	"database/sql"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// Numbers that existing scripts know. They are fixed.
var (
	patchStateCode    = map[string]int{"available": 1, "awaiting_xconnect": 2, "connected": 3, "awaiting_cease": 4, "ceased": 5, "broken": 6, "reserved": 7, "prewired": 8, "other": 999}
	patchChargeCode   = map[string]int{"yes": 1, "no": 2, "half": 3, "other": 4}
	patchOwnerCode    = map[string]int{"member": 1, "ixp": 2, "provider": 3, "facility": 4, "other": 5}
	patchCableCode    = map[string]int{"utp": 1, "smf": 2, "mmf": 3, "other": 999}
	patchPlugCode     = map[string]int{"rj45": 1, "sc": 2, "lc": 3, "mu": 4, "other": 999}
	patchMountCode    = map[string]int{"front": 1, "rear": 2}
	patchLinkCode     = []string{"connected", "disabled", "notconnected", "awaitingxconnect", "quarantine"} // counted from 1
	patchNumberedCode = map[string]int{"simplex": 0, "duplex": 1}
)

// PatchLegacyRoutes serves the read-only JSON that scripts written for the
// earlier system use, below /admin/api/v4 and behind an operator key. The
// letter code and the place of stored files are left out on purpose.
func (a *API) PatchLegacyRoutes(r chi.Router) {
	handle(r, "GET", "/patch-panel-port/{id}", func(w http.ResponseWriter, r *http.Request) error { return a.patchLegacyPort(w, r, false) })
	handle(r, "GET", "/patch-panel-port/deep/{id}", func(w http.ResponseWriter, r *http.Request) error { return a.patchLegacyPort(w, r, true) })
}

func (a *API) patchLegacyPort(w http.ResponseWriter, r *http.Request, deep bool) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	// A second strand answers with its own row here, as scripts expect.
	var p PatchPort
	rs, err := a.DB.QueryContext(ctx, `SELECT `+patchColumns+patchTables+` WHERE pp.id = ?`, id)
	found, err := collect(rs, err, func(rs *sql.Rows, p *PatchPort) error { return p.scan(rs) })
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return httpx.NotFound("Patch panel port")
	}
	p = found[0]
	text := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	flag := map[bool]int{true: 1}
	owned := 0
	if p.OwnedBy != nil {
		owned = patchOwnerCode[*p.OwnedBy]
	}
	files, err := patchFilesOf(ctx, a.DB, `f.patch_port_id = ?`, id)
	if err != nil {
		return err
	}
	list := []map[string]any{}
	for _, f := range files {
		list = append(list, map[string]any{"id": f.ID, "patch_panel_port_id": id, "name": f.Name, "type": f.Type, "uploaded_at": f.UploadedAt, "uploaded_by": f.UploadedBy, "size": f.Size, "is_private": f.Private})
	}
	out := map[string]any{
		"id": p.ID, "switch_port_id": p.SwitchPortID, "patch_panel_id": p.PanelID, "customer_id": p.MemberID, "state": patchStateCode[p.State], "notes": text(p.Notes), "assigned_at": p.AssignedOn, "connected_at": p.ConnectedOn,
		"cease_requested_at": p.CeaseRequestedOn, "ceased_at": nil, "last_state_change": p.StateChangedOn, "internal_use": flag[p.InternalUse], "chargeable": patchChargeCode[p.Chargeable], "duplex_master_id": p.pairOf, "number": p.Number,
		"colo_circuit_ref": text(p.ColoCircuitRef), "ticket_ref": text(p.TicketRef), "private_notes": text(p.PrivateNotes), "owned_by": owned, "description": text(p.Description), "colo_billing_ref": text(p.ColoBillingRef),
		"patch_panel_port_files": list,
	}
	if deep {
		panel, err := getPatchPanel(ctx, a.DB, p.PanelID)
		if err != nil {
			return err
		}
		var mounted any
		if panel.Mounted != nil {
			mounted = patchMountCode[*panel.Mounted]
		}
		out["patch_panel"] = map[string]any{"id": panel.ID, "cabinet_id": panel.RackID, "name": panel.Name, "colo_reference": panel.ColoReference, "cable_type": patchCableCode[panel.Cable], "connector_type": patchPlugCode[panel.Connector], "installation_date": panel.InstalledOn,
			"port_prefix": panel.PortPrefix, "active": flag[panel.Active], "chargeable": patchChargeCode[panel.DefaultChargeable], "location_notes": panel.Notes, "u_position": panel.UPosition, "mounted_at": mounted, "colo_pp_type": patchNumberedCode[panel.ColoNumbering]}
		out["switch_port"] = nil
		if p.SwitchPortID != nil {
			port := map[string]any{"id": *p.SwitchPortID, "name": p.SwitchPort, "physical_interface": nil}
			if p.LinkState != nil {
				port["physical_interface"] = map[string]any{"virtualinterfaceid": p.PortID, "status": slices.Index(patchLinkCode, *p.LinkState) + 1}
			}
			out["switch_port"] = port
		}
	}
	return httpx.JSON(w, 200, out)
}
