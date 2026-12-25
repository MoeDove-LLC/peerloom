package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// PatchOwn is what members see of their own cross-connects. It is a type of
// its own, so a new operator field cannot slip into it by accident.
type PatchOwn struct {
	ID               int64        `json:"id"`
	Reference        string       `json:"reference"`
	Panel            string       `json:"panel"`
	Port             string       `json:"port"`
	DuplexNumber     int          `json:"duplexNumber,omitempty"`
	Facility         string       `json:"facility"`
	Rack             string       `json:"rack"`
	Cable            string       `json:"cable"`
	Connector        string       `json:"connector"`
	State            string       `json:"state"`
	Switch           string       `json:"switch"`
	SwitchPort       string       `json:"switchPort"`
	Description      string       `json:"description"`
	Notes            string       `json:"notes"`
	Chargeable       string       `json:"chargeable"`
	OwnedBy          *string      `json:"ownedBy"`
	ColoCircuitRef   string       `json:"coloCircuitRef"`
	ColoBillingRef   string       `json:"coloBillingRef"`
	AssignedOn       *string      `json:"assignedOn"`
	ConnectedOn      *string      `json:"connectedOn"`
	CeaseRequestedOn *string      `json:"ceaseRequestedOn"`
	CeasedOn         string       `json:"ceasedOn,omitempty"`
	MovedTo          *patchTarget `json:"movedTo,omitempty"`
	LetterExpiresOn  string       `json:"letterExpiresOn,omitempty"` // set while the letter can be downloaded or has run out
	LetterExpired    bool         `json:"letterExpired"`
	Files            []PatchFile  `json:"files"` // shared files only
}

func patchOwn(p PatchPort) PatchOwn {
	o := PatchOwn{ID: p.ID, Reference: p.Reference, Panel: patchPanelName(p), Port: p.Name, Facility: p.Facility, Rack: patchRackName(p), Cable: p.Cable, Connector: p.Connector, State: p.State, Switch: p.Switch, SwitchPort: p.SwitchPort,
		Description: p.Description, Notes: p.Notes, Chargeable: p.Chargeable, OwnedBy: p.OwnedBy, ColoCircuitRef: p.ColoCircuitRef, ColoBillingRef: p.ColoBillingRef, AssignedOn: p.AssignedOn, ConnectedOn: p.ConnectedOn, CeaseRequestedOn: p.CeaseRequestedOn, Files: []PatchFile{}}
	if p.PairNumber != nil && p.numbering == "duplex" {
		o.DuplexNumber = p.DuplexNumber
	}
	if p.State == patchAwaiting && p.Letter != nil {
		o.LetterExpiresOn, o.LetterExpired = p.Letter.ExpiresOn, p.Letter.Expired
	}
	return o
}

// patchShared adds shared files, without saying who on the staff uploaded them.
func (o *PatchOwn) patchShared(ctx context.Context, q patchQuerier, where string, id int64) error {
	files, err := patchFilesOf(ctx, q, where+` = ? AND f.private = 0`, id)
	for i := range files {
		files[i].UploadedBy = ""
	}
	o.Files = files
	return err
}

func (a *API) patchMemberRoutes(r chi.Router) {
	// Always the member the reader acts for, operators included.
	handle(r, "GET", "/patch/mine", func(w http.ResponseWriter, r *http.Request) error {
		ctx, member := r.Context(), identity.From(r.Context()).MemberID
		ports, err := a.queryPatchPorts(ctx, ` WHERE pp.pair_of_id IS NULL AND pp.member_id = ? ORDER BY pp.id`, member)
		if err != nil {
			return err
		}
		now := []PatchOwn{}
		for _, p := range ports {
			now = append(now, patchOwn(p))
		}
		past, err := patchPast(ctx, a.DB, `lead_id IS NULL AND member_id = ?`, member)
		if err != nil {
			return err
		}
		before := []PatchOwn{}
		for _, h := range past {
			before = append(before, h.own())
		}
		return httpx.JSON(w, 200, map[string]any{"current": now, "past": before})
	})
	handle(r, "GET", "/patch/mine/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		p, err := getPatchPort(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		if p.MemberID == nil || !identity.From(r.Context()).CanSee(*p.MemberID) {
			return httpx.NotFound("Cross-connect")
		}
		o := patchOwn(p)
		if err := o.patchShared(r.Context(), a.DB, `f.patch_port_id`, p.ID); err != nil {
			return err
		}
		return httpx.JSON(w, 200, o)
	})
	handle(r, "GET", "/patch/mine/past/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		found, err := patchPast(r.Context(), a.DB, `lead_id IS NULL AND id = ?`, id)
		if err != nil {
			return err
		}
		if len(found) == 0 || found[0].MemberID == nil || !identity.From(r.Context()).CanSee(*found[0].MemberID) {
			return httpx.NotFound("Cross-connect")
		}
		o := found[0].own()
		if err := o.patchShared(r.Context(), a.DB, `f.history_id`, id); err != nil {
			return err
		}
		return httpx.JSON(w, 200, o)
	})
}

