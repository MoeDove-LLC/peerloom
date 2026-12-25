package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// Traffic between members, estimated from sampled frames. Both sides of a pair
// see it, each from its own side: received from the other, and sent to it.
func (a *API) flowsRoutes(operator, public chi.Router) {
	handle(public, "GET", "/traffic/partners", a.flowsMembers)
	handle(public, "GET", "/traffic/members/{id}/partners", a.flowsPartners)
	handle(public, "GET", "/traffic/members/{id}/partners/{partner}", a.flowsPair)
	handle(operator, "GET", "/traffic/samples", a.flowsSamples)
}

// flowsPoints is how many values a chart or a list is made from at most.
const flowsPoints = 400

// flowsSource says where the values of a chart from samples come from: either
// series that are added up, or the traffic of a pair.
type flowsSource struct {
	family int // 4, 6 or 0 for both
	parts  []traffic.Subject
	public map[int64]bool // the VLANs that count in parts, nil for all

	view            *traffic.FlowView
	days            bool // from the days between members, see flowsWindow
	infrastructures []int64
	vlans           []TrafficScope

	first struct { // what came with the values of the chart itself
		asked   bool
		samples traffic.FlowAmount
		sure    bool
	}
}

func flowsProtocol(family int) string {
	if family == 0 {
		return "all"
	}
	return fmt.Sprintf("ipv%d", family)
}

// flowsFamily reads ?protocol=, 0 for both IP versions together.
func flowsFamily(r *http.Request) (int, error) {
	switch r.URL.Query().Get("protocol") {
	case "", "all":
		return 0, nil
	case "ipv4":
		return 4, nil
	case "ipv6":
		return 6, nil
	}
	return 0, httpx.Invalid(map[string]string{"protocol": "choice"})
}

// flowsOffered lists the IP versions that can be chosen for a kind of chart.
func (a *API) flowsOffered(ctx context.Context, kind traffic.Kind) ([]string, error) {
	if kind != traffic.Member && kind != traffic.MemberPort && kind != traffic.VLAN {
		return []string{}, nil
	}
	_, last, err := a.Traffic.FlowSpan(ctx, false)
	if err == nil && last == 0 { // those of the older system may be there already
		last, err = a.Traffic.PastFamilies(ctx)
	}
	if err != nil || last == 0 {
		return []string{}, err
	}
	return []string{"ipv4", "ipv6"}, nil
}

// flowsNarrow makes the target of a chart that of one IP version, or of both as
// far as they were sampled. vlan is one VLAN of a port, or 0 for all. What went
// over a private VLAN is for the member itself and the exchange: for others, the
// sum of a member is made from its port VLANs without those.
func (a *API) flowsNarrow(ctx context.Context, p *identity.Principal, t *trafficTarget, family int, vlan int64) error {
	f := &flowsSource{family: family}
	families := []int{family}
	if family == 0 {
		families = []int{4, 6}
	}
	refs, kind := []int64{t.ID}, traffic.Kind(t.Kind)
	switch kind {
	case traffic.VLAN:
	case traffic.Member:
		if p.CanSee(t.Member) {
			break
		}
		var err error
		if f.public, err = a.flowsPublic(ctx); err != nil {
			return err
		}
		ports, err := a.Traffic.FlowPorts(ctx, traffic.FlowView{Member: t.ID, Family: family, Open: true, PublicVLANs: f.public})
		f.parts, t.flows = slices.Collect(maps.Keys(ports)), f
		return err
	case traffic.MemberPort:
		rs, err := a.DB.QueryContext(ctx, `SELECT pv.id FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id WHERE pv.port_id = ?1 AND (?2 = 0 OR pv.vlan_id = ?2) AND (v.private = 0 OR ?3) ORDER BY pv.id`, t.ID, vlan, p.CanSee(t.Member))
		if refs, err = collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) }); err != nil {
			return err
		}
		kind = traffic.PortVLAN
	case traffic.PortVLAN:
	default:
		return httpx.Invalid(map[string]string{"protocol": "choice"})
	}
	for _, id := range refs {
		for _, family := range families {
			s, err := traffic.Resolve(ctx, a.DB, kind.InFamily(family), id)
			if err != nil {
				return err
			}
			f.parts = append(f.parts, s)
		}
	}
	t.flows = f
	return nil
}

