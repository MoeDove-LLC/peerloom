// Package flowread turns the line output of sflowtool into reports of BGP
// sessions and of traffic, and sends them to Peerloom. It needs no access to the
// database, so it can run on the machine that receives the samples.
package flowread

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
)

// Report is one entry of the call about sessions. The keys belong to the server's interface.
type Report struct {
	Src    string `json:"src"`
	Dst    string `json:"dst"`
	Proto  int    `json:"proto"`
	VLAN   int    `json:"vlan"`
	Agent  string `json:"agent"`
	SeenAt string `json:"seen_at"`
	Count  int64  `json:"count"`
}

// Positions in a line of "sflowtool -l", counted from zero.
const (
	fieldKind      = 0
	fieldAgent     = 1
	fieldEtherType = 6
	fieldVLAN      = 7
	fieldSource    = 9
	fieldTarget    = 10
	fieldProtocol  = 11
	fieldFromPort  = 14
	fieldToPort    = 15
	fieldFlags     = 16
)

const (
	tcp     = "6"
	bgpPort = "179"
	ack     = 0x10
	unready = 0x01 | 0x02 | 0x04 // FIN, SYN and RST
)

// Parse returns the BGP packet described by a line. ok is false for every
// other line, broken ones included. Only packets of a running session count:
// an attempt to connect proves nothing.
func Parse(line string) (r Report, ok bool) { return parseSession(fields(line)) }

func fields(line string) []string { return strings.Split(strings.TrimRight(line, "\r\n"), ",") }

func parseSession(f []string) (r Report, ok bool) {
	if len(f) <= fieldFlags || f[fieldKind] != "FLOW" || f[fieldProtocol] != tcp || f[fieldFromPort] != bgpPort && f[fieldToPort] != bgpPort {
		return r, false
	}
	switch strings.ToLower(f[fieldEtherType]) {
	case "0x0800":
		r.Proto = 4
	case "0x86dd":
		r.Proto = 6
	default:
		return r, false
	}
	flags, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(f[fieldFlags]), "0x"), 16, 16)
	if err != nil || flags&ack == 0 || flags&unready != 0 {
		return r, false
	}
	src, bad1 := netip.ParseAddr(f[fieldSource])
	dst, bad2 := netip.ParseAddr(f[fieldTarget])
	if bad1 != nil || bad2 != nil || src == dst || src.Is4() != (r.Proto == 4) || dst.Is4() != (r.Proto == 4) {
		return r, false
	}
	r.Src, r.Dst, r.Count = src.String(), dst.String(), 1
	if agent, err := netip.ParseAddr(f[fieldAgent]); err == nil {
		r.Agent = agent.String()
	}
	if vlan, err := strconv.Atoi(f[fieldVLAN]); err == nil && vlan > 0 && vlan < 4095 {
		r.VLAN = vlan
	}
	return r, true
}

// Reader collects reports and sends them in batches.
type Reader struct {
	URL      string // address of the call about sessions; empty for none
	Traffic  string // address of the call about traffic; empty for none
	Key      string // API key of an operator
	Client   *http.Client
	Interval time.Duration // between two calls; 10 seconds when zero
	Out      io.Writer     // when set, reports are written here and not sent
	Now      func() time.Time

	Lines, Packets, Accepted, Ignored, Lost int64
	Samples, Placed, Dropped                int64 // of traffic
}

const (
	batch   = 2000   // entries in one call; the server takes 5000
	waiting = 50_000 // pairs kept while the server cannot be reached
	longest = 64 << 10
	quiet   = 5 * time.Minute
)

// again is the pause between two attempts when the reader is about to end.
var again = time.Second

// ErrRefused means that waiting will not help: the key or the address is wrong.
var ErrRefused = errors.New("the server refuses the reports")

type pair struct {
	a, b, agent string
	vlan        int
}

// found is what one line says.
type found struct {
	report  Report
	session bool
	flow    flow
	load    load
	traffic bool
	agent   netip.Addr // the switch, also for lines that are of no other use
}

