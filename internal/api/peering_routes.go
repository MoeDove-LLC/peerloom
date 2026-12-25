package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// peeringRoutes registers the peering list of a member, the peering matrix and
// the lookup of numbers and prefixes. Handlers below viewer check CanSee, and
// the matrix checks who the exchange shows it to.
func (a *API) peeringRoutes(operator, viewer, public chi.Router) {
	manager := viewer.With(a.needs(fnPeeringManager))
	handle(manager, "GET", "/members/{id}/peering", a.peeringList)
	handle(manager, "GET", "/members/{id}/peering/partners/{partner}", a.peeringPartner)
	handle(manager, "PUT", "/members/{id}/peering/partners/{partner}/mark", a.peeringSaveMark)
	handle(manager, "PUT", "/members/{id}/peering/partners/{partner}/notes", a.peeringSaveNotes)
	handle(manager, "POST", "/members/{id}/peering/partners/{partner}/contacted", a.peeringContacted)
	handle(manager, "GET", "/members/{id}/peering/partners/{partner}/request", a.peeringDraft)
	handle(manager, "POST", "/members/{id}/peering/partners/{partner}/request/preview", a.peeringPreview)
	handle(manager, "POST", "/members/{id}/peering/partners/{partner}/request", a.peeringSend)
	handle(manager, "GET", "/members/{id}/peering/templates", a.peeringTemplates)
	handle(manager, "PUT", "/members/{id}/peering/templates/{language}", a.peeringSaveTemplate)
	handle(manager, "DELETE", "/members/{id}/peering/templates/{language}", a.peeringResetTemplate)

	handle(public, "GET", "/public/peering-matrix", a.peeringMatrix)
	handle(public, "GET", "/public/peering-matrix.csv", a.peeringMatrixCSV)
	handle(operator, "GET", "/peering/collectors", a.peeringCollectors)
	handle(viewer, "GET", "/lookup", a.peeringLookup)
}

// PeeringMachine registers what session collectors call.
func (a *API) PeeringMachine(r chi.Router) {
	handle(r, "POST", "/sflow/bgp-sessions", a.peeringReport)
	handle(r, "POST", "/sflow/traffic", a.flowsReport)
}

type peeringSettings struct {
	MatrixAccess   identity.Role // 'public' ranks below every role
	LookbackDays   int
	ViewersAct     bool
	RequestsPerDay int
	Manager        bool // whether members have the peering manager
}

func peeringLoadSettings(ctx context.Context, q settings.Queryer) (s peeringSettings, err error) {
	err = settings.Read(ctx, q, "peering", &s)
	return s, err
}

type peeringQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func peeringFail(status int, code, message string, details any) error {
	return &httpx.Error{Status: status, Code: code, Message: message, Details: details}
}

// PeeringSelf is the member whose peering list is being read.
type PeeringSelf struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	ASN   *int64 `json:"asn"`
	kind  string
	state string
}

// peeringSelf reads the member named in the path. Somebody else's member looks
// the same whether it exists or not.
func (a *API) peeringSelf(r *http.Request) (m PeeringSelf, err error) {
	id, err := idParam(r)
	if err != nil {
		return m, err
	}
	if !identity.From(r.Context()).CanSee(id) {
		return m, peeringFail(403, "forbidden", "You do not have permission to do that", nil)
	}
	err = a.DB.QueryRowContext(r.Context(), `SELECT m.id, m.display_name, m.asn, m.kind, `+membersState("m")+` FROM members m WHERE m.id = ?`, id).Scan(&m.ID, &m.Name, &m.ASN, &m.kind, &m.state)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Member")
	}
	return m, err
}

// mayAct says whether the caller may send requests and change notes. Reading
// is open to everybody who may see the member.
func (s peeringSettings) mayAct(p *identity.Principal) bool {
	return p.Role.AtLeast(identity.Manager) || s.ViewersAct
}

// peeringActor is peeringSelf for calls that change something.
func (a *API) peeringActor(r *http.Request) (m PeeringSelf, set peeringSettings, err error) {
	if m, err = a.peeringSelf(r); err != nil {
		return m, set, err
	}
	if set, err = peeringLoadSettings(r.Context(), a.DB); err != nil {
		return m, set, err
	}
	if !set.mayAct(identity.From(r.Context())) {
		return m, set, peeringFail(403, "forbidden", "You do not have permission to do that", nil)
	}
	return m, set, nil
}

func peeringPartnerID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "partner"), 10, 64)
	if err != nil || id < 1 {
		return 0, httpx.NotFound("Partner")
	}
	return id, nil
}
