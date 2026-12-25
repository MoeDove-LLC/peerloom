package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/loa"
	"peerloom/internal/settings"
)

// patchRoutes registers patch panels and cross-connects. Members only read, so
// nothing needs the manager role; writes are for operators.
func (a *API) patchRoutes(operator, _, viewer, public chi.Router) {
	a.patchPanelRoutes(operator)
	a.patchPortRoutes(operator)
	a.patchActionRoutes(operator)
	a.patchFileRoutes(operator, viewer)
	a.patchLetterRoutes(operator, viewer, public)
	a.patchMailRoutes(operator)
	a.patchMemberRoutes(viewer)
}

const (
	patchAvailable = "available"
	patchAwaiting  = "awaiting_xconnect"
	patchConnected = "connected"
	patchCeasing   = "awaiting_cease"
	patchBroken    = "broken"
	patchReserved  = "reserved"
	patchPrewired  = "prewired"
	patchOther     = "other"
)

// patchInUse means that somebody has the port and its files, notes and letter.
func patchInUse(state string) bool {
	return state == patchAwaiting || state == patchConnected || state == patchCeasing
}

// patchSteps is the whole life of a port: what can be done, and from where.
// The server enforces it and the interface shows only what it returns.
var patchSteps = []struct {
	name string
	from []string
}{
	{"allocate", []string{patchAvailable, patchReserved, patchPrewired, patchOther}},
	{"connect", []string{patchAwaiting}},
	{"request_cease", []string{patchAwaiting, patchConnected}},
	{"cancel_cease", []string{patchCeasing}},
	{"cease", []string{patchAwaiting, patchConnected, patchCeasing}},
	{"prewire", []string{patchAvailable}},
	{"unprewire", []string{patchPrewired}},
	{"reserve", []string{patchAvailable}},
	{"unreserve", []string{patchReserved}},
	{"break", []string{patchAvailable, patchReserved, patchPrewired, patchOther}},
	{"repair", []string{patchBroken}},
}

func patchAllowed(state string) []string {
	out := []string{}
	for _, s := range patchSteps {
		if slices.Contains(s.from, state) {
			out = append(out, s.name)
		}
	}
	return out
}

type PatchPort struct {
	ID               int64        `json:"id"`
	Reference        string       `json:"reference"`
	PanelID          int64        `json:"panelId"`
	Panel            string       `json:"panel"`
	PanelColo        string       `json:"panelColo"`
	PanelActive      bool         `json:"panelActive"`
	Number           int          `json:"number"`
	Name             string       `json:"name"` // both strands of a pair, such as F1/F2
	PairID           *int64       `json:"pairId"`
	PairNumber       *int         `json:"pairNumber"`
	DuplexNumber     int          `json:"duplexNumber"` // where the facility counts pairs instead of strands
	State            string       `json:"state"`
	StateReason      string       `json:"stateReason"`
	StateChangedOn   *string      `json:"stateChangedOn"`
	MemberID         *int64       `json:"memberId"`
	Member           string       `json:"member"`
	InternalUse      bool         `json:"internalUse"`
	SwitchPortID     *int64       `json:"switchPortId"`
	SwitchID         *int64       `json:"switchId"`
	Switch           string       `json:"switch"`
	SwitchPort       string       `json:"switchPort"`
	PortID           *int64       `json:"portId"`
	LinkState        *string      `json:"linkState"`
	FacilityID       int64        `json:"facilityId"`
	Facility         string       `json:"facility"`
	RackID           int64        `json:"rackId"`
	Rack             string       `json:"rack"`
	RackColo         string       `json:"rackColo"`
	Cable            string       `json:"cable"`
	Connector        string       `json:"connector"`
	Description      string       `json:"description"`
	Notes            string       `json:"notes"`
	PrivateNotes     string       `json:"privateNotes"`
	HasNotes         bool         `json:"hasNotes"`
	HasPrivateNotes  bool         `json:"hasPrivateNotes"`
	Chargeable       string       `json:"chargeable"`
	OwnedBy          *string      `json:"ownedBy"`
	ColoCircuitRef   string       `json:"coloCircuitRef"`
	ColoBillingRef   string       `json:"coloBillingRef"`
	TicketRef        string       `json:"ticketRef"`
	AssignedOn       *string      `json:"assignedOn"`
	ConnectedOn      *string      `json:"connectedOn"`
	CeaseRequestedOn *string      `json:"ceaseRequestedOn"`
	Files            int          `json:"files"`
	History          int          `json:"history"`
	Letter           *PatchLetter `json:"letter"`
	Leftover         *string      `json:"leftover"` // the port is not in use, but still holds a connection that ended on this day
	Problems         []string     `json:"problems"`
	Attention        []string     `json:"attention"`
	Actions          []string     `json:"actions"`

	pairOf      *int64 // set on a second strand
	fullName    string // of the member, as it is registered
	code        string
	issued      *string
	ceased      *string
	today       string // where the exchange is
	numbering   string
	prefix      string
	uPosition   *int
	mounted     string
	rackFrom    string
	directions  string
	panelCharge string
}

