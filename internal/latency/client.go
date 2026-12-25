package latency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"peerloom/internal/httpx"
)

// Target is one address to measure. The keys of these structs belong to the
// interface of the server.
type Target struct {
	ID      int64  `json:"id"`     // of the VLAN of a port
	Family  int    `json:"family"` // 4 or 6
	Address string `json:"address"`
	Name    string `json:"name"` // the member, for people
	VLAN    string `json:"vlan"`
}

// Targets is the answer to a request for the list. Now is the clock of the
// server in Unix seconds, by which the periods are counted.
type Targets struct {
	Now     int64    `json:"now"`
	Targets []Target `json:"targets"`
}

// Measured is how one address answered in a period. Times are milliseconds and
// null when nothing came back.
type Measured struct {
	ID       int64    `json:"id"`
	Family   int      `json:"family"`
	Address  string   `json:"address"`
	Sent     int64    `json:"sent"`
	Received int64    `json:"received"`
	Lowest   *float64 `json:"lowest"`
	Median   *float64 `json:"median"`
	Highest  *float64 `json:"highest"`
}

// Report is one period: five minutes that end at Time.
type Report struct {
	Time      int64      `json:"time"`
	Host      string     `json:"host"`      // name of the machine
	Elsewhere int64      `json:"elsewhere"` // targets in networks it is not connected to
	Results   []Measured `json:"results"`
}

const (
	Period = 5 * time.Minute

	waiting = 288 // reports kept while the server cannot be reached: a day
	longest = 8 << 20
)

// usual is one round in a period: a request every 14 seconds, and time to send
// the report before the next one begins.
var usual = Round{Requests: 20, Gap: 14 * time.Second, Late: 3 * time.Second}

// quick is for a look by hand.
var quick = Round{Requests: 20, Gap: time.Second, Late: 3 * time.Second}

// ErrRefused means that waiting will not help: the key or the address is wrong.
var ErrRefused = errors.New("the server refuses the request")

// Client measures the targets of one server.
type Client struct {
	URL string // public address of the server
	Key string // API key of an operator

	HTTP   *http.Client
	Host   string        // name to report; the one of the machine when empty
	Period time.Duration // tests set this one and the next
	Round  Round

	mu      sync.Mutex // guards the rest
	targets []Target
	ahead   time.Duration // how far the clock of the server is ahead
	apart   bool          // that was said
}

func (c *Client) prepare() {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: httpx.SameHost}
	}
	if c.Period == 0 {
		c.Period, c.Round = Period, usual
	}
	if c.Host == "" {
		c.Host, _ = os.Hostname()
	}
}

// Run measures in every period until ctx ends or the server refuses. A server
// that is away does not disturb it: what was measured waits.
func (c *Client) Run(ctx context.Context) error {
	c.prepare()
	// Without the right to send there is no need to wait for the first round.
	if try, err := listen(false); err == nil {
		try.Close()
	} else if errors.Is(err, ErrForbidden) {
		return err
	}
	pause := time.Duration(0)
	for {
		err := c.refresh(ctx)
		if err == nil {
			break
		}
		if errors.Is(err, ErrRefused) || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		pause = min(max(2*pause, c.Period/30), c.Period)
		slog.Warn("the list of addresses could not be read, trying again later", "next", pause.String(), "err", err)
		if err := sleep(ctx, pause); err != nil {
			return nil
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	reports, delivered := make(chan Report, 1), make(chan struct{})
	go func() {
		defer close(delivered)
		stop(c.deliver(ctx, reports))
	}()
	err := c.measure(ctx, reports)
	stop(err)
	<-delivered
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}

// Once measures now, in less than half a minute, and writes a table. Nothing is
// reported.
func (c *Client) Once(ctx context.Context, out io.Writer) error {
	c.prepare()
	if err := c.refresh(ctx); err != nil {
		return err
	}
	r, err := c.round(ctx, c.once())
	if err != nil {
		return err
	}
	names := map[[2]int64]Target{}
	for _, t := range c.targets {
		names[[2]int64{t.ID, int64(t.Family)}] = t
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ADDRESS\tANSWERED\tLOWEST\tMEDIAN\tHIGHEST\tMEMBER\tVLAN")
	for _, m := range r.Results {
		took := "-\t-\t-"
		if m.Received > 0 {
			took = fmt.Sprintf("%.3f ms\t%.3f ms\t%.3f ms", *m.Lowest, *m.Median, *m.Highest)
		}
		t := names[[2]int64{m.ID, int64(m.Family)}]
		fmt.Fprintf(w, "%s\t%d of %d\t%s\t%s\t%s\n", m.Address, m.Received, m.Sent, took, t.Name, t.VLAN)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(c.targets) == 0 {
		fmt.Fprintln(out, "The server has no addresses to measure. It lists connected ports whose addresses may be pinged.")
	}
	if r.Elsewhere > 0 {
		fmt.Fprintf(out, "%d of %d addresses are in networks this machine has no address in.\n", r.Elsewhere, len(c.targets))
	}
	return nil
}

func (c *Client) once() Round {
	if c.Period != Period { // in tests
		return c.Round
	}
	return quick
}

func (c *Client) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.ahead)
}

func (c *Client) measure(ctx context.Context, reports chan<- Report) error {
	for first := true; ; first = false {
		now := c.now()
		start := now.Truncate(c.Period).Add(c.Period)
		if first {
			c.mu.Lock()
			slog.Info("measuring", "addresses", len(c.targets), "first_round", start.Local().Format(time.TimeOnly))
			c.mu.Unlock()
		}
		due := time.Now().Add(start.Sub(now))
		if err := sleep(ctx, start.Sub(now)); err != nil {
			return nil
		}
		if time.Since(due) > c.Round.Gap+stalled {
			slog.Warn("this machine stood still, so one round is left out", "period_end", start.Add(c.Period).UTC().Format(time.RFC3339))
			continue // it would reach into the next period
		}
		report, err := c.round(ctx, c.Round)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrForbidden):
			return err
		case err != nil:
			slog.Error("this round measured nothing", "err", err)
			continue
		}
		report.Time = start.Add(c.Period).Unix()
		select {
		case reports <- *report:
		case <-ctx.Done():
			return nil
		}
	}
}

