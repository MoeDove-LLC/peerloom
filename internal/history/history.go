// Package history brings over what the older system had measured: the files of
// MRTG and those of its collector of sFlow samples. They name records by their
// numbers, which import-legacy kept.
package history

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"peerloom/internal/legacy"
	"peerloom/internal/rrd"
	"peerloom/internal/traffic"
)

type Options struct {
	Main  traffic.Queryer // the records
	Store *traffic.Store
	MRTG  string // directory with the files of MRTG
	Sflow string // directory with those made from samples
	Dry   bool
	Now   time.Time
}

type run struct {
	Options
	ctx      context.Context
	rep      *Report
	numbers  map[string]int64 // highest number that came over, by table
	living   map[traffic.Kind]map[int64]traffic.Subject
	owner    map[traffic.Kind]map[int64]int64 // the member that has a port or link now
	only     map[int64]int64                  // the link of each port that has a single one
	coreEnds map[[2]int64]string              // sides of the core links, by core link bundle and link
}

// Run reads the directories and adds what lies before the first value that was
// measured here. Each series is stored on its own and in a moment, so the server
// can go on working, and a run that was broken off can be repeated.
func Run(ctx context.Context, o Options) (*Report, error) {
	r := &run{Options: o, ctx: ctx, rep: &Report{Dry: o.Dry}, living: map[traffic.Kind]map[int64]traffic.Subject{}, owner: map[traffic.Kind]map[int64]int64{}, only: map[int64]int64{}, coreEnds: map[[2]int64]string{}}
	if r.Now.IsZero() {
		r.Now = time.Now()
	}
	var err error
	if r.numbers, err = legacy.Numbers(ctx, o.Main); err != nil {
		return nil, err
	}
	if r.numbers == nil {
		return nil, errors.New("this database was not filled by import-legacy, or by a version of Peerloom that did not note the numbers of the older system. The files name members and ports by those numbers, so nobody knows whose they are here. Only an import into a new data directory with this version helps")
	}
	if err := r.records(); err != nil {
		return nil, err
	}
	if o.MRTG != "" {
		if err := r.mrtg(o.MRTG); err != nil {
			return r.rep, err
		}
	}
	if o.Sflow != "" {
		if err := r.sflow(o.Sflow); err != nil {
			return r.rep, err
		}
	}
	return r.rep, nil
}

// records reads who has what now.
func (r *run) records() error {
	for _, kind := range []traffic.Kind{traffic.Infrastructure, traffic.Facility, traffic.Switch, traffic.Member, traffic.MemberPort, traffic.Link, traffic.CoreA, traffic.CoreB} {
		all, err := traffic.ResolveAll(r.ctx, r.Main, kind)
		if err != nil {
			return err
		}
		r.living[kind] = all
	}
	r.living[traffic.Exchange] = map[int64]traffic.Subject{1: {Kind: traffic.Exchange, Ref: 1}}
	r.owner[traffic.MemberPort], r.owner[traffic.Link] = map[int64]int64{}, map[int64]int64{}
	links := map[int64]int{}
	if err := r.each(`SELECT p.id, p.member_id, coalesce(l.id, 0), 0 FROM ports p LEFT JOIN port_links l ON l.port_id = p.id`, func(port, member, link, _ int64) {
		r.owner[traffic.MemberPort][port] = member
		if link != 0 {
			r.owner[traffic.Link][link] = member
			r.only[port] = link
			links[port]++
		}
	}); err != nil {
		return err
	}
	for port, n := range links {
		if n > 1 {
			delete(r.only, port)
		}
	}
	return r.each(`SELECT bundle_id, link_a_id, link_b_id, 0 FROM core_links`, func(bundle, a, b, _ int64) {
		r.coreEnds[[2]int64{bundle, a}], r.coreEnds[[2]int64{bundle, b}] = "a", "b"
	})
}

func (r *run) each(query string, fn func(a, b, c, d int64)) error {
	rs, err := r.Main.QueryContext(r.ctx, query)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var v [4]int64
		if err := rs.Scan(&v[0], &v[1], &v[2], &v[3]); err != nil {
			return err
		}
		fn(v[0], v[1], v[2], v[3])
	}
	return rs.Err()
}

// tables hold the numbers of each kind.
var tables = map[traffic.Kind]string{traffic.Infrastructure: "infrastructures", traffic.Facility: "facilities", traffic.Switch: "switches", traffic.Member: "members", traffic.MemberPort: "ports", traffic.Link: "port_links",
	traffic.CoreA: "core_bundles", traffic.CoreB: "core_bundles"}

const (
	isGone   = "names a record that is gone"
	isOthers = "is about a port that belonged to another member then. Nobody gets it, because its present holder must not see it"
)

// subject finds whose series a file is, or says why nobody gets it. member is
// whose port it was, 0 for what belongs to nobody.
func (r *run) subject(kind traffic.Kind, id, member int64) (traffic.Subject, string) {
	s, ok := r.living[kind][id]
	// A record that was deleted in the older system may have left its number to
	// one that was made here.
	if table := tables[kind]; !ok || table != "" && id > r.numbers[table] {
		return s, isGone
	}
	if owner, held := r.owner[kind]; held && owner[id] != member {
		return s, isOthers
	}
	return s, ""
}

// tree is a directory of the older system. Nothing outside it is read, whatever
// links are in there.
type tree struct {
	root *os.Root
	name string
}

