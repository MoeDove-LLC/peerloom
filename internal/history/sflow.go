package history

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"

	"peerloom/internal/legacy"
	"peerloom/internal/traffic"
)

// The collector of the older system kept three kinds of files for each IP
// version, one with bytes and one with packets: what a port VLAN sent and
// received, what went through all VLANs with a tag, and what one port VLAN
// received from and sent to another.
var sampledFiles = regexp.MustCompile(`^ipv(4|6)/(bytes|pkts)/(?:` +
	`individual/individual\.ipv[46]\.(?:bytes|pkts)\.src-(?P<port>\d+)|` +
	`aggregate/aggregate\.ipv[46]\.(?:bytes|pkts)\.vlan(?P<tag>\d+)|` +
	`p2p/src-\d+/p2p\.ipv[46]\.(?:bytes|pkts)\.src-(?P<src>\d+)\.dst-(?P<dst>\d+))$`)

type (
	one struct { // a port VLAN or a tag
		family int
		number int64
	}
	pair struct {
		family   int
		src, dst int64
	}
	couple struct {
		family        int
		member, other int64
	}
)

const (
	received = "traffic_in"
	sent     = "traffic_out"
)

func (r *run) sflow(dir string) error {
	t, err := openTree(dir)
	if err != nil {
		return err
	}
	defer t.close()
	names, err := t.files(r.ctx)
	if err != nil {
		return err
	}
	ports, tags, pairs := map[one]sources{}, map[one]sources{}, map[pair]sources{}
	for _, name := range names {
		m := sampledFiles.FindStringSubmatch(endings.bare(name))
		if m == nil {
			r.rep.leave("is none of the files that the older system made from samples", name)
			continue
		}
		family, category := int(m[1][0]-'0'), traffic.Bits
		if m[2] == "pkts" {
			category = traffic.Packets
		}
		number := func(group string) int64 {
			n, _ := strconv.ParseInt(m[sampledFiles.SubexpIndex(group)], 10, 64)
			return n
		}
		if port := number("port"); port > 0 {
			put(ports, one{family, port}, category, name)
		} else if tag := number("tag"); tag > 0 {
			put(tags, one{family, tag}, category, name)
		} else {
			put(pairs, pair{family, number("src"), number("dst")}, category, name)
		}
	}
	if len(ports)+len(tags)+len(pairs) == 0 {
		return fmt.Errorf("there are no files made from samples in %s. Name the directory that has ipv4 and ipv6 in it. The older system calls it GRAPHER_BACKEND_SFLOW_ROOT", dir)
	}
	r.rep.read("sFlow", dir, len(names))
	for _, base := range []traffic.Kind{traffic.PortVLAN, traffic.VLAN, traffic.Member} {
		for _, family := range []int{4, 6} {
			kind := base.InFamily(family)
			if r.living[kind], err = traffic.ResolveAll(r.ctx, r.Main, kind); err != nil {
				return err
			}
		}
	}
	h, err := r.holders()
	if err != nil {
		return err
	}
	if err := r.sampledPorts(t, ports, h); err != nil {
		return err
	}
	if err := r.sampledTags(t, tags, h); err != nil {
		return err
	}
	return r.sampledPairs(t, pairs, h)
}

func put[K comparable](into map[K]sources, k K, c traffic.Category, name string) {
	if into[k] == nil {
		into[k] = sources{}
	}
	into[k][c] = append(into[k][c], name)
}

// holders is who had each port VLAN when it came over, who has it now, and what
// the VLANs are.
type holders struct {
	then, now map[int64][2]int64 // member and VLAN
	tags      map[int64][]int64  // VLANs by tag
	open      map[int64]bool     // VLANs that are not private
}

func (r *run) holders() (h holders, err error) {
	h = holders{now: map[int64][2]int64{}, tags: map[int64][]int64{}, open: map[int64]bool{}}
	if h.then, err = legacy.Holders(r.ctx, r.Main); err != nil {
		return h, err
	}
	if err := r.each(`SELECT v.id, p.member_id, v.vlan_id, 0 FROM port_vlans v JOIN ports p ON p.id = v.port_id`, func(id, member, vlan, _ int64) {
		h.now[id] = [2]int64{member, vlan}
	}); err != nil {
		return h, err
	}
	return h, r.each(`SELECT id, tag, private, 0 FROM vlans`, func(id, tag, private, _ int64) {
		if id <= r.numbers["vlans"] {
			h.tags[tag] = append(h.tags[tag], id)
		}
		h.open[id] = private == 0
	})
}

func order[V any](m map[one]V) []one {
	return slices.SortedFunc(maps.Keys(m), func(a, b one) int { return cmp.Or(cmp.Compare(a.number, b.number), cmp.Compare(a.family, b.family)) })
}