// PatchLetter describes the letter of authority without its secret code.
type PatchLetter struct {
	IssuedOn  string `json:"issuedOn"`
	ExpiresOn string `json:"expiresOn"`
	Expired   bool   `json:"expired"`
	Missing   string `json:"missing"` // characters the letter cannot show
}

const patchTables = ` FROM patch_ports pp JOIN patch_panels pa ON pa.id = pp.panel_id JOIN racks r ON r.id = pa.rack_id JOIN facilities f ON f.id = r.facility_id
	LEFT JOIN patch_ports s ON s.pair_of_id = pp.id LEFT JOIN members m ON m.id = pp.member_id
	LEFT JOIN switch_ports sp ON sp.id = pp.switch_port_id LEFT JOIN switches sw ON sw.id = sp.switch_id LEFT JOIN port_links l ON l.switch_port_id = sp.id`

var patchColumns = `pp.id, pp.pair_of_id, pp.panel_id, pa.name, pa.colo_reference, pa.active, pa.port_prefix, pa.colo_numbering, pa.u_position, coalesce(pa.mounted,''), coalesce(r.u_from,''), coalesce(pa.notes,''), pa.default_chargeable, pp.number, s.id, s.number,
	pp.state, coalesce(pp.state_reason,''), pp.state_changed_on, pp.member_id, coalesce(m.display_name,''), coalesce(m.name,''), pp.internal_use, pp.switch_port_id, sw.id, coalesce(sw.name,''), coalesce(sp.name,''), l.port_id, l.state,
	f.id, f.name, r.id, r.name, coalesce(r.colo_reference,''), pa.cable, pa.connector, coalesce(pp.description,''), coalesce(pp.notes,''), coalesce(pp.private_notes,''), pp.chargeable, pp.owned_by,
	coalesce(pp.colo_circuit_ref,''), coalesce(pp.colo_billing_ref,''), coalesce(pp.ticket_ref,''), pp.assigned_on, pp.connected_on, pp.cease_requested_on, coalesce(pp.loa_code,''), pp.loa_issued_on,
	(SELECT count(*) FROM patch_files WHERE patch_port_id = pp.id), (SELECT count(*) FROM patch_history WHERE patch_port_id = pp.id), coalesce((SELECT group_concat(problem) FROM patch_problems WHERE patch_port_id = pp.id),''),
	EXISTS (SELECT 1 FROM patch_leftovers WHERE patch_port_id = pp.id), pp.ceased_on, ` + settings.Today

func (p *PatchPort) scan(row interface{ Scan(...any) error }) error {
	var problems string
	var leftover bool
	err := row.Scan(&p.ID, &p.pairOf, &p.PanelID, &p.Panel, &p.PanelColo, &p.PanelActive, &p.prefix, &p.numbering, &p.uPosition, &p.mounted, &p.rackFrom, &p.directions, &p.panelCharge, &p.Number, &p.PairID, &p.PairNumber,
		&p.State, &p.StateReason, &p.StateChangedOn, &p.MemberID, &p.Member, &p.fullName, &p.InternalUse, &p.SwitchPortID, &p.SwitchID, &p.Switch, &p.SwitchPort, &p.PortID, &p.LinkState,
		&p.FacilityID, &p.Facility, &p.RackID, &p.Rack, &p.RackColo, &p.Cable, &p.Connector, &p.Description, &p.Notes, &p.PrivateNotes, &p.Chargeable, &p.OwnedBy,
		&p.ColoCircuitRef, &p.ColoBillingRef, &p.TicketRef, &p.AssignedOn, &p.ConnectedOn, &p.CeaseRequestedOn, &p.code, &p.issued, &p.Files, &p.History, &problems, &leftover, &p.ceased, &p.today)
	if err != nil {
		return err
	}
	p.Reference = patchReference(p.ID)
	p.Name = patchName(p.prefix, p.Number, p.PairNumber)
	p.DuplexNumber = (p.Number + 1) / 2
	p.HasNotes, p.HasPrivateNotes = p.Notes != "", p.PrivateNotes != ""
	p.Problems = strings.FieldsFunc(problems, func(r rune) bool { return r == ',' })
	p.Actions = patchAllowed(p.State)
	if leftover {
		// Whoever gets the port next must not inherit it, so any other step
		// has to wait until it is in the history.
		ended := patchLatest(p.ceased, p.AssignedOn, p.ConnectedOn, p.CeaseRequestedOn)
		if p.ceased == nil {
			ended = patchLatest(p.StateChangedOn, &ended)
		}
		p.Leftover = &ended
		if ended == "" {
			p.Leftover = &p.today
		}
		p.Actions = append(slices.DeleteFunc(p.Actions, func(step string) bool { return step != "allocate" }), "cease")
	}
	return nil
}