func (x *Reader) read(line string) (out found) {
	f := fields(line)
	if x.URL != "" || x.Out != nil && x.Traffic == "" {
		out.report, out.session = parseSession(f)
	}
	if x.Traffic != "" {
		out.flow, out.load, out.traffic = parseFlow(f)
		// Switches also send their counters. One without traffic is heard, too.
		if out.agent = out.flow.agent; !out.traffic && len(f) > fieldAgent && (f[fieldKind] == "FLOW" || f[fieldKind] == "CNTR") {
			if a, err := netip.ParseAddr(f[fieldAgent]); err == nil {
				out.agent = a.Unmap()
			}
		}
	}
	return out
}

// round is what goes to the server while reading goes on. Sending has a routine
// of its own: a slow answer must not hold up the samples, of which the system
// keeps only a few.
type round struct {
	greet    bool // proves that the key works, or says that samples arrive but hold no session
	sessions map[pair]*Report
	portion  *Portion
	err      error
	accepted [2]int64 // of sessions, and placed samples of traffic
	ignored  int64
}

// Run reads until the input ends or ctx does. What is still waiting then gets
// half a minute more and a few attempts.
func (x *Reader) Run(ctx context.Context, in io.Reader) error {
	if x.Client == nil {
		x.Client = &http.Client{Timeout: 20 * time.Second, CheckRedirect: httpx.SameHost}
	}
	if x.Interval <= 0 {
		x.Interval = 10 * time.Second
	}
	if x.Now == nil {
		x.Now = time.Now
	}
	// Reading blocks while the exchange is quiet, so it has its own routine
	// and the timer below keeps its word either way.
	lines, failed := make(chan found, 4096), make(chan error, 1)
	reading, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		defer close(lines)
		b := bufio.NewReaderSize(in, longest)
		for skip := false; ; {
			raw, more, err := b.ReadLine()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					failed <- err
				}
				return
			}
			if skip || more { // far too long to be a sample
				skip = more
				continue
			}
			select {
			case lines <- x.read(string(raw)):
			case <-reading.Done():
				return
			}
		}
	}()
	held, flows := map[pair]*Report{}, newTally()
	tick, notes := time.NewTicker(x.Interval), time.NewTicker(10*time.Minute)
	defer tick.Stop()
	defer notes.Stop()
	pause, until := time.Duration(0), time.Time{}
	called, reported := time.Time{}, int64(-1) // the first call proves that the key works
	came, busy, ending := make(chan *round, 1), false, false
	// begin sends the next thing that waits, if there is any. Portions follow each
	// other; sessions wait for the next turn, so that they can add up.
	begin := func(follow bool) {
		r := &round{}
		switch flows.at(x.Now()); {
		case len(held) > 0 && !(follow && len(flows.ready) > 0):
			r.sessions = map[pair]*Report{}
			for k, h := range held {
				if r.sessions[k] = h; len(r.sessions) == batch {
					break
				}
			}
			for k := range r.sessions {
				delete(held, k)
			}
		case reported < 0 || x.URL != "" && x.Lines > reported && time.Since(called) >= quiet:
			r.greet = true
		default:
			if r.portion = flows.next(x.Now()); r.portion == nil {
				return
			}
		}
		busy = true
		go func() { x.send(ctx, r); came <- r }()
	}
	// end takes the result. It says whether more can go out at once.
	end := func(r *round) (bool, error) {
		busy = false
		x.Accepted, x.Ignored, x.Placed = x.Accepted+r.accepted[0], x.Ignored+r.ignored, x.Placed+r.accepted[1]
		if r.err != nil {
			for k, h := range r.sessions { // back to the others, which may have grown
				if n := held[k]; n != nil {
					n.Count += h.Count
				} else {
					held[k] = h
				}
			}
			if errors.Is(r.err, ErrRefused) {
				return false, r.err
			}
			if pause = min(max(2*pause, x.Interval), 5*time.Minute); ending {
				pause = again
			}
			until = time.Now().Add(pause)
			slog.Warn("reports not delivered, trying again later", "sessions", len(held), "portions", len(flows.ready), "next", pause.String(), "err", r.err)
			return false, nil
		}
		pause = 0
		if r.portion != nil {
			flows.sent()
		} else {
			called, reported = time.Now(), x.Lines
		}
		return true, nil
	}
	last := func() error {
		ending = true
		if busy {
			r := <-came
			if _, err := end(r); err != nil {
				return err
			}
		}
		if reported < 0 && x.Lines == 0 {
			reported = 0 // nothing to say, not even good morning
		}
		flows.cut()
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		ctx = final
		var err error
		for failures := 0; ; {
			if begin(false); !busy {
				break
			}
			r := <-came
			if _, err = end(r); err != nil {
				break
			}
			if err = r.err; err == nil {
				failures = 0
				continue
			}
			if failures++; failures == 3 {
				break
			}
			select {
			case <-time.After(pause):
			case <-final.Done():
			}
		}
		x.Lost += int64(len(held))
		for _, p := range flows.ready {
			flows.total += p.samples
		}
		x.Dropped = flows.total
		x.note("stopped")
		return err
	}
	begin(false)
	for {
		select {
		case <-ctx.Done():
			return last()
		case <-notes.C:
			x.Dropped = flows.total
			x.note("still reading")
		case r := <-came:
			more, err := end(r)
			if err != nil {
				return err
			}
			if more && len(flows.ready) > 0 {
				begin(true)
			}
		case <-tick.C:
			if !busy && !time.Now().Before(until) {
				begin(false)
			}
		case f, open := <-lines:
			if !open {
				err := last()
				select {
				case broken := <-failed:
					return errors.Join(broken, err)
				default:
					return err
				}
			}
			x.Lines++
			if f.session {
				x.Packets++
				x.hold(held, f.report)
			}
			if f.agent.IsValid() {
				flows.at(x.Now())
				flows.heard[f.agent] = true
			}
			if f.traffic {
				x.Samples++
				flows.add(f.flow, f.load)
			}
		}
	}
}

