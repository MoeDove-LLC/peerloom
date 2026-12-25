package api

import (
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/cloudflare"
)

// PTR records at Cloudflare. This file compares what the exchange wants with
// what is there and says what to do. It neither asks Cloudflare nor the
// database, so every rule about whose record is whose stands here.

// ptrMark is the comment on every record that is made here.
const ptrMark = "Peerloom"

// ptrRecord is a record that is ours. id 0 has not been stored yet.
type ptrRecord struct {
	id       int64
	address  netip.Addr
	zoneID   string
	zone     string
	recordID string // empty: sent, but no answer came
	content  string
	made     bool // here; otherwise it was taken over as it was
	mayGo    bool // an operator agreed to its deletion
	wanted   bool // there is a host name for it
	arrived  bool // the record whose answer was lost is there; its id is known now
	lost     bool // it is no longer there
}

// ptrSubnet is one VLAN and IP version whose records are kept.
type ptrSubnet struct {
	id, vlanID int64 // vlanID 0: the VLAN is gone
	family     int
	vlan       string
	text       string       // the subnet as it was, for the time after it is gone
	prefix     netip.Prefix // not valid without a subnet, or when it is switched off
	ending     bool         // switched off, its records go without another question
	problem    string
	detail     string

	want    map[netip.Addr]string // host names
	misfit  map[netip.Addr]ptrWant
	refused map[netip.Addr]string // names that Cloudflare did not accept the last time
	ours    []*ptrRecord
	choices map[netip.Addr]ptrChoice

	found []*ptrFinding
	held  int // deletions that wait for an answer
}

// kept tells whether the host names decide here. They do not when a VLAN that was
// switched on earlier got the same addresses since: then its records stay as they
// are until somebody puts that right.
func (s *ptrSubnet) kept() bool { return s.prefix.IsValid() && s.problem != "overlap" }

// ptrWant is a host name that cannot get a record, and why.
type ptrWant struct{ name, reason string }

type ptrChoice struct {
	take  bool
	there []string // the names it was about
}

// ptrFinding is one line about one address.
type ptrFinding struct {
	subnet int64
	addr   netip.Addr
	record int64  // the row of a record of ours that nobody wants any more
	state  string // ok, waiting, failed, conflict, left or unknown
	step   string // what is to be done: add, change or remove
	here   string
	there  []string
	reason string
	detail string
	todo   []*ptrTodo
}

// ptrTodo is one change at Cloudflare, or with take only a note here.
type ptrTodo struct {
	kind    string // add, change, remove, clear (a record of others, as decided) or take
	zone    cloudflare.Zone
	record  string // id at Cloudflare
	content string
	ours    *ptrRecord // nil for a record that was not ours
	marked  bool       // take: it has our mark
	finding *ptrFinding
	done    bool
}

func (f *ptrFinding) do(t ptrTodo) {
	t.finding = f
	f.todo = append(f.todo, &t)
}

// fail explains why nothing came of a line.
func (f *ptrFinding) fail(reason, detail string) {
	if f.state != "conflict" {
		f.state = "failed"
	}
	f.reason, f.detail = reason, detail
}

func ptrSame(a, b string) bool { return strings.EqualFold(a, b) }

// ptrName is the name of an address in the reverse tree, as Cloudflare writes it.
func ptrName(ip netip.Addr) string {
	_, name := dnsReverse(ip)
	return strings.TrimSuffix(name, ".")
}

// ptrAddress is the address that a name in the reverse tree stands for.
func ptrAddress(name string) (ip netip.Addr, ok bool) {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if four, found := strings.CutSuffix(name, ".in-addr.arpa"); found {
		parts := strings.Split(four, ".")
		slices.Reverse(parts)
		ip, _ = netip.ParseAddr(strings.Join(parts, "."))
	} else if six, found := strings.CutSuffix(name, ".ip6.arpa"); found {
		parts := strings.Split(six, ".")
		slices.Reverse(parts)
		var b strings.Builder
		for i, p := range parts {
			if i > 0 && i%4 == 0 {
				b.WriteByte(':')
			}
			b.WriteString(p)
		}
		ip, _ = netip.ParseAddr(b.String())
	}
	return ip, ip.IsValid() && ptrName(ip) == name
}

// ptrPieces cuts a subnet where zones can begin: at whole octets for IPv4, at
// half-bytes for IPv6. A subnet smaller than a /24 gives the /24 around it.
func ptrPieces(p netip.Prefix) []netip.Prefix {
	step, last := 8, 24
	if p.Addr().Is6() {
		step, last = 4, 124
	}
	bits := min((p.Bits()+step-1)/step*step, last)
	if bits <= p.Bits() {
		around, _ := p.Addr().Prefix(bits)
		return []netip.Prefix{around}
	}
	out := []netip.Prefix{}
	for a := p.Addr(); p.Contains(a) && len(out) < 256; {
		out = append(out, netip.PrefixFrom(a, bits))
		b := a.AsSlice()
		for i, add := (bits-1)/8, 1<<((8-bits%8)%8); i >= 0 && add > 0; i-- {
			sum := int(b[i]) + add
			b[i], add = byte(sum), sum>>8
		}
		next, _ := netip.AddrFromSlice(b)
		if !a.Less(next) {
			break // past the last address there is
		}
		a = next
	}
	return out
}