// PatchPast is a connection that has ended.
type PatchPast struct {
	ID         int64         `json:"id"`
	PortID     int64         `json:"portId"`
	MemberID   *int64        `json:"memberId"`
	Member     string        `json:"member"`
	SwitchPort string        `json:"switchPort"`
	ArchivedAt string        `json:"archivedAt"`
	Cause      string        `json:"cause"`
	Lead       *int64        `json:"leadId"`
	Was        PatchSnapshot `json:"was"`
	Files      []PatchFile   `json:"files"`
	Mails      []PatchMail   `json:"mails"`
}

func patchPast(ctx context.Context, q patchQuerier, where string, arg any) ([]PatchPast, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, patch_port_id, member_id, coalesce(member_name,''), coalesce(switch_port,''), archived_at, cause, lead_id, snapshot FROM patch_history WHERE `+where+` ORDER BY id DESC LIMIT 200`, arg)
	return collect(rs, err, func(rs *sql.Rows, h *PatchPast) error {
		var snap string
		if err := rs.Scan(&h.ID, &h.PortID, &h.MemberID, &h.Member, &h.SwitchPort, &h.ArchivedAt, &h.Cause, &h.Lead, &snap); err != nil {
			return err
		}
		h.Files, h.Mails = []PatchFile{}, []PatchMail{}
		return json.Unmarshal([]byte(snap), &h.Was)
	})
}

func (h PatchPast) own() PatchOwn {
	s := h.Was
	return PatchOwn{ID: h.ID, Reference: s.Reference, Panel: patchBoth(s.PanelColo, s.Panel), Port: s.Name, Facility: s.Facility, Rack: patchRackName(PatchPort{Rack: s.Rack, RackColo: s.RackColo}), Cable: s.Cable, Connector: s.Connector, State: "ceased", SwitchPort: h.SwitchPort,
		Description: s.Description, Notes: s.Notes, Chargeable: s.Chargeable, OwnedBy: s.OwnedBy, ColoCircuitRef: s.ColoCircuitRef, ColoBillingRef: s.ColoBillingRef, AssignedOn: s.AssignedOn, ConnectedOn: s.ConnectedOn, CeaseRequestedOn: s.CeaseRequestedOn, CeasedOn: s.CeasedOn, MovedTo: s.MovedTo, Files: []PatchFile{}}
}

// patchPortHistory shows past connections of a port. For a second strand that
// was part of a pair, the files are found with the lead.
func (a *API) patchPortHistory(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var exists int64
	if err := a.DB.QueryRowContext(ctx, `SELECT id FROM patch_ports WHERE id = ?`, id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("Cross-connect")
	} else if err != nil {
		return err
	}
	past, err := patchPast(ctx, a.DB, `patch_port_id = ?`, id)
	if err != nil {
		return err
	}
	for i := range past {
		from := past[i].ID
		if past[i].Lead != nil {
			from = *past[i].Lead
		}
		if past[i].Files, err = patchFilesOf(ctx, a.DB, `f.history_id = ?`, from); err != nil {
			return err
		}
		if past[i].Mails, err = patchMailsOf(ctx, a.DB, `history_id = ?`, from); err != nil {
			return err
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": past})
}
