package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// FlowRow is the traffic of five minutes from one MAC address to another. The
// keys are fixed: collectors on other machines send them.
type FlowRow struct {
	Agent   string `json:"agent"` // the switch that took the samples
	Port    int64  `json:"port"`  // interface number where the frames came in, or 0
	VLAN    int64  `json:"vlan"`  // the 802.1Q tag, or 0
	Src     string `json:"src"`
	Dst     string `json:"dst"`
	Proto   int    `json:"proto"`
	Bytes   int64  `json:"bytes"` // of all frames, not only of the sampled ones
	Packets int64  `json:"packets"`
	Samples int64  `json:"samples"`
}

// FlowReport is one call: a portion of what a collector saw in one period.
type FlowReport struct {
	Run     string    `json:"run"` // chosen by the collector when it starts; empty for a call that only says hello
	End     string    `json:"end"` // of the period, RFC 3339, a multiple of five minutes
	Portion int64     `json:"portion"`
	Last    bool      `json:"last"`
	Agents  []string  `json:"agents"`
	Lost    int64     `json:"lost"`
	Rows    []FlowRow `json:"rows"`
}

// FlowAnswer counts samples. A portion that comes again gets the answer of the
// first time and counts once.
type FlowAnswer struct {
	Accepted int64            `json:"accepted"`
	Ignored  int64            `json:"ignored"`
	Reasons  map[string]int64 `json:"reasons"`
	Repeated bool             `json:"repeated"`
}

const flowsBatch = 5000

// Why samples are not placed. The words are part of the answer to collectors
// and have texts in flows.reason.
const (
	flowsInvalid = "invalid"
	flowsTime    = "time"
	flowsAgent   = "unknown_agent"
	flowsCore    = "core_port"
	flowsVLAN    = "unknown_vlan"
	flowsGroup   = "group"
	flowsMAC     = "unknown_mac"
	flowsSame    = "same_port"
)

// flowsReport takes a portion from a collector and turns its MAC addresses into
// the ports that have them now. A row that makes no sense is counted and left
// out; it never stops the others.
func (a *API) flowsReport(w http.ResponseWriter, r *http.Request) error {
	var in FlowReport
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.Rows) > flowsBatch || len(in.Agents) > flowsBatch {
		return &httpx.Error{Status: 413, Code: "too_large", Message: fmt.Sprintf("At most %d rows fit into one call", flowsBatch)}
	}
	ctx, now := r.Context(), platformNow()
	p := traffic.FlowPortion{Run: in.Run, Number: in.Portion, Source: a.ID.ClientIP(r), Username: identity.From(ctx).Username, Lost: max(in.Lost, 0)}
	out := FlowAnswer{Reasons: map[string]int64{}}
	if in.Run == "" && len(in.Rows) == 0 {
		if _, _, err := a.Traffic.AddFlows(ctx, p, now); err != nil {
			return err
		}
		return httpx.JSON(w, 200, out)
	}
	bad := check{}
	end, err := time.Parse(time.RFC3339, in.End)
	if err != nil || end.Unix()%300 != 0 {
		bad["end"] = "time"
	}
	if in.Run == "" || len(in.Run) > 64 {
		bad["run"] = "required"
	}
	if in.Portion < 1 {
		bad["portion"] = "range"
	}
	if err := bad.err(); err != nil {
		return err
	}
	if end.Before(now.Add(-peeringLate)) || end.After(now.Add(5*time.Minute+peeringTooEarly)) {
		// Trying again would not help the collector, so this is no error. That it
		// called is noted, so that somebody finds out about its clock.
		for _, x := range in.Rows {
			out.Ignored += max(x.Samples, 1)
		}
		out.Reasons[flowsTime] = out.Ignored
		p.Run = ""
		if _, _, err := a.Traffic.AddFlows(ctx, p, now); err != nil {
			return err
		}
		return httpx.JSON(w, 200, out)
	}
	p.Time = end.Unix()
	places, err := a.flowsPlaces(ctx, end)
	if err != nil {
		return err
	}
	places.portion(in, &p, &out)
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	p.Answer = string(b)
	before, again, err := a.Traffic.AddFlows(ctx, p, now)
	if err != nil {
		return err
	}
	if again {
		if err := json.Unmarshal([]byte(before), &out); err != nil {
			return err
		}
		out.Repeated = true
	}
	if in.Last {
		// What fails here is made up for with the next period. A collector that
		// gives up waiting has delivered all the same, so this goes on without it.
		if _, err := a.Traffic.SumFlows(context.WithoutCancel(ctx), a.DB); err != nil {
			slog.WarnContext(ctx, "adding up samples failed", "err", err)
		}
	}
	return httpx.JSON(w, 200, out)
}