func patchLatest(days ...*string) (last string) {
	for _, d := range days {
		if d != nil {
			last = max(last, *d)
		}
	}
	return last
}

// finish adds what depends on the settings and today's date.
func (p *PatchPort) finish(validDays int) {
	p.Letter = p.letter(validDays)
	p.Attention = []string{}
	add := func(when bool, code string) {
		if when {
			p.Attention = append(p.Attention, code)
		}
	}
	link := ""
	if p.LinkState != nil {
		link = *p.LinkState
	}
	add(p.State == patchAwaiting, "waiting_connect")
	add(p.State == patchCeasing, "waiting_cease")
	add(p.State == patchAwaiting && p.Letter != nil && p.Letter.Expired, "letter_expired")
	add(p.State == patchConnected && link == "awaitingxconnect", "link_waiting")
	add((p.State == patchAwaiting || p.State == patchPrewired) && link == "connected", "link_connected")
	add(p.Leftover != nil && p.State != patchOther, "leftover")
	add(len(p.Problems) > 0, "inconsistent")
}

// letter is nil when the port has none. Imported ports can lack an issue date;
// the assignment date is then the latest day the letter can count from.
func (p *PatchPort) letter(validDays int) *PatchLetter {
	if p.code == "" || p.MemberID == nil || !patchInUse(p.State) {
		return nil
	}
	issued := p.today
	if p.issued != nil {
		issued = *p.issued
	} else if p.AssignedOn != nil {
		issued = *p.AssignedOn
	}
	day, err := time.Parse(time.DateOnly, issued)
	if err != nil {
		return nil
	}
	ends := day.AddDate(0, 0, validDays).Format(time.DateOnly)
	return &PatchLetter{IssuedOn: issued, ExpiresOn: ends, Expired: ends < p.today}
}

func patchReference(id int64) string { return fmt.Sprintf("PPP-%05d", id) }

func patchName(prefix string, number int, pair *int) string {
	name := fmt.Sprintf("%s%d", prefix, number)
	if pair != nil {
		name += fmt.Sprintf("/%s%d", prefix, *pair)
	}
	return name
}

// patchPlaceSQL gives the panel and the name as patchName does, such as
// "PP-1 F1/F2", in a query with patch_panels pp. x is the patch port.
func patchPlaceSQL(x string) string {
	return `pp.name || ' ' || pp.port_prefix || ` + x + `.number || coalesce((SELECT '/' || pp.port_prefix || y.number FROM patch_ports y WHERE y.pair_of_id = ` + x + `.id), '')`
}

func patchStamp() string { return time.Now().UTC().Format(time.RFC3339) }

type patchQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// getPatchPort loads a port. Either strand of a pair leads to the same record.
func getPatchPort(ctx context.Context, q patchQuerier, id int64) (p PatchPort, err error) {
	err = p.scan(q.QueryRowContext(ctx, `SELECT `+patchColumns+patchTables+` WHERE pp.id = (SELECT coalesce(pair_of_id, id) FROM patch_ports WHERE id = ?)`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, httpx.NotFound("Cross-connect")
	}
	if err != nil {
		return p, err
	}
	set, err := loadPatchSettings(ctx, q)
	if err != nil {
		return p, err
	}
	p.finish(set.ValidDays)
	if p.Letter != nil {
		if p.Letter.Missing, err = loa.Missing(p.fullName, p.Facility, p.Rack, p.RackColo, p.Panel, p.PanelColo, p.Name); err != nil {
			return p, err
		}
	}
	return p, nil
}

// oneOf reports a value outside its list.
func patchOneOf(c check, field, v string, allowed ...string) {
	if v == "" {
		c[field] = "required"
	} else if !slices.Contains(allowed, v) {
		c[field] = "choice"
	}
}

func patchDate(c check, field string, v *string, today string) {
	if v == nil {
		return
	}
	if _, err := time.Parse(time.DateOnly, *v); err != nil {
		c[field] = "date"
	} else if *v > today {
		c[field] = "date_future"
	}
}

func patchConflict(code, message string, details any) error {
	return &httpx.Error{Status: 409, Code: code, Message: message, Details: details}
}