// ptrZoneName is the reverse zone of such a piece.
func ptrZoneName(p netip.Prefix) string {
	drop := (32 - p.Bits()) / 8
	if p.Addr().Is6() {
		drop = (128 - p.Bits()) / 4
	}
	return strings.Join(strings.Split(ptrName(p.Addr()), ".")[drop:], ".")
}

// ptrZone finds the zone that answers for a name: the closest one above it, as
// in the DNS itself. One that is not in use yet comes after a wider one that is,
// or its records would leave the zone that everybody asks.
func ptrZone(zones []cloudflare.Zone, name string) (best cloudflare.Zone, ok bool) {
	for _, z := range zones {
		if name != z.Name && !strings.HasSuffix(name, "."+z.Name) {
			continue
		}
		used, before := z.Status == "active", best.Status == "active"
		if !ok || used && !before || used == before && len(z.Name) > len(best.Name) {
			best, ok = z, true
		}
	}
	return best, ok
}

// PTRZone is a zone that a subnet needs, or the one that serves it.
type PTRZone struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "missing", "unasked", or as Cloudflare calls it
}

func ptrZonesFor(zones []cloudflare.Zone, p netip.Prefix) []PTRZone {
	out := []PTRZone{}
	for _, piece := range ptrPieces(p) {
		need := PTRZone{ptrZoneName(piece), "missing"}
		if z, ok := ptrZone(zones, need.Name); ok {
			need = PTRZone{z.Name, z.Status}
		}
		if !slices.Contains(out, need) {
			out = append(out, need)
		}
	}
	return out
}

// ptrThere is what Cloudflare holds: by the id of the zone, then by address.
type ptrThere map[string]map[netip.Addr][]cloudflare.Record

func ptrNames(records []cloudflare.Record) []string {
	out := []string{}
	for _, r := range records {
		out = append(out, strings.TrimSuffix(r.Content, "."))
	}
	slices.Sort(out)
	return out
}