type flowsPort struct {
	pair, member traffic.Subject // of IPv4; the marks are the same for IPv6
	id           int64
}

// flowsMap is what the records say about switches, VLANs and MAC addresses.
type flowsMap struct {
	agents map[string][2]int64 // switch and infrastructure by address
	only   int64               // the infrastructure, when there is a single one
	core   map[[2]int64]bool   // interfaces between switches, by switch and number
	vlans  map[int64][]flowsVlan
	ports  map[int64]*flowsPort // by port VLAN
	macs   map[int64]map[string]int64
}

type flowsVlan struct {
	id, tag int64
	private bool
}

// flowsPlaces reads the records. Port VLANs that were made after the end of the
// period are left out: what came earlier was somebody else's.
func (a *API) flowsPlaces(ctx context.Context, end time.Time) (*flowsMap, error) {
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var set struct{ FlowMacs string }
	if err := settings.Read(ctx, tx, "traffic", &set); err != nil {
		return nil, err
	}
	m := &flowsMap{agents: map[string][2]int64{}, core: map[[2]int64]bool{}, vlans: map[int64][]flowsVlan{}, ports: map[int64]*flowsPort{}, macs: map[int64]map[string]int64{}}
	each := func(query string, scan func(*sql.Rows) error, args ...any) {
		if err == nil {
			var rs *sql.Rows
			rs, err = tx.QueryContext(ctx, query, args...)
			_, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error { return scan(rs) })
		}
	}
	each(`SELECT id FROM infrastructures`, func(rs *sql.Rows) error {
		before := m.only
		if err := rs.Scan(&m.only); err != nil {
			return err
		}
		if before != 0 {
			m.only = -1
		}
		return nil
	})
	m.only = max(m.only, 0)
	// A switch that is out of use loses its address to the one that took its place.
	each(`SELECT id, infrastructure_id, coalesce(mgmt_ipv4,''), coalesce(mgmt_ipv6,''), coalesce(loopback_ip,''), hostname FROM switches ORDER BY active, id`, func(rs *sql.Rows) error {
		var at [2]int64
		var names [4]string
		if err := rs.Scan(&at[0], &at[1], &names[0], &names[1], &names[2], &names[3]); err != nil {
			return err
		}
		for _, n := range names {
			if ip, ok := peeringAddress(n); ok {
				m.agents[ip.String()] = at
			}
		}
		return nil
	})
	// A LAG may show up under the number of the whole.
	each(`SELECT sp.switch_id, coalesce(sp.if_index, 0), coalesce(sp.lag_if_index, 0) FROM switch_ports sp WHERE sp.role = 'core' OR sp.id IN (SELECT l.switch_port_id FROM core_links c JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id))`, func(rs *sql.Rows) error {
		var on, index, lag int64
		err := rs.Scan(&on, &index, &lag)
		m.core[[2]int64{on, index}], m.core[[2]int64{on, lag}] = index != 0, lag != 0
		return err
	})
	each(`SELECT id, infrastructure_id, tag, private FROM vlans ORDER BY id`, func(rs *sql.Rows) error {
		var v flowsVlan
		var infrastructure int64
		err := rs.Scan(&v.id, &infrastructure, &v.tag, &v.private)
		m.vlans[infrastructure] = append(m.vlans[infrastructure], v)
		m.macs[v.id] = map[string]int64{}
		return err
	})
	if err != nil {
		return nil, err
	}
	pairs, err := traffic.ResolveAll(ctx, tx, traffic.PortVLAN4)
	if err != nil {
		return nil, err
	}
	members, err := traffic.ResolveAll(ctx, tx, traffic.Member4)
	if err != nil {
		return nil, err
	}
	each(`SELECT pv.id, p.member_id FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.created_at <= ?`, func(rs *sql.Rows) error {
		var member int64
		x := &flowsPort{}
		err := rs.Scan(&x.id, &member)
		x.pair, x.member = pairs[x.id], members[member]
		m.ports[x.id] = x
		return err
	}, platformStamp(end))
	add := func(rs *sql.Rows) error {
		var vlan, port int64
		var mac string
		if err := rs.Scan(&vlan, &mac, &port); err != nil {
			return err
		}
		if m.macs[vlan][mac] == 0 && m.ports[port] != nil {
			m.macs[vlan][mac] = port
		}
		return nil
	}
	// The first one to name an address keeps it. An address that two ports have
	// been seen with belongs to the one that had it last.
	if set.FlowMacs != "configured" {
		each(`SELECT l.vlan_id, l.mac, pv.id FROM learned_macs l JOIN port_vlans pv ON pv.port_id = l.port_id AND pv.vlan_id = l.vlan_id ORDER BY l.last_seen DESC, pv.id DESC`, add)
	}
	if set.FlowMacs != "learned" {
		each(`SELECT vlan_id, mac, port_vlan_id FROM port_macs ORDER BY id DESC`, add)
	}
	return m, err
}