// round measures what this machine can reach.
func (c *Client) round(ctx context.Context, how Round) (*Report, error) {
	c.mu.Lock()
	all := c.targets
	c.mu.Unlock()
	reach, err := near()
	if err != nil {
		return nil, err
	}
	out := &Report{Host: c.Host, Results: []Measured{}}
	var here []Target
	var addresses []netip.Addr
	for _, t := range all {
		a, err := netip.ParseAddr(t.Address)
		if err != nil || !reach(a) {
			out.Elsewhere++
			continue
		}
		here, addresses = append(here, t), append(addresses, a)
	}
	results, err := how.Run(ctx, addresses)
	if err != nil {
		return nil, err
	}
	for i, r := range results {
		if r.Sent == 0 {
			continue // not measured, which is something else than no answer
		}
		m := Measured{ID: here[i].ID, Family: here[i].Family, Address: here[i].Address, Sent: int64(r.Sent), Received: int64(r.Received)}
		if r.Received > 0 {
			m.Lowest, m.Median, m.Highest = milliseconds(r.Lowest), milliseconds(r.Median), milliseconds(r.Highest)
		}
		out.Results = append(out.Results, m)
	}
	return out, nil
}

func milliseconds(d time.Duration) *float64 {
	v := math.Max(1, math.Round(float64(d)/1e3)) / 1e3
	return &v
}

// deliver sends reports in the order they were made, and fetches the list again
// after each. It ends with an error when the server refuses.
func (c *Client) deliver(ctx context.Context, reports <-chan Report) error {
	var held []Report
	var lost int
	pause := time.Duration(0)
	again := time.NewTimer(time.Hour)
	defer again.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			for _, r := range held {
				if err := c.send(final, r); err != nil {
					slog.Warn("stopped with reports that were not delivered", "lost", lost+len(held), "err", err)
					return nil
				}
				held = held[1:]
			}
			return nil
		case r := <-reports:
			if held = append(held, r); len(held) > waiting {
				held, lost = held[1:], lost+1
			}
			if pause > 0 {
				continue // the timer decides
			}
		case <-again.C:
		}
		var err error
		for len(held) > 0 && err == nil {
			if err = c.send(ctx, held[0]); err == nil {
				held = held[1:]
			}
		}
		if err == nil {
			err = c.refresh(ctx)
		}
		if errors.Is(err, ErrRefused) {
			return err
		}
		if err != nil && ctx.Err() == nil {
			pause = min(max(2*pause, c.Period/30), c.Period)
			again.Reset(pause)
			slog.Warn("the server cannot be reached, trying again later", "waiting", len(held), "lost", lost, "next", pause.String(), "err", err)
			continue
		}
		if pause > 0 {
			slog.Info("the server answers again", "lost", lost)
		}
		pause, lost = 0, 0
	}
}

func (c *Client) refresh(ctx context.Context) error {
	before := time.Now()
	var list Targets
	if err := c.call(ctx, http.MethodGet, "/admin/api/v4/latency/targets", nil, &list); err != nil {
		return err
	}
	if list.Now == 0 {
		return fmt.Errorf("%w: the answer is not from Peerloom", ErrRefused)
	}
	after := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targets = list.Targets
	c.ahead = time.Unix(list.Now, 0).Sub(before.Add(after.Sub(before) / 2))
	if c.ahead.Abs() > 30*time.Second && !c.apart {
		c.apart = true
		slog.Warn("the clocks of this machine and the server differ; the one of the server counts", "by", c.ahead.Round(time.Second).String())
	}
	return nil
}

func (c *Client) send(ctx context.Context, r Report) error {
	var out struct {
		Accepted *int64           `json:"accepted"`
		Ignored  int64            `json:"ignored"`
		Reasons  map[string]int64 `json:"reasons"`
	}
	if err := c.call(ctx, http.MethodPost, "/admin/api/v4/latency/results", r, &out); err != nil {
		return err
	}
	if out.Accepted == nil {
		return fmt.Errorf("%w: the answer is not from Peerloom", ErrRefused)
	}
	slog.Info("reported", "period_end", time.Unix(r.Time, 0).UTC().Format(time.RFC3339), "accepted", *out.Accepted, "ignored", out.Ignored, "elsewhere", r.Elsewhere)
	return nil
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("User-Agent", "Peerloom")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, longest))
	switch {
	case err != nil:
		return err
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("the server answered %s", res.Status)
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: %s %s", ErrRefused, res.Status, message(answer))
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%w: the answer is not from Peerloom", ErrRefused)
	}
	return nil
}

// message is what the server said about a refusal.
func message(answer []byte) string {
	var said struct{ Error struct{ Message string } }
	_ = json.Unmarshal(answer, &said)
	return said.Error.Message
}