// ptrCompare fills found and held. noted has the ids of all records that are
// ours, also those of other subnets, by zone and id. frozen has the addresses
// that a subnet without a say still has records for, and the name of that one.
func ptrCompare(s *ptrSubnet, zones []cloudflare.Zone, there ptrThere, noted map[[2]string]bool, frozen map[netip.Addr]string, ttl int) {
	s.found, s.held = nil, 0
	seen := map[string]cloudflare.Zone{}
	for _, z := range zones {
		seen[z.ID] = z
	}
	kept := s.kept()
	inside := func(ip netip.Addr) bool { return kept && s.prefix.Contains(ip) }
	addresses := map[netip.Addr]bool{}
	ours := map[netip.Addr][]*ptrRecord{}
	for _, r := range s.ours {
		addresses[r.address], ours[r.address] = true, append(ours[r.address], r)
	}
	if kept {
		for ip := range s.want {
			addresses[ip] = true
		}
		for ip := range s.misfit {
			addresses[ip] = true
		}
		for _, z := range zones {
			for ip := range there[z.ID] {
				if inside(ip) {
					addresses[ip] = true
				}
			}
		}
	}
	total := 0
	for _, r := range s.ours {
		if r.recordID != "" {
			total++
		}
	}
	var gone []*ptrFinding // records of ours that nobody wants any more
	for _, ip := range slices.SortedFunc(maps.Keys(addresses), netip.Addr.Compare) {
		zone, served := cloudflare.Zone{}, false
		if inside(ip) {
			zone, served = ptrZone(zones, ptrName(ip))
		}
		want := ""
		if inside(ip) {
			want = s.want[ip]
		}
		var mine []cloudflare.Record // in this zone, beside their rows
		var rows []*ptrRecord
		for _, r := range ours[ip] {
			z, visible := seen[r.zoneID]
			at := there[r.zoneID][ip]
			i := slices.IndexFunc(at, func(x cloudflare.Record) bool {
				if r.recordID != "" {
					return x.ID == r.recordID
				}
				// Nobody knows whether it arrived. If so, it looks like this.
				return ptrSame(strings.TrimSuffix(x.Content, "."), r.content) && x.Comment == ptrMark && !noted[[2]string{r.zoneID, x.ID}]
			})
			if i >= 0 && r.recordID == "" {
				r.recordID, r.arrived = at[i].ID, true
				noted[[2]string{r.zoneID, r.recordID}] = true
			}
			switch {
			case !visible && slices.ContainsFunc(zones, func(z cloudflare.Zone) bool { return z.Name == r.zone }):
				r.lost = true // the zone was deleted and set up again
			case !visible:
				// Out of reach, but maybe still there.
				f := &ptrFinding{addr: ip, record: r.id, step: "remove", there: []string{r.content}}
				f.fail("zone_gone", r.zone)
				s.found = append(s.found, f)
			case i < 0:
				r.lost = true // somebody deleted it, or it never arrived. If it is wanted, it is added below
			case s.problem == "overlap":
				f := &ptrFinding{addr: ip, there: ptrNames(at[i : i+1])}
				f.fail("overlap", s.detail)
				s.found = append(s.found, f)
			case !served || r.zoneID != zone.ID || want == "":
				f := &ptrFinding{addr: ip, record: r.id, state: "waiting", step: "remove", there: ptrNames(at[i : i+1])}
				f.do(ptrTodo{kind: "remove", zone: z, record: at[i].ID, ours: r})
				s.found = append(s.found, f)
				if !r.mayGo && !s.ending {
					gone = append(gone, f)
				}
			default:
				// An agreement to delete it was about another time.
				r.wanted, r.mayGo = true, false
				rows, mine = append(rows, r), append(mine, at[i])
			}
		}
		others := slices.DeleteFunc(slices.Clone(there[zone.ID][ip]), func(x cloudflare.Record) bool { return noted[[2]string{zone.ID, x.ID}] })
		if bad, ok := s.misfit[ip]; kept && ok {
			f := &ptrFinding{addr: ip, here: bad.name, there: ptrNames(others)}
			f.fail(bad.reason, "")
			s.found = append(s.found, f)
			continue
		}
		if want == "" {
			if len(others) > 0 && inside(ip) {
				s.found = append(s.found, &ptrFinding{addr: ip, state: "unknown", there: ptrNames(others)})
			}
			continue
		}
		f := &ptrFinding{addr: ip, state: "ok", here: want, there: []string{}}
		s.found = append(s.found, f)
		if !served {
			f.fail("no_zone", "")
			continue
		}
		if who, ok := frozen[ip]; ok && len(rows) == 0 {
			f.fail("overlap", who)
			continue
		}
		equal := func(x cloudflare.Record) bool { return ptrSame(strings.TrimSuffix(x.Content, "."), want) }
		keep := slices.IndexFunc(mine, equal)
		if keep < 0 {
			if i := slices.IndexFunc(others, equal); i >= 0 {
				// It says the same already: from now on it is ours, as it is.
				// One with our mark was made here, and only the note about it is lost.
				f.do(ptrTodo{kind: "take", zone: zone, record: others[i].ID, content: want, marked: others[i].Comment == ptrMark})
				others = slices.Delete(others, i, i+1)
				keep = len(mine) // no other of ours is needed
			}
		} else if rows[keep].made && mine[keep].TTL != ttl {
			f.step = "change"
			f.do(ptrTodo{kind: "change", zone: zone, record: mine[keep].ID, content: want, ours: rows[keep]})
		}
		if keep < 0 && len(mine) > 0 {
			keep, f.step = 0, "change"
			f.there = ptrNames(mine[:1])
			f.do(ptrTodo{kind: "change", zone: zone, record: mine[0].ID, content: want, ours: rows[0]})
		}
		for i, r := range rows {
			if i != keep { // a second one of ours, or the old one beside one that was taken over
				f.step = "change"
				f.do(ptrTodo{kind: "remove", zone: zone, record: mine[i].ID, ours: r})
			}
		}
		if len(others) > 0 {
			f.there = ptrNames(others)
			choice, decided := s.choices[ip]
			decided = decided && slices.Equal(choice.there, f.there)
			switch {
			case !decided:
				f.state, f.step = "conflict", ""
				continue // ours, if there is one, is still put right
			case !choice.take:
				f.state, f.step = "left", ""
				continue
			}
			f.step = "change"
			if keep < 0 {
				f.do(ptrTodo{kind: "change", zone: zone, record: others[0].ID, content: want})
				keep, others = 0, others[1:]
			}
			for _, x := range others {
				f.do(ptrTodo{kind: "clear", zone: zone, record: x.ID})
			}
		}
		if keep < 0 {
			f.step = "add"
			f.do(ptrTodo{kind: "add", zone: zone, content: want})
		}
		if f.step != "" {
			f.state = "waiting"
		}
	}
	for _, f := range s.found {
		f.subnet = s.id
	}
	// Many at once look like a mistake somewhere, and a deletion is an outage.
	if len(gone) > 10 && len(gone)*5 > total {
		s.held = len(gone)
		for _, f := range gone {
			f.reason, f.todo = "held", nil
		}
	}
}

// ptrProblem names the zones that are missing, or else those that nobody asks
// yet.
func ptrProblem(zones []PTRZone) (problem, detail string) {
	for _, bad := range []string{"missing", ""} {
		var names []string
		for _, z := range zones {
			if z.Status == bad || bad == "" && z.Status != "active" {
				names = append(names, z.Name)
			}
		}
		if len(names) > 0 {
			problem = map[string]string{"missing": "no_zone", "": "pending"}[bad]
			if more := len(names) - 8; more > 0 {
				names = append(names[:8], "+"+strconv.Itoa(more))
			}
			return problem, strings.Join(names, ", ")
		}
	}
	return "", ""
}

func ptrList(names []string) string {
	b, _ := json.Marshal(append([]string{}, names...))
	return string(b)
}