// find looks for the port VLANs of a row. mac is an address that has none.
func (m *flowsMap) find(infrastructure int64, x *FlowRow) (from, to *flowsPort, private bool, reason string, strange []string) {
	reason = flowsVLAN
	unknown := map[string]bool{}
	for _, v := range m.vlans[infrastructure] {
		// Some switches leave the tag out. Then the addresses have to tell.
		if v.tag != x.VLAN && x.VLAN != 0 {
			continue
		}
		s, d := m.ports[m.macs[v.id][x.Src]], m.ports[m.macs[v.id][x.Dst]]
		switch {
		case s != nil && d != nil && s != d && to != nil:
			return nil, nil, false, flowsVLAN, nil // on two VLANs, and no tag
		case s != nil && d != nil && s != d:
			from, to, private, reason = s, d, v.private, ""
		case to != nil:
		case s != nil && d != nil:
			reason = flowsSame
		case reason != flowsSame:
			reason = flowsMAC
			for mac, port := range map[string]*flowsPort{x.Src: s, x.Dst: d} {
				if known, seen := unknown[mac]; !seen || known {
					unknown[mac] = port == nil
				}
			}
		}
	}
	if reason == flowsMAC {
		for mac, is := range unknown {
			if is {
				strange = append(strange, mac)
			}
		}
	}
	return from, to, private, reason, strange
}

var flowsDigits = strings.NewReplacer(":", "", "-", "", ".", "") // made once, because a portion has thousands of rows

func flowsHex(mac string) (string, bool) {
	mac = strings.ToLower(flowsDigits.Replace(mac))
	_, err := strconv.ParseUint(mac, 16, 48)
	return mac, len(mac) == 12 && err == nil
}