func openTree(dir string) (*tree, error) {
	root, err := os.OpenRoot(dir)
	return &tree{root, dir}, err
}

func (t *tree) close() { t.root.Close() }

// files lists what could hold measurements. A directory that cannot be read is
// an error, or a part of the history would be missing without a word.
func (t *tree) files(ctx context.Context) (names []string, err error) {
	err = fs.WalkDir(t.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		if ends := endings.index(name); !d.IsDir() && ends >= 0 {
			names = append(names, name)
		}
		return ctx.Err()
	})
	return names, err
}

// endings of files with measurements, in the order in which files of the same
// name are believed. MRTG keeps a log file where it has no database, and stops
// writing it when it gets one.
type ends []string

var endings = ends{".rrd", ".rrd.xml", ".xml", ".log"}

func (e ends) index(name string) int {
	return slices.IndexFunc(e, func(s string) bool { return strings.HasSuffix(name, s) })
}

// bare cuts the ending off.
func (e ends) bare(name string) string { return strings.TrimSuffix(name, e[e.index(name)]) }

const largest = 64 << 20 // bytes; real files stay below one million

// read returns the values of one file. in and out are the names of its sources.
func (t *tree) read(name, in, out string) (layers []rrd.Layer, isLog bool, err error) {
	f, err := t.root.Open(name)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", t.name, err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, largest+1))
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", path.Join(t.name, name), err)
	}
	if len(b) > largest {
		return nil, false, unreadable{errors.New("the file is too large")}
	}
	if strings.HasSuffix(name, ".log") {
		l, err := rrd.ParseLog(b)
		if err != nil {
			return nil, true, unreadable{err}
		}
		return []rrd.Layer{l}, true, nil
	}
	file, err := rrd.Parse(b)
	if err == nil {
		layers, err = file.Layers(in, out)
	}
	if err != nil {
		return nil, false, unreadable{err}
	}
	return layers, false, nil
}

// unreadable is trouble with what is in a file, not with reading it.
type unreadable struct{ error }

func (u unreadable) reason() string {
	if errors.Is(u.error, rrd.ErrForeign) {
		return u.Error() + `. If it is complete, run "rrdtool dump FILE.rrd > FILE.xml" on the computer that wrote it, copy the result beside the file, and run this command again`
	}
	return "cannot be used: " + u.Error()
}

// sources are the files of one series by what they count.
type sources map[traffic.Category][]string

func (s sources) count() (n int) {
	for _, names := range s {
		n += len(names)
	}
	return n
}

// common is what the names have in common, which is all but what they count.
func (s sources) common() string {
	var all []string
	for _, names := range s {
		all = append(all, names...)
	}
	slices.Sort(all)
	first, last, n := all[0], all[len(all)-1], 0
	for n < min(len(first), len(last)) && first[n] == last[n] {
		n++
	}
	if n < strings.LastIndexByte(first, '/') || len(all) == 1 {
		return first // they lie in different directories
	}
	return first[:n] + "*"
}

// load reads the files of a series. The names stand in the order in which the
// files are believed.
func (r *run) load(t *tree, all sources, in, out string) (measures, error) {
	m := measures{}
	logs := map[traffic.Category][]rrd.Layer{}
	read := 0
	for category, names := range all {
		slices.SortFunc(names, func(a, b string) int { return cmp.Compare(endings.index(a), endings.index(b)) })
		failed := map[string]string{}
		got := map[string]bool{}
		for _, name := range names {
			layers, isLog, err := t.read(name, in, out)
			if bad := (unreadable{}); errors.As(err, &bad) {
				failed[name] = bad.reason()
				continue
			}
			if err != nil {
				return nil, err
			}
			read++
			if isLog {
				logs[category] = append(logs[category], layers...)
				continue
			}
			got[endings.bare(name)] = true
			if len(layers) > 0 {
				m[category] = append(m[category], layers)
			}
		}
		for name, why := range failed {
			// A dump beside the file makes up for it.
			if strings.HasSuffix(name, ".rrd") && got[endings.bare(name)] {
				continue
			}
			r.rep.leave(why, name)
		}
	}
	// MRTG writes zeros for the time before a port was measured. Counters such as
	// errors can be zero for years, so all files of the port decide together.
	began := int64(math.MaxInt64)
	for _, layers := range logs {
		for _, l := range layers {
			if at := l.Began(); at > 0 {
				began = min(began, at)
			}
		}
	}
	for category, layers := range logs {
		for _, l := range layers {
			l.Spans = slices.DeleteFunc(l.Spans, func(s rrd.Span) bool { return s.Start < began })
			if len(l.Spans) > 0 {
				m[category] = append(m[category], []rrd.Layer{l})
			}
		}
	}
	if read > 0 && len(m) == 0 {
		r.rep.leaveAll("holds no values", all.common(), read)
	}
	return m, nil
}

func always(_, _ int64) bool { return true }

// add stores one series and counts it.
func (r *run) add(what string, s traffic.Subject, files int, m measures, more measures) error {
	if len(m) == 0 && len(more) == 0 {
		return nil
	}
	past := m.periods(always)
	from, to := m.known()
	for step, rows := range more.periods(func(start, end int64) bool { return end <= from || start >= to }) {
		past[step] = append(past[step], rows...)
	}
	n, err := r.Store.AddPast(r.ctx, s, past, r.Now, r.Dry)
	if err != nil {
		return err
	}
	first, _ := more.known()
	r.rep.count(what, files, n, min(from, first))
	return nil
}
