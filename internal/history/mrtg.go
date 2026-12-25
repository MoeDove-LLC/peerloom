package history

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/traffic"
)

type graphKind struct {
	kind  traffic.Kind
	what  string
	names *regexp.Regexp
}

// graphs are the files of MRTG by the names the older system gave them, below
// the directory it wrote into. The last group is always what a file counts.
var graphs = []graphKind{
	{traffic.Exchange, "the exchange", regexp.MustCompile(`^ixp/ixp0*(?P<id>1)-` + counts)},
	{traffic.Infrastructure, "infrastructures", regexp.MustCompile(`^infras/(\d+)/ixp0*1-infra(?P<id>\d+)-` + counts)},
	{traffic.Facility, "facilities", regexp.MustCompile(`^locations/\d+/location-aggregate-(?P<id>\d+)-` + counts)},
	{traffic.Switch, "switches", regexp.MustCompile(`^switches/\d+/switch-aggregate-(?P<id>\d+)-` + counts)},
	{traffic.Member, "members", regexp.MustCompile(`^members/[0-9a-f]/(?P<member>\d+)/aggregate-(?P<id>\d+)-` + counts)},
	{traffic.MemberPort, "ports", regexp.MustCompile(`^members/[0-9a-f]/(?P<member>\d+)/lags/vi(?P<id>\d+)-` + counts)},
	{traffic.Link, "links of ports", regexp.MustCompile(`^members/[0-9a-f]/(?P<member>\d+)/ints/pi(?P<id>\d+)-` + counts)},
	{coreEnd, "ends of core links", regexp.MustCompile(`^corebundles/(?P<member>\d+)/ints/cl(?P<id>\d+)-side(?P<side>[ab])-` + counts)},
	{traffic.CoreA, "core links", regexp.MustCompile(`^corebundles/\d+/cb-aggregate-(?P<id>\d+)-side(?P<side>[ab])-` + counts)},
}

const (
	counts  = `(?P<counts>bits|pkts|errs|discs|bcasts)$`
	coreEnd = traffic.Kind("core-end") // stands for traffic.CoreEnd
)

var counted = map[string]traffic.Category{"bits": traffic.Bits, "pkts": traffic.Packets, "errs": traffic.Errors, "discs": traffic.Discards, "bcasts": traffic.Broadcasts}

// graph is one thing that was measured, whose files differ in what they count.
type graph struct {
	place      int // in graphs
	id, member int64
	side       string
}

func (r *run) mrtg(dir string) error {
	t, err := openTree(dir)
	if err != nil {
		return err
	}
	defer t.close()
	names, err := t.files(r.ctx)
	if err != nil {
		return err
	}
	found := map[graph]sources{}
	for _, name := range names {
		g, category, ok := recognise(endings.bare(name))
		switch {
		case ok:
			if found[g] == nil {
				found[g] = sources{}
			}
			found[g][category] = append(found[g][category], name)
		case strings.HasPrefix(name, "trunks/"):
			r.rep.leave("is the graph of a trunk, which somebody had set up by hand. There are no such graphs here", name)
		default:
			r.rep.leave("is none of the files that the older system had MRTG write", name)
		}
	}
	if len(found) == 0 {
		return fmt.Errorf("there are no files of MRTG in %s. Name the directory that has ixp, infras and members in it. The older system calls it GRAPHER_BACKEND_MRTG_LOGDIR", dir)
	}
	r.rep.read("MRTG", dir, len(names))
	// The same port or link by the member it belonged to.
	same := func(kind traffic.Kind, id, member int64) (graph, bool) {
		g := graph{place: slices.IndexFunc(graphs, func(k graphKind) bool { return k.kind == kind }), id: id, member: member}
		return g, found[g] != nil
	}
	single := map[int64]int64{} // port by its only link
	for port, link := range r.only {
		single[link] = port
	}
	for _, g := range slices.SortedFunc(maps.Keys(found), func(a, b graph) int {
		return cmp.Or(cmp.Compare(a.place, b.place), cmp.Compare(a.id, b.id), cmp.Compare(a.side, b.side), cmp.Compare(a.member, b.member))
	}) {
		what, files := graphs[g.place].what, found[g].count()
		s, why := r.graphSubject(g)
		if why != "" {
			r.rep.leaveAll(why, found[g].common(), files)
			continue
		}
		kind := graphs[g.place].kind
		port, alone := single[g.id]
		if _, ok := same(traffic.Link, r.only[g.id], g.member); ok && kind == traffic.MemberPort {
			continue // goes together with that of its link, below
		}
		m, err := r.load(t, found[g], "ds0", "ds1")
		if err != nil {
			return err
		}
		if err := r.add(what, s, files, m, nil); err != nil {
			return err
		}
		if kind != traffic.Link || !alone {
			continue
		}
		// A port with a single link had no graph of its own; that of the link was
		// shown. If it was a LAG for some time, it has one for that time.
		whole, why := r.subject(traffic.MemberPort, port, g.member)
		if why != "" {
			continue
		}
		var lag measures
		if of, ok := same(traffic.MemberPort, port, g.member); ok {
			if lag, err = r.load(t, found[of], "ds0", "ds1"); err != nil {
				return err
			}
			files += found[of].count()
		}
		if err := r.add("ports", whole, files, lag, m); err != nil {
			return err
		}
	}
	return nil
}

func recognise(name string) (g graph, category traffic.Category, ok bool) {
	for i, kind := range graphs {
		m := kind.names.FindStringSubmatch(strings.ToLower(name))
		if m == nil {
			continue
		}
		g.place = i
		for n, group := range kind.names.SubexpNames() {
			switch group {
			case "id":
				g.id, _ = strconv.ParseInt(m[n], 10, 64)
			case "member":
				g.member, _ = strconv.ParseInt(m[n], 10, 64)
			case "side":
				g.side = m[n]
			case "counts":
				category = counted[m[n]]
			}
		}
		return g, category, g.id > 0
	}
	return g, 0, false
}

func (r *run) graphSubject(g graph) (traffic.Subject, string) {
	switch kind := graphs[g.place].kind; kind {
	case coreEnd:
		// In the name of such a file, the number of the core link stands where
		// that of a member does elsewhere.
		if r.coreEnds[[2]int64{g.member, g.id}] != g.side || g.member > r.numbers["core_bundles"] || g.id > r.numbers["port_links"] {
			return traffic.Subject{}, isGone
		}
		return traffic.CoreEnd(g.id), ""
	case traffic.CoreA:
		return r.subject(traffic.Kind("core-"+g.side), g.id, 0)
	default:
		return r.subject(kind, g.id, g.member)
	}
}