// portion places every row and counts what became of it.
func (m *flowsMap) portion(in FlowReport, p *traffic.FlowPortion, out *FlowAnswer) {
	agents := map[string]*traffic.FlowAgent{}
	agent := func(name string) *traffic.FlowAgent {
		ip, ok := peeringAddress(name)
		if !ok {
			return nil
		}
		x := agents[ip.String()]
		if x == nil {
			at, known := m.agents[ip.String()]
			if !known {
				at[1] = m.only
			}
			x = &traffic.FlowAgent{Address: ip.String(), Switch: at[0], Infrastructure: at[1]}
			agents[x.Address] = x
		}
		return x
	}
	for _, name := range in.Agents {
		agent(name)
	}
	counts := map[[2]string]*traffic.FlowCount{}
	type couple struct {
		from, to int64
		family   int
	}
	pairs := map[couple]*traffic.FlowPair{}
	strangers := map[string]*traffic.FlowStranger{}
	frames := map[string][2]int64{}
	const most = 1 << 50 // more than any network carries in five minutes
	for i := range in.Rows {
		x := &in.Rows[i]
		at := agent(x.Agent)
		var ok1, ok2 bool
		x.Src, ok1 = flowsHex(x.Src)
		x.Dst, ok2 = flowsHex(x.Dst)
		var from, to *flowsPort
		var private bool
		reason, strange := "", []string(nil)
		switch {
		case at == nil, !ok1, !ok2, x.Proto != 4 && x.Proto != 6, x.Bytes <= 0, x.Packets <= 0, x.Samples <= 0, x.Bytes > most, x.Packets > x.Bytes, x.Samples > x.Packets, x.VLAN < 0, x.VLAN > 4094, x.Port < 0, flowsMany(x.Src):
			reason = flowsInvalid
		case at.Infrastructure == 0:
			reason = flowsAgent
		case m.core[[2]int64{at.Switch, x.Port}]:
			reason = flowsCore // it has been counted where it came in
		case flowsMany(x.Dst):
			reason = flowsGroup
		default:
			from, to, private, reason, strange = m.find(at.Infrastructure, x)
		}
		if reason == flowsInvalid {
			out.Ignored += max(min(x.Samples, most), 1)
			out.Reasons[reason] += max(min(x.Samples, most), 1)
			continue
		}
		n := frames[at.Address]
		frames[at.Address] = [2]int64{n[0] + x.Packets, n[1] + x.Samples}
		c := counts[[2]string{at.Address, reason}]
		if c == nil {
			c = &traffic.FlowCount{Agent: at.Address, Reason: reason}
			counts[[2]string{at.Address, reason}] = c
		}
		c.Samples, c.Bytes = c.Samples+x.Samples, c.Bytes+x.Bytes
		for _, mac := range strange {
			key := fmt.Sprint(mac, " ", x.VLAN)
			s := strangers[key]
			if s == nil {
				s = &traffic.FlowStranger{MAC: mac, Tag: x.VLAN, Agent: at.Address}
				strangers[key] = s
			}
			if mac == x.Src {
				s.Agent, s.Port = at.Address, x.Port
			}
			s.Samples, s.Bytes = s.Samples+x.Samples, s.Bytes+x.Bytes
		}
		if reason != "" {
			out.Ignored += x.Samples
			out.Reasons[reason] += x.Samples
			continue
		}
		out.Accepted += x.Samples
		k := couple{from.id, to.id, x.Proto}
		f := pairs[k]
		if f == nil {
			as := func(s traffic.Subject, kind traffic.Kind) traffic.Subject { s.Kind = kind.InFamily(x.Proto); return s }
			f = &traffic.FlowPair{From: as(from.pair, traffic.PortVLAN), To: as(to.pair, traffic.PortVLAN), FromMember: as(from.member, traffic.Member), ToMember: as(to.member, traffic.Member), Private: private}
			pairs[k] = f
		}
		f.Bytes, f.Packets, f.Samples = f.Bytes+x.Bytes, f.Packets+x.Packets, f.Samples+x.Samples
	}
	for _, x := range agents {
		if n := frames[x.Address]; n[1] > 0 {
			x.Rate = n[0] / n[1]
		}
		p.Agents = append(p.Agents, *x)
	}
	for _, c := range counts {
		p.Counts = append(p.Counts, *c)
	}
	for _, f := range pairs {
		p.Pairs = append(p.Pairs, *f)
	}
	for _, s := range strangers {
		p.Strangers = append(p.Strangers, *s)
	}
	// Only those with most traffic: the list is there to find mistakes.
	slices.SortFunc(p.Strangers, func(a, b traffic.FlowStranger) int { return int(max(min(b.Bytes-a.Bytes, 1), -1)) })
	p.Strangers = p.Strangers[:min(len(p.Strangers), 100)]
}

// flowsMany says whether an address stands for several receivers, such as all
// of a VLAN.
func flowsMany(mac string) bool {
	first, _ := strconv.ParseUint(mac[:min(len(mac), 2)], 16, 8)
	return first&1 == 1
}