func (a *API) flowsRead(ctx context.Context, f *flowsSource, c traffic.Category, w traffic.Window) (points []traffic.Point, err error) {
	var samples traffic.FlowAmount
	var sure bool
	if f.view != nil {
		points, samples, sure, err = a.Traffic.Pair(ctx, *f.view, f.infrastructures, c, w, f.days && w.Step == traffic.FlowDays.Seconds)
	} else {
		all := make([][]traffic.Point, len(f.parts))
		for i, s := range f.parts {
			if all[i], err = a.Traffic.Read(ctx, s, c, w); err != nil {
				return nil, err
			}
		}
		points, sure = traffic.Join(w.Step, all...)
	}
	if !f.first.asked {
		f.first.asked, f.first.samples, f.first.sure = true, samples, sure
	}
	return points, err
}

func (a *API) flowsLast(ctx context.Context, f *flowsSource, now time.Time) (last int64, err error) {
	if f.view != nil {
		_, last, err = a.Traffic.FlowSpan(ctx, true)
		return min(last, now.Unix()), err
	}
	for _, s := range f.parts {
		t, err := a.Traffic.Last(ctx, s, now)
		if err != nil {
			return 0, err
		}
		last = max(last, t)
	}
	return last, nil
}

// flowsError is the likely error of an estimate from that many samples, as a
// share of it: in 95 of 100 cases the truth is no further away.
func flowsError(samples int64) trafficNumber {
	if samples <= 0 {
		return trafficNumber(math.NaN())
	}
	return trafficNumber(1.96 / math.Sqrt(float64(samples)))
}

// flowsDescribe fills in what is particular to a chart from samples.
func (a *API) flowsDescribe(ctx context.Context, t *trafficTarget, c traffic.Category, w traffic.Window, out *TrafficSeries) error {
	f := t.flows
	out.Sampled, out.AtLeast, out.Protocol, out.VLANs = true, !f.first.sure, flowsProtocol(f.family), f.vlans
	out.Stale = out.LastAt > 0 && out.Now-out.LastAt > trafficStale
	if out.LastAt == 0 {
		out.Empty = "nothing"
	}
	if f.view != nil {
		out.Samples = f.first.samples.In + f.first.samples.Out
		out.Error = flowsError(out.Samples)
		return nil
	}
	step, days := traffic.FlowStepFor(w.From, w.To, flowsPoints, platformNow())
	w.Step = step
	switch t.Kind {
	case string(traffic.VLAN):
		// Nobody waits for the samples of all pairs to be counted. Their number
		// follows from the packets, and is large in any case.
		var infrastructure int64
		if err := a.DB.QueryRowContext(ctx, `SELECT infrastructure_id FROM vlans WHERE id = ?`, t.ID).Scan(&infrastructure); err != nil {
			return err
		}
		rate, err := a.Traffic.FlowRate(ctx, infrastructure)
		if err != nil {
			return err
		}
		points, err := a.flowsRead(ctx, f, traffic.Packets, traffic.Window{From: out.Start, To: out.End, Step: out.Step})
		if err != nil {
			return err
		}
		if st := traffic.Summarise(points); st != nil && rate > 0 {
			out.Samples = int64(st.TotalIn / rate)
		}
	default:
		views := []traffic.FlowView{{Member: t.Member, Family: f.family, Open: f.public != nil, PublicVLANs: f.public}}
		if t.Kind != string(traffic.Member) {
			views = nil
			days = false
			for i, s := range f.parts {
				if i == 0 || f.parts[i-1].Ref != s.Ref {
					views = append(views, traffic.FlowView{Member: t.Member, Family: f.family, Port: s.Ref})
				}
			}
		}
		for _, v := range views {
			all, err := a.Traffic.Partners(ctx, v, w, days)
			if err != nil {
				return err
			}
			for _, x := range all {
				out.Samples += x.Samples.In + x.Samples.Out
			}
		}
	}
	out.Error = flowsError(out.Samples)
	return nil
}

