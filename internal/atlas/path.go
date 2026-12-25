package atlas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// Hop is one router on the way. Without an address it did not answer.
type Hop struct {
	N    int      `json:"n"`
	From []Answer `json:"from"`
}

// Answer is an address that answered at a hop, usually the only one.
type Answer struct {
	IP  string  `json:"ip"`
	RTT float64 `json:"rtt,omitempty"` // the shortest, in milliseconds
	// Where is "lan" for an address that the two members have on the VLAN of the
	// run, "exchange" for any other address at the exchange, "target" for the probe
	// the path leads to, and empty for the rest of the Internet.
	Where string `json:"where,omitempty"`
	Name  string `json:"name,omitempty"` // whose address it is
	VLAN  string `json:"vlan,omitempty"` // where the exchange gave it out
}

// What a path says about the exchange.
const (
	LAN      = "lan"      // over the VLAN of the run, from one of the two to the other
	Exchange = "exchange" // over the exchange, but not directly between the two
	Outside  = "outside"  // no address of the exchange on the way
	Silent   = "silent"   // no router answered
)

// Trace is what a probe reported.
type Trace struct {
	To   string // the address the path leads to
	Hops []Hop
	Said string // an error of the probe, if any
}

// ErrNoResult says that the probe has reported nothing.
var ErrNoResult = errors.New("the probe has reported nothing")

func plain(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return a.Unmap().WithZone("").String()
}

// Parse reads the results of a traceroute. RIPE gives one entry for each probe, and
// only one was asked. Should it have reported more than once, the longest path counts.
func Parse(raw []byte) (t Trace, err error) {
	var all []struct {
		To     string `json:"dst_addr"`
		Result []struct {
			Hop    int
			Error  string
			Result []struct {
				From string
				RTT  json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		return t, fmt.Errorf("read the results: %w", err)
	}
	if len(all) == 0 {
		return t, ErrNoResult
	}
	best := all[0]
	for _, x := range all[1:] {
		if len(x.Result) > len(best.Result) {
			best = x
		}
	}
	t.To, t.Hops = plain(best.To), []Hop{}
	for i, x := range best.Result {
		if x.Error != "" && t.Said == "" {
			t.Said = x.Error
		}
		if x.Hop == 0 && x.Error != "" {
			continue // about the whole measurement
		}
		h := Hop{N: x.Hop, From: []Answer{}}
		if h.N == 0 {
			h.N = i + 1
		}
		at := map[string]int{}
		for _, r := range x.Result {
			ip := plain(r.From)
			if ip == "" {
				continue
			}
			var rtt float64
			_ = json.Unmarshal(r.RTT, &rtt) // late answers have none
			n, ok := at[ip]
			if !ok {
				n, at[ip] = len(h.From), len(h.From)
				h.From = append(h.From, Answer{IP: ip, RTT: rtt})
			} else if rtt > 0 && (h.From[n].RTT == 0 || rtt < h.From[n].RTT) {
				h.From[n].RTT = rtt
			}
		}
		t.Hops = append(t.Hops, h)
	}
	return t, nil
}

// Book knows the addresses of the exchange as they are now, seen from one VLAN.
type Book struct {
	vlan    int64
	holders map[string]holder
	subnets []subnet
}
type holder struct {
	member, vlan   int64 // member is 0 for a route server or another router
	name, vlanName string
	on             bool // the protocol is enabled on the port
}
type subnet struct {
	prefix netip.Prefix
	vlan   string
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Open reads the addresses of a protocol, those of routers as well. Private VLANs are no peering LANs and
// stay out, so no path names who is on them.
func Open(ctx context.Context, q queryer, vlan int64, family int) (*Book, error) {
	b := &Book{vlan: vlan, holders: map[string]holder{}}
	f := fmt.Sprintf("pv.ipv%d", family)
	rs, err := q.QueryContext(ctx, `SELECT * FROM (SELECT r.peering_ip, 0, r.name, v.id AS vlan, v.name, 0 FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE v.private = 0 AND r.family = ?2
		UNION ALL SELECT i.address, m.id, m.display_name, v.id, v.name, `+f+`_enabled FROM port_vlans pv JOIN ip_addresses i ON i.id = `+f+`_id JOIN vlans v ON v.id = pv.vlan_id
		JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE v.private = 0) ORDER BY vlan = ?1`, vlan, family) // this VLAN last, so that it wins where two use the same addresses
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var ip string
		var h holder
		if err := rs.Scan(&ip, &h.member, &h.name, &h.vlan, &h.vlanName, &h.on); err != nil {
			return nil, err
		}
		b.holders[plain(ip)] = h
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	lans, err := q.QueryContext(ctx, `SELECT s.prefix, v.name FROM subnets s JOIN vlans v ON v.id = s.vlan_id WHERE v.private = 0 AND s.family = ? ORDER BY v.id = ? DESC, v.id`, family, vlan)
	if err != nil {
		return nil, err
	}
	defer lans.Close()
	for lans.Next() {
		var prefix string
		var n subnet
		if err := lans.Scan(&prefix, &n.vlan); err != nil {
			return nil, err
		}
		if n.prefix, err = netip.ParsePrefix(prefix); err == nil {
			b.subnets = append(b.subnets, n)
		}
	}
	return b, lans.Err()
}

// Judge names the known addresses on a path from one member to another and says
// whether it crosses the exchange. Routers may answer with the address on either
// side, so those of both members count, unless somebody else at the exchange is on
// the way as well. That the probe answers says nothing about routers that did not.
func (b *Book) Judge(hops []Hop, source, target int64, probe, targetName string) (verdict string) {
	verdict = Silent
	gap, others := false, false
	for i := range hops {
		gap = gap || len(hops[i].From) == 0
		for j := range hops[i].From {
			a := &hops[i].From[j]
			h, known := b.holders[a.IP]
			switch {
			case known:
				a.Where, a.Name, a.VLAN = Exchange, h.name, h.vlanName
				if h.on && h.vlan == b.vlan && (h.member == source || h.member == target) {
					a.Where = LAN
				}
				others = others || h.member != source && h.member != target
			case b.lanOf(a.IP) != "":
				a.Where, a.VLAN = Exchange, b.lanOf(a.IP)
			case a.IP == probe:
				a.Where, a.Name = "target", targetName
			}
			switch {
			case a.Where == LAN:
				verdict = LAN
			case a.Where == Exchange && verdict != LAN:
				verdict = Exchange
			case verdict == Silent && (a.Where != "target" || !gap):
				verdict = Outside
			}
		}
	}
	if verdict == LAN && others {
		return Exchange
	}
	return verdict
}

func (b *Book) lanOf(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	for _, n := range b.subnets {
		if n.prefix.Contains(a) {
			return n.vlan
		}
	}
	return ""
}