// hold adds a packet to the waiting reports. Both directions are one session.
func (x *Reader) hold(held map[pair]*Report, r Report) {
	key := pair{min(r.Src, r.Dst), max(r.Src, r.Dst), r.Agent, r.VLAN}
	r.SeenAt = time.Now().UTC().Format(time.RFC3339)
	if h := held[key]; h != nil {
		h.Count, h.SeenAt = h.Count+1, r.SeenAt
	} else if len(held) >= waiting {
		x.Lost++
	} else {
		held[key] = &r
	}
}

func (x *Reader) note(what string) {
	values := []any{"lines", x.Lines}
	if x.URL != "" {
		values = append(values, "bgp_packets", x.Packets, "accepted", x.Accepted, "ignored", x.Ignored, "lost", x.Lost)
	}
	if x.Traffic != "" {
		values = append(values, "samples", x.Samples, "placed", x.Placed, "dropped", x.Dropped)
	}
	slog.Info(what, values...)
}

// send makes the call of a round.
func (x *Reader) send(ctx context.Context, r *round) {
	var out struct {
		Accepted, Ignored int64
		Reasons           map[string]int64
	}
	if r.portion != nil {
		r.err = x.post(ctx, x.Traffic, r.portion, &out)
		if r.accepted[1] = out.Accepted; out.Reasons["time"] > 0 {
			slog.Warn("the server took nothing of this period, because it is over for too long or still to come; compare the clocks of both machines", "period", r.portion.End, "samples", out.Reasons["time"])
		}
		return
	}
	if r.greet && x.Out != nil {
		return
	}
	if x.URL != "" || x.Traffic == "" {
		list := []*Report{}
		for _, h := range r.sessions {
			list = append(list, h)
		}
		r.err = x.post(ctx, x.URL, list, &out)
		r.accepted[0], r.ignored = out.Accepted, out.Ignored
	}
	if r.err == nil && r.greet && x.Traffic != "" {
		r.err = x.post(ctx, x.Traffic, &Portion{Agents: []string{}, Rows: []Row{}}, &out)
	}
}

func (x *Reader) post(ctx context.Context, address string, what, into any) error {
	body, err := json.Marshal(what)
	if err != nil {
		return err
	}
	if x.Out != nil {
		_, err := fmt.Fprintf(x.Out, "%s\n", body)
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+x.Key)
	res, err := x.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, longest))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("the server answered %s", res.Status)
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: %s", ErrRefused, res.Status)
	}
	if err := json.Unmarshal(answer, into); err != nil {
		return fmt.Errorf("%w: the answer is not from Peerloom", ErrRefused)
	}
	return nil
}