// flowsWindow reads the period like trafficWindow and chooses a resolution that
// pairs are kept in. days is set when only the days between members reach back
// far enough. They know no VLANs, so with one the window begins later.
func (a *API) flowsWindow(r *http.Request, now time.Time, vlan bool) (w traffic.Window, period string, days bool, err error) {
	if w, period, err = trafficWindow(r, now); err != nil {
		return w, "", false, err
	}
	days, err = a.flowsStep(r.Context(), &w, flowsPoints, vlan, now)
	if days || period == "" {
		w.From -= w.From % w.Step
		w.To = min(w.To+(w.Step-w.To%w.Step)%w.Step, now.Unix())
	}
	return w, period, days, err
}

func (a *API) flowsStep(ctx context.Context, w *traffic.Window, points int, vlan bool, now time.Time) (days bool, err error) {
	w.Step, days = traffic.FlowStepFor(w.From, w.To, points, now)
	if vlan {
		if days {
			w.From = max(w.From, now.Add(-traffic.FlowSteps[3].Keep).Unix())
		}
		return false, nil
	}
	// What came from the older system is there by the day only. A window that
	// begins before our own samples shows it, unless it is as short as a day
	// and holds some of ours.
	own, _, err := a.Traffic.FlowSpan(ctx, false)
	if err != nil {
		return days, err
	}
	first, _, err := a.Traffic.FlowSpan(ctx, true)
	if err != nil || first == 0 || own != 0 && (first >= own || w.From >= own) {
		return days, err
	}
	if own == 0 || w.To <= own || w.To-w.From > 2*86400 {
		w.Step, days = traffic.FlowDays.Seconds, true
	}
	return days, nil
}

// flowsReader is a member whose traffic with others somebody wants to see.
type flowsReader struct {
	id       int64
	name     string
	own      bool // the reader belongs to it, or to the exchange
	operator bool
	public   map[int64]bool // VLANs
}

func (f flowsReader) view() traffic.FlowView {
	return traffic.FlowView{Member: f.id, Open: !f.own, PublicVLANs: f.public}
}

func (a *API) flowsOpen(ctx context.Context, p *identity.Principal) (bool, error) {
	var audience trafficAudience
	err := settings.Read(ctx, a.DB, "traffic", &audience)
	audience.Members = audience.Pairs
	return audience.open(p, traffic.Member), err
}

// flowsPublic lists the VLANs whose traffic others than the members on them may
// see, as far as traffic between members is open to them at all.
func (a *API) flowsPublic(ctx context.Context) (map[int64]bool, error) {
	out := map[int64]bool{}
	rs, err := a.DB.QueryContext(ctx, `SELECT id FROM vlans WHERE private = 0`)
	_, err = collect(rs, err, func(rs *sql.Rows, id *int64) error { defer func() { out[*id] = true }(); return rs.Scan(id) })
	return out, err
}

// flowsWho finds the member and checks that the reader may see its pairs.
func (a *API) flowsWho(ctx context.Context, p *identity.Principal, id int64) (*flowsReader, error) {
	f := &flowsReader{id: id, own: p.CanSee(id), operator: p != nil && p.Role == identity.Operator}
	open, err := a.flowsOpen(ctx, p)
	if err != nil {
		return nil, err
	}
	if !f.own && !open {
		if p == nil {
			return nil, identity.ErrSignedOut
		}
		return nil, errTrafficHidden
	}
	var listed bool
	if err := a.DB.QueryRowContext(ctx, `SELECT m.display_name, `+membersListed+` FROM members m WHERE m.id = ?`, id).Scan(&f.name, &listed); errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("Member")
	} else if err != nil {
		return nil, err
	}
	if !f.own && !listed { // others learn of it only when it had traffic
		first, err := a.Traffic.FlowFirst(ctx, id)
		if err != nil {
			return nil, err
		}
		if first == 0 {
			return nil, httpx.NotFound("Member")
		}
	}
	f.public, err = a.flowsPublic(ctx)
	return f, err
}

// FlowsPartner is one member that another one exchanged traffic with. In came
// from it, Out went to it. Amounts are bytes, or packets.
type FlowsPartner struct {
	MemberID int64         `json:"memberId"`
	Name     string        `json:"name"` // empty when its record is gone
	ASN      int64         `json:"asn"`
	In       trafficNumber `json:"in"`
	Out      trafficNumber `json:"out"`
	Sum      trafficNumber `json:"sum"`
	Share    trafficNumber `json:"share"` // of the traffic with everybody
	IPv4     TrafficPair   `json:"ipv4"`
	IPv6     TrafficPair   `json:"ipv6"`
	Error    trafficNumber `json:"error"` // likely error of the sum, as a share; null when it is not known
	samples  int64
}