// sampledPorts stores the series of port VLANs, and those of members, which are
// made from them.
func (r *run) sampledPorts(t *tree, found map[one]sources, h holders) error {
	parts, files := map[one][]map[int64][]traffic.Past{}, map[one]int{}
	since := map[one]int64{}
	for _, k := range order(found) {
		all := found[k]
		then, came := h.then[k.number]
		s, here := r.living[traffic.PortVLAN.InFamily(k.family)][k.number]
		if !came || !here {
			r.rep.leaveAll(isGone, all.common(), all.count())
			continue
		}
		if h.now[k.number] != then {
			r.rep.leaveAll(isOthers, all.common(), all.count())
			continue
		}
		m, err := r.load(t, all, received, sent)
		if err != nil {
			return err
		}
		if len(m) == 0 {
			continue
		}
		if err := r.add("VLANs of ports, by IP version", s, all.count(), m, nil); err != nil {
			return err
		}
		member := one{k.family, then[0]}
		from, _ := m.known()
		if len(parts[member]) == 0 || from < since[member] {
			since[member] = from
		}
		parts[member], files[member] = append(parts[member], m.periods(always)), files[member]+all.count()
	}
	for _, k := range order(parts) {
		s, ok := r.living[traffic.Member.InFamily(k.family)][k.number]
		if !ok {
			continue
		}
		n, err := r.Store.AddPast(r.ctx, s, traffic.SumPast(parts[k]), r.Now, r.Dry)
		if err != nil {
			return err
		}
		r.rep.count("members, by IP version", files[k], n, since[k])
	}
	return nil
}

func (r *run) sampledTags(t *tree, found map[one]sources, h holders) error {
	for _, k := range order(found) {
		all := found[k]
		vlans := h.tags[k.number]
		if len(vlans) != 1 {
			why := isGone
			if len(vlans) > 1 {
				why = "holds several VLANs with the same tag together, which cannot be taken apart"
			}
			r.rep.leaveAll(why, all.common(), all.count())
			continue
		}
		m, err := r.load(t, all, received, sent)
		if err != nil {
			return err
		}
		if err := r.add("VLANs, by IP version", r.living[traffic.VLAN.InFamily(k.family)][vlans[0]], all.count(), m, nil); err != nil {
			return err
		}
	}
	return nil
}

// sampledPairs stores what members exchanged with each other, by the day.
// Shorter periods stay behind: they would count as samples that arrived here.
func (r *run) sampledPairs(t *tree, found map[pair]sources, h holders) error {
	members := map[couple][]pair{}
	for p, all := range found {
		from, a := h.then[p.src]
		to, b := h.then[p.dst]
		switch {
		case !a || !b || r.living[traffic.Member4][from[0]].Ref == 0 || r.living[traffic.Member4][to[0]].Ref == 0:
			r.rep.leaveAll(isGone, all.common(), all.count())
		case p.src > p.dst && found[pair{p.family, p.dst, p.src}] != nil:
			// The same traffic, seen from the other side.
			r.rep.leaveAll("says the same as the file of the other side", all.common(), all.count())
		case from[0] == to[0]:
			r.rep.leaveAll("is about two ports of the same member", all.common(), all.count())
		default:
			k := couple{p.family, from[0], to[0]}
			if k.member > k.other {
				k.member, k.other = k.other, k.member
			}
			members[k] = append(members[k], p)
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(members), func(a, b couple) int {
		return cmp.Or(cmp.Compare(a.member, b.member), cmp.Compare(a.other, b.other), cmp.Compare(a.family, b.family))
	}) {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		type day struct {
			end     int64
			private bool
		}
		days, files := map[day]*traffic.PastPair{}, 0
		packets := map[day]int{}
		for _, p := range members[k] {
			m, err := r.load(t, found[p], received, sent)
			if err != nil {
				return err
			}
			files += found[p].count()
			// A VLAN that is gone may have been private.
			private := !h.open[h.then[p.src][1]]
			// The file is seen from its source: in is what that received.
			back, there := 1, 0
			if h.then[p.src][0] != k.member {
				back, there = 0, 1
			}
			for category, all := range m {
				for end, c := range fit(all[0], traffic.FlowDays.Seconds) {
					at := day{end, private}
					d := days[at]
					if d == nil {
						d = &traffic.PastPair{End: end, Private: private}
						days[at] = d
					}
					sum, top := &d.Bytes, &d.TopBytes
					if category == traffic.Packets {
						sum, top = &d.Packets, &d.TopPackets
						packets[at]++
					}
					sum[back], sum[there] = sum[back]+whole(c.in), sum[there]+whole(c.out)
					// Several VLANs need not have been busiest at the same moment, so
					// this is a value that certainly occurred.
					top[back], top[there] = max(top[back], whole(c.maxIn*slot)), max(top[there], whole(c.maxOut*slot))
				}
			}
		}
		rows, since := []traffic.PastPair{}, int64(math.MaxInt64)
		for at, d := range days {
			if packets[at] == 0 {
				d.Packets = [2]int64{-1, -1}
			}
			if d.Bytes[0]+d.Bytes[1] > 0 {
				since = min(since, at.end-traffic.FlowDays.Seconds)
				rows = append(rows, *d)
			}
		}
		if len(rows) == 0 {
			continue
		}
		slices.SortFunc(rows, func(a, b traffic.PastPair) int { return cmp.Compare(a.End, b.End) })
		kind := traffic.Member.InFamily(k.family)
		n, err := r.Store.AddPastPairs(r.ctx, r.living[kind][k.member], r.living[kind][k.other], rows, r.Now, r.Dry)
		if err != nil {
			return err
		}
		r.rep.count("days between two members", files, n, since)
	}
	if len(members) > 0 {
		r.rep.Notes = append(r.rep.Notes, "What two members exchanged comes over by the day. The graphs of a pair in shorter periods, and by VLAN, begin with the samples that arrive here.")
	}
	return nil
}

// whole is an amount as it is stored. Nothing is known about NaN.
func whole(v float64) int64 {
	if !(v < 1<<62) {
		return 0
	}
	return int64(math.Round(v))
}
