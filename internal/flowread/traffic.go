package flowread

import (
	"crypto/rand"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Row is the traffic of one five-minute period from one MAC address to another,
// as one interface of a switch saw it. The keys belong to the server's interface.
type Row struct {
	Agent   string `json:"agent"`
	Port    uint32 `json:"port"` // interface number where the frames came in
	VLAN    int    `json:"vlan"`
	Src     string `json:"src"`
	Dst     string `json:"dst"`
	Proto   int    `json:"proto"`
	Bytes   int64  `json:"bytes"`
	Packets int64  `json:"packets"`
	Samples int64  `json:"samples"`
}

// Portion is one call. Run, end and portion name it, so that the server counts
// it once however often it is sent.
type Portion struct {
	Run     string   `json:"run"`
	End     string   `json:"end"`
	Portion int      `json:"portion"`
	Last    bool     `json:"last"`   // of this period
	Agents  []string `json:"agents"` // switches heard in the period, in the first portion
	Lost    int64    `json:"lost"`   // samples dropped since the call before, because there was no room for them
	Rows    []Row    `json:"rows"`

	samples int64
	end     time.Time
	tried   bool
}

const (
	period      = 5 * time.Minute
	portionRows = 2000 // in one call; the server takes 5000
	fieldPort   = 2
	fieldSrcMAC = 4
	fieldDstMAC = 5
	fieldSize   = 17
	fieldRate   = 19
)

// room is how many rows are kept altogether, those that wait for the server
// included. They take about 150 bytes each. It is enough for an hour of 20,000
// pairs with traffic both ways.
var room = 500_000

// tooLate is when the server no longer takes a period.
const tooLate = 24 * time.Hour

// flow is what rows are added up by.
type flow struct {
	agent    netip.Addr
	port     uint32
	vlan     uint16
	v6       bool
	src, dst [6]byte
}

type load struct{ bytes, packets, samples int64 }

func parseMAC(s string) (m [6]byte, ok bool) {
	if len(s) != 12 {
		return m, false
	}
	n, err := strconv.ParseUint(s, 16, 48)
	for i := range m {
		m[i] = byte(n >> (40 - 8*i))
	}
	return m, err == nil
}

// parseFlow returns the traffic that a line stands for: IPv4 and IPv6 only, the
// size of the packet times the frames that were not sampled.
func parseFlow(f []string) (k flow, l load, ok bool) {
	if len(f) <= fieldRate || f[fieldKind] != "FLOW" {
		return k, l, false
	}
	switch strings.ToLower(f[fieldEtherType]) {
	case "0x0800":
	case "0x86dd":
		k.v6 = true
	default:
		return k, l, false
	}
	var ok1, ok2 bool
	k.src, ok1 = parseMAC(f[fieldSrcMAC])
	k.dst, ok2 = parseMAC(f[fieldDstMAC])
	size, err1 := strconv.ParseInt(f[fieldSize], 10, 32)
	rate, err2 := strconv.ParseInt(strings.TrimSpace(f[fieldRate]), 10, 32)
	agent, err3 := netip.ParseAddr(f[fieldAgent])
	if !ok1 || !ok2 || err1 != nil || err2 != nil || err3 != nil || size <= 0 || rate <= 0 {
		return k, l, false
	}
	k.agent = agent.Unmap()
	if n, err := strconv.ParseUint(f[fieldPort], 10, 32); err == nil {
		k.port = uint32(n)
	}
	if n, err := strconv.ParseUint(f[fieldVLAN], 10, 16); err == nil && n < 4095 {
		k.vlan = uint16(n)
	}
	return k, load{size * rate, rate, 1}, true
}

// tally adds up the period that is going on and holds the ones that wait to be
// sent.
type tally struct {
	run    string
	end    time.Time // of the period going on
	part   int       // portions cut so far; never starts again, as a clock that is put back brings a period twice
	now    map[flow]*load
	heard  map[netip.Addr]bool // switches in this period, also those without traffic
	ready  []*Portion
	rows   int   // in ready
	missed int64 // samples dropped and not reported yet
	total  int64 // samples dropped at all
}

func newTally() *tally {
	return &tally{run: strings.ToLower(rand.Text()), now: map[flow]*load{}, heard: map[netip.Addr]bool{}}
}

// at moves on to the period that a moment lies in.
func (t *tally) at(now time.Time) {
	end := now.UTC().Truncate(period).Add(period)
	if !end.Equal(t.end) {
		t.cut()
		t.end = end
	}
}

func (t *tally) add(k flow, l load) {
	if x := t.now[k]; x != nil {
		x.bytes, x.packets, x.samples = x.bytes+l.bytes, x.packets+l.packets, x.samples+l.samples
		return
	}
	if t.rows+len(t.now) >= room && !t.drop() {
		t.missed, t.total = t.missed+l.samples, t.total+l.samples
		return
	}
	t.now[k] = &l
}

// drop gives up the oldest portion that waits, but not the first one: that may
// be on its way.
func (t *tally) drop() bool {
	if len(t.ready) < 2 {
		return false
	}
	p := t.ready[1]
	t.ready = slices.Delete(t.ready, 1, 2)
	t.rows -= len(p.Rows)
	t.missed, t.total = t.missed+p.samples, t.total+p.samples
	slog.Warn("no room for more samples, the oldest are dropped", "period", p.End, "samples", p.samples)
	return true
}

// cut makes portions of what has been added up. What comes later in the same
// period, after a stop, goes into portions of its own.
func (t *tally) cut() {
	if len(t.heard) == 0 {
		return
	}
	var agents []string
	for a := range t.heard {
		agents = append(agents, a.String())
	}
	slices.Sort(agents)
	keys := slices.Collect(maps.Keys(t.now))
	for first := true; first || len(keys) > 0; first = false {
		n := min(len(keys), portionRows)
		t.part++
		p := &Portion{Run: t.run, End: t.end.Format(time.RFC3339), Portion: t.part, Agents: []string{}, Rows: make([]Row, 0, n), end: t.end}
		if first {
			p.Agents = agents
		}
		for _, k := range keys[:n] {
			l := t.now[k]
			r := Row{Agent: k.agent.String(), Port: k.port, VLAN: int(k.vlan), Src: hexMAC(k.src), Dst: hexMAC(k.dst), Proto: 4, Bytes: l.bytes, Packets: l.packets, Samples: l.samples}
			if k.v6 {
				r.Proto = 6
			}
			p.Rows, p.samples = append(p.Rows, r), p.samples+l.samples
		}
		keys = keys[n:]
		p.Last = len(keys) == 0
		t.ready, t.rows = append(t.ready, p), t.rows+n
	}
	clear(t.now)
	clear(t.heard)
}

func hexMAC(m [6]byte) string {
	const digits = "0123456789abcdef"
	b := make([]byte, 0, 12)
	for _, x := range m {
		b = append(b, digits[x>>4], digits[x&15])
	}
	return string(b)
}

// next is the portion to send. Those that the server would refuse as too old
// are given up. A portion never changes any more once it has been sent.
func (t *tally) next(now time.Time) *Portion {
	for len(t.ready) > 0 && now.Sub(t.ready[0].end) > tooLate-period {
		p := t.ready[0]
		t.sent()
		t.missed, t.total = t.missed+p.samples, t.total+p.samples
	}
	if len(t.ready) == 0 {
		return nil
	}
	p := t.ready[0]
	if !p.tried {
		p.Lost, p.tried, t.missed = t.missed, true, 0
	}
	return p
}

// sent removes the first portion.
func (t *tally) sent() {
	t.rows -= len(t.ready[0].Rows)
	t.ready = t.ready[1:]
}