// flowsList adds up both IP versions of every partner and names them.
func (a *API) flowsList(ctx context.Context, found []traffic.FlowPartner, c traffic.Category) (out []FlowsPartner, sum TrafficPair, err error) {
	at := map[int64]*FlowsPartner{}
	for _, x := range found {
		p := at[x.Member]
		if p == nil {
			p = &FlowsPartner{MemberID: x.Member}
			at[x.Member] = p
		}
		amount := x.Bytes
		if c == traffic.Packets {
			amount = x.Packets
		}
		side := &p.IPv4
		if x.Family == 6 {
			side = &p.IPv6
		}
		*side = trafficPair(float64(amount.In), float64(amount.Out))
		p.In, p.Out, p.samples = p.In+side.In, p.Out+side.Out, p.samples+x.Samples.In+x.Samples.Out
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name, coalesce(asn, 0) FROM members`)
	if _, err = collect(rs, err, func(rs *sql.Rows, x *FlowsPartner) error {
		if err := rs.Scan(&x.MemberID, &x.Name, &x.ASN); err != nil {
			return err
		}
		if p := at[x.MemberID]; p != nil {
			p.Name, p.ASN = x.Name, x.ASN
		}
		return nil
	}); err != nil {
		return nil, sum, err
	}
	out = []FlowsPartner{}
	for _, p := range at {
		p.Sum, p.Error = p.In+p.Out, flowsError(p.samples)
		sum.In, sum.Out = sum.In+p.In, sum.Out+p.Out
		out = append(out, *p)
	}
	for i := range out {
		if all := sum.In + sum.Out; all > 0 {
			out[i].Share = trafficNumber(math.Round(float64(out[i].Sum/all)*1e5) / 1e5)
		}
	}
	slices.SortFunc(out, func(x, y FlowsPartner) int {
		return cmp.Or(strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.MemberID, y.MemberID))
	})
	return out, sum, nil
}

func flowsSort[T any](get func(T) trafficNumber) func(a, b T) int {
	return func(a, b T) int { return trafficCompare(get(a), get(b)) }
}

// flowsPartners lists everybody a member exchanged traffic with.
func (a *API) flowsPartners(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, now, vlan := r.Context(), platformNow(), portsInt(r, "vlan")
	who, err := a.flowsWho(ctx, platformUser(r), id)
	if err != nil {
		return err
	}
	c, err := trafficCategory(r, []string{"bits", "packets"})
	if err != nil {
		return err
	}
	window, period, days, err := a.flowsWindow(r, now, vlan != 0)
	if err != nil {
		return err
	}
	view := who.view()
	if vlan != 0 {
		view.VLANs = map[int64]bool{vlan: true}
	}
	found, err := a.Traffic.Partners(ctx, view, window, days)
	if err != nil {
		return err
	}
	all, sum, err := a.flowsList(ctx, found, c)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(p FlowsPartner) bool { return p.Sum == 0 }) // packets of days from the older system
	out := struct {
		Page[FlowsPartner]
		Member    TrafficScope   `json:"member"`
		Own       bool           `json:"own"` // the reader belongs to the member, not to the exchange
		Sum       TrafficPair    `json:"sum"`
		Period    string         `json:"period"`
		Start     int64          `json:"start"`
		End       int64          `json:"end"`
		Measured  trafficNumber  `json:"measured"`  // share of the time with samples
		Since     int64          `json:"since"`     // the first ones ever, 0 for none
		LastAt    int64          `json:"lastAt"`    // the newest, 0 for none
		ByFamily  bool           `json:"byFamily"`  // both IP versions occur
		VLANs     []TrafficScope `json:"vlans"`     // of the member, to choose from
		MayChoose bool           `json:"mayChoose"` // the pairs of all members are open to the reader
		Now       int64          `json:"now"`
	}{Member: TrafficScope{ID: who.id, Name: who.name}, Sum: sum, Period: period, Start: window.From, End: window.To, Now: now.Unix()}
	p := platformUser(r)
	out.Own = p != nil && p.Role != identity.Operator && p.MemberID == id
	seconds, err := a.Traffic.FlowMeasured(ctx, window, days && c != traffic.Packets)
	if err != nil {
		return err
	}
	out.Measured = trafficNumber(min(1, float64(seconds)/float64(window.To-window.From)))
	if out.Since, out.LastAt, err = a.Traffic.FlowSpan(ctx, true); err != nil {
		return err
	}
	if out.MayChoose, err = a.flowsOpen(ctx, p); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT v.id, v.name, i.name FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id JOIN port_vlans pv ON pv.vlan_id = v.id JOIN ports p ON p.id = pv.port_id WHERE p.member_id = ? AND (v.private = 0 OR ?) ORDER BY v.name COLLATE NOCASE, v.id`, id, who.own)
	if out.VLANs, err = collect(rs, err, func(rs *sql.Rows, v *TrafficScope) error { return rs.Scan(&v.ID, &v.Name, &v.Detail) }); err != nil {
		return err
	}
	columns := map[string]func(a, b FlowsPartner) int{
		"member": func(a, b FlowsPartner) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		},
		"in": flowsSort(func(p FlowsPartner) trafficNumber { return p.In }), "out": flowsSort(func(p FlowsPartner) trafficNumber { return p.Out }), "sum": flowsSort(func(p FlowsPartner) trafficNumber { return p.Sum }),
		"ipv4": flowsSort(func(p FlowsPartner) trafficNumber { return p.IPv4.In + p.IPv4.Out }), "ipv6": flowsSort(func(p FlowsPartner) trafficNumber { return p.IPv6.In + p.IPv6.Out }),
	}
	var v4, v6 bool
	for _, p := range all {
		v4, v6 = v4 || p.IPv4.In+p.IPv4.Out > 0, v6 || p.IPv6.In+p.IPv6.Out > 0
	}
	out.ByFamily = v4 && v6
	text := func(p FlowsPartner) string { return p.Name + " as" + strconv.FormatInt(p.ASN, 10) }
	if r.URL.Query().Get("format") == "csv" {
		unit := map[traffic.Category]string{traffic.Bits: "bytes", traffic.Packets: "packets"}[c]
		rows := [][]string{{"member", "asn", "received_" + unit, "sent_" + unit, "total_" + unit, "share", "ipv4_received_" + unit, "ipv4_sent_" + unit, "ipv6_received_" + unit, "ipv6_sent_" + unit, "samples"}}
		for _, x := range trafficSorted(r, all, text, columns, "-sum") {
			row := []string{x.Name, strconv.FormatInt(x.ASN, 10)}
			for _, v := range []trafficNumber{x.In, x.Out, x.Sum, x.Share, x.IPv4.In, x.IPv4.Out, x.IPv6.In, x.IPv6.Out} {
				b, _ := v.MarshalJSON()
				row = append(row, string(b))
			}
			rows = append(rows, append(row, strconv.FormatInt(x.samples, 10)))
		}
		return membersSendCSV(w, fmt.Sprintf("traffic-partners-%d-%s.csv", id, unit), rows)
	}
	out.Page = trafficPage(r, all, text, columns, "-sum")
	return httpx.JSON(w, 200, out)
}

// flowsPair is the chart of one member with one partner.
func (a *API) flowsPair(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	partner, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	ctx, now, vlan := r.Context(), platformNow(), portsInt(r, "vlan")
	who, err := a.flowsWho(ctx, platformUser(r), id)
	if err != nil {
		return err
	}
	allowed := []string{"bits", "packets"}
	c, err := trafficCategory(r, allowed)
	if err != nil {
		return err
	}
	family, err := flowsFamily(r)
	if err != nil {
		return err
	}
	window, period, days, err := a.flowsWindow(r, now, vlan != 0)
	if err != nil {
		return err
	}
	t, err := a.flowsTarget(ctx, who, partner, family, vlan)
	if err != nil {
		return err
	}
	t.flows.days = days
	out, err := a.trafficLoad(ctx, t, c, window, now)
	if err != nil {
		return err
	}
	out.Period, out.Categories, out.Protocols = period, allowed, []string{"ipv4", "ipv6"}
	return trafficAnswer(w, r, out, c)
}

// flowsTarget describes a pair of members. vlan narrows it down to one VLAN.
func (a *API) flowsTarget(ctx context.Context, who *flowsReader, partner int64, family int, vlan int64) (*trafficTarget, error) {
	t := &trafficTarget{Kind: "pair", ID: partner, Member: who.id, Detail: who.name}
	var listed bool
	err := a.DB.QueryRowContext(ctx, `SELECT m.display_name, `+membersListed+` FROM members m WHERE m.id = ? AND m.id <> ?`, partner, who.id).Scan(&t.Name, &listed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("Partner")
	}
	if err != nil {
		return nil, err
	}
	view := who.view()
	view.Partner = partner
	if !who.operator && !listed {
		// Others learn of a member that the directory leaves out only when the
		// two had traffic.
		first, last, err := a.Traffic.FlowSpan(ctx, true)
		if err != nil {
			return nil, err
		}
		all, _, _, err := a.Traffic.Pair(ctx, view, nil, traffic.Bits, traffic.Window{From: first - traffic.FlowDays.Seconds, To: last, Step: traffic.FlowDays.Seconds}, true)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(all, func(p traffic.Point) bool { return p.In+p.Out > 0 }) {
			return nil, httpx.NotFound("Partner")
		}
	}
	view.Family = family
	f := &flowsSource{family: family, view: &view, vlans: []TrafficScope{}}
	shared, err := a.Traffic.FlowVLANs(ctx, who.id, partner)
	if err != nil {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT v.id, v.name, i.name, v.infrastructure_id, v.private FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.id IN (SELECT value FROM json_each(?)) ORDER BY i.is_primary DESC, v.name COLLATE NOCASE`, peeringJSON(shared))
	if _, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var v TrafficScope
		var infrastructure int64
		var private bool
		if err := rs.Scan(&v.ID, &v.Name, &v.Detail, &infrastructure, &private); err != nil {
			return err
		}
		if private && !who.own {
			return nil
		}
		f.vlans = append(f.vlans, v)
		if vlan == 0 || v.ID == vlan {
			f.infrastructures = append(f.infrastructures, infrastructure)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if vlan != 0 {
		if !slices.ContainsFunc(f.vlans, func(v TrafficScope) bool { return v.ID == vlan }) {
			return nil, httpx.NotFound("VLAN")
		}
		view.VLANs = map[int64]bool{vlan: true}
	}
	t.flows = f
	return t, nil
}

// FlowsMember is a member in the list to choose from.
type FlowsMember struct {
	MemberID int64         `json:"memberId"`
	Name     string        `json:"name"`
	ASN      int64         `json:"asn"`
	Sum      trafficNumber `json:"sum"` // sent and received
	Share    trafficNumber `json:"share"`
	IPv4     trafficNumber `json:"ipv4"`
	IPv6     trafficNumber `json:"ipv6"`
	Part6    trafficNumber `json:"part6"` // share of IPv6 in the sum
}

// flowsMembers lists the members with their sampled traffic. It is where those
// who may see the pairs of everybody choose one.
func (a *API) flowsMembers(w http.ResponseWriter, r *http.Request) error {
	ctx, now, p := r.Context(), platformNow(), platformUser(r)
	open, err := a.flowsOpen(ctx, p)
	if err != nil {
		return err
	}
	if !open {
		if p == nil {
			return identity.ErrSignedOut
		}
		return errTrafficHidden
	}
	c, err := trafficCategory(r, []string{"bits", "packets"})
	if err != nil {
		return err
	}
	window, period, err := trafficWindow(r, now)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name, coalesce(asn,0) FROM members`)
	all, err := collect(rs, err, func(rs *sql.Rows, v *FlowsMember) error { return rs.Scan(&v.MemberID, &v.Name, &v.ASN) })
	if err != nil {
		return err
	}
	older := map[traffic.Subject]int64{}
	if c == traffic.Bits { // nobody counted the packets of those days, see Pair
		if older, err = a.Traffic.ImportedTotals(ctx, window); err != nil {
			return err
		}
	}
	public, err := a.flowsPublic(ctx)
	if err != nil {
		return err
	}
	for _, family := range []int{4, 6} {
		kind := traffic.Member.InFamily(family)
		subjects, err := traffic.ResolveAll(ctx, a.DB, kind)
		if err != nil {
			return err
		}
		owner := map[traffic.Subject]int64{}
		for id, s := range subjects {
			owner[s] = id
		}
		if p == nil || p.Role != identity.Operator {
			// The sum of a member holds its private VLANs, so others get that
			// of its port VLANs without those.
			kind = traffic.PortVLAN.InFamily(family)
			if owner, err = a.Traffic.FlowPorts(ctx, traffic.FlowView{Family: family, Open: true, PublicVLANs: public}); err != nil {
				return err
			}
			if p != nil { // whose own page has them
				own, err := a.Traffic.FlowPorts(ctx, traffic.FlowView{Member: p.MemberID, Family: family})
				if err != nil {
					return err
				}
				maps.Copy(owner, own)
			}
		}
		stats, err := a.Traffic.Compare(ctx, kind, c, window)
		if err != nil {
			return err
		}
		sums := map[int64]trafficNumber{}
		for s, st := range stats {
			x := trafficStats(st, c, window)
			sums[owner[s]] += trafficKnown(x.Total.In) + trafficKnown(x.Total.Out)
		}
		for i := range all {
			amount := trafficNumber(older[subjects[all[i].MemberID]]) + sums[all[i].MemberID]
			if all[i].Sum += amount; family == 4 {
				all[i].IPv4 = amount
			} else {
				all[i].IPv6 = amount
			}
		}
	}
	all = slices.DeleteFunc(all, func(v FlowsMember) bool { return v.Sum == 0 })
	var sum trafficNumber
	for _, v := range all {
		sum += v.Sum
	}
	for i := range all {
		v := &all[i]
		v.Share, v.Part6 = trafficNumber(math.Round(float64(v.Sum/sum)*1e5)/1e5), trafficNumber(math.Round(float64(v.IPv6/v.Sum)*1e4)/1e4)
	}
	page := trafficPage(r, all, func(v FlowsMember) string { return v.Name + " as" + strconv.FormatInt(v.ASN, 10) }, map[string]func(a, b FlowsMember) int{
		"member": func(a, b FlowsMember) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) },
		"sum":    flowsSort(func(v FlowsMember) trafficNumber { return v.Sum }), "ipv4": flowsSort(func(v FlowsMember) trafficNumber { return v.IPv4 }),
		"ipv6": flowsSort(func(v FlowsMember) trafficNumber { return v.IPv6 }), "part6": flowsSort(func(v FlowsMember) trafficNumber { return v.Part6 }),
	}, "-sum")
	_, last, err := a.Traffic.FlowSpan(ctx, true)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": page.Items, "total": page.Total, "period": period, "start": window.From, "end": window.To, "lastAt": last, "now": now.Unix()})
}

// flowsWeek is what a member exchanged with each other one in the last seven
// days, for the peering manager: it helps to decide whom to peer with. The
// second result is false while nothing is sampled. A damaged file of the
// measurements must not take the peering manager with it.
func (a *API) flowsWeek(ctx context.Context, member int64) (map[int64]TrafficPair, bool) {
	if !a.flowsHave(ctx) {
		return nil, false
	}
	now := platformNow()
	w := traffic.Window{From: now.Unix() - trafficPeriods["week"], To: now.Unix()}
	days, err := a.flowsStep(ctx, &w, flowsPoints, false, now)
	var found []traffic.FlowPartner
	if err == nil {
		found, err = a.Traffic.Partners(ctx, traffic.FlowView{Member: member}, w, days)
	}
	if err != nil {
		slog.WarnContext(ctx, "reading the traffic of a member with others", "member", member, "err", err)
		return nil, false
	}
	out := map[int64]TrafficPair{}
	for _, x := range found {
		p := out[x.Member]
		out[x.Member] = TrafficPair{p.In + trafficNumber(x.Bytes.In), p.Out + trafficNumber(x.Bytes.Out)}
	}
	return out, true
}

// flowsLargest is the member with which another one exchanged most in the last
// seven days, 0 when there is none.
func (a *API) flowsLargest(ctx context.Context, member int64) (id int64, name string, err error) {
	week, _ := a.flowsWeek(ctx, member)
	most := trafficNumber(0)
	for other, x := range week {
		if x.In+x.Out > most {
			id, most = other, x.In+x.Out
		}
	}
	if id == 0 {
		return 0, "", nil
	}
	err = a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT display_name FROM members WHERE id = ?), '')`, id).Scan(&name)
	if name == "" { // its record is gone
		id = 0
	}
	return id, name, err
}
