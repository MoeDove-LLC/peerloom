package flowread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	web  = "FLOW,192.0.2.250,3,9,001122334455,66778899AABB,0x0800,10,10,192.0.2.1,192.0.2.3,6,0x00,64,45012,443,0x18,1500,1482,1000"
	back = "FLOW,192.0.2.250,9,3,66778899aabb,001122334455,0x86dd,10,10,2001:db8::3,2001:db8::1,17,0x00,64,443,5000,0,100,82,1000"
	cntr = "CNTR,192.0.2.251,3,6,10000000000,1,3,1,2,3,4,5,6,7,8,9,10"
)

func TestParseFlow(t *testing.T) {
	k, l, ok := parseFlow(fields(web + "\r\n"))
	if !ok || k.agent.String() != "192.0.2.250" || k.port != 3 || k.vlan != 10 || k.v6 || hexMAC(k.src) != "001122334455" || hexMAC(k.dst) != "66778899aabb" || l != (load{1_500_000, 1000, 1}) {
		t.Errorf("%v %+v %+v", ok, k, l)
	}
	if k, l, ok = parseFlow(fields(back)); !ok || !k.v6 || l.bytes != 100_000 {
		t.Errorf("IPv6: %v %+v %+v", ok, k, l)
	}
	for what, line := range map[string]string{"counters": cntr, "ARP": strings.Replace(web, "0x0800", "0x0806", 1), "no rate": strings.Replace(web, ",1000", ",0", 1), "cut off": web[:90], "no address": strings.Replace(web, "001122334455", "-", 1), "no switch": strings.Replace(web, "192.0.2.250", "?", 1), "negative": strings.Replace(web, ",1500,", ",-5,", 1)} {
		if _, _, ok := parseFlow(fields(line)); ok {
			t.Errorf("%s was counted", what)
		}
	}
}

// book is a server that counts portions once, like the real one.
type book struct {
	*httptest.Server
	mu       sync.Mutex
	portions []Portion
	calls    int
	greeted  int
	seen     map[string]bool
	lose     map[int]bool // calls that are counted and then not answered
	refuse   int
	came     chan struct{}
	hold     chan struct{} // answers wait for it
}

func newBook(t *testing.T) *book {
	b := &book{seen: map[string]bool{}, lose: map[int]bool{}, came: make(chan struct{}, 1000)}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Portion
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&p); err != nil {
			t.Error(err)
		}
		if b.hold != nil {
			<-b.hold
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		defer func() { b.came <- struct{}{} }()
		if b.refuse != 0 {
			w.WriteHeader(b.refuse)
			return
		}
		if p.Run == "" {
			b.greeted++
		} else if key := fmt.Sprint(p.Run, p.End, p.Portion); !b.seen[key] {
			b.seen[key] = true
			b.portions = append(b.portions, p)
		}
		if b.calls++; b.lose[b.calls] {
			w.WriteHeader(502)
			return
		}
		_, _ = io.WriteString(w, `{"accepted":1}`)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *book) wait(t *testing.T, calls int) {
	t.Helper()
	for range calls {
		select {
		case <-b.came:
		case <-time.After(5 * time.Second):
			t.Fatal("no call came")
		}
	}
}

func (b *book) sum() (bytes, samples int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.portions {
		for _, r := range p.Rows {
			bytes, samples = bytes+r.Bytes, samples+r.Samples
		}
	}
	return bytes, samples
}

// clock is a time that tests move.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) read() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// start runs a reader on a pipe. feed writes to it and waits until the lines
// have been read; stop ends it with a signal.
func start(t *testing.T, x *Reader, c *clock) (feed func(lines ...string), stop func() error) {
	in, out := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	x.Now, x.Interval = c.read, 5*time.Millisecond
	go func() { done <- x.Run(ctx, in) }()
	feed = func(lines ...string) {
		_, _ = io.WriteString(out, strings.Join(lines, "\n")+"\n")
		_, _ = io.WriteString(out, "\n") // returns when the lines before were read
		time.Sleep(20 * time.Millisecond)
	}
	return feed, func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("it does not stop")
			return nil
		}
	}
}

func TestTrafficByPeriod(t *testing.T) {
	b, c := newBook(t), &clock{now: time.Date(2026, 5, 4, 12, 3, 0, 0, time.UTC)}
	feed, stop := start(t, &Reader{Traffic: b.URL, Key: "k"}, c)
	b.wait(t, 1)
	feed(web, web, back, cntr)
	c.pass(3 * time.Minute)
	b.wait(t, 1)
	feed(cntr) // a switch without traffic is there all the same
	c.pass(5 * time.Minute)
	b.wait(t, 1)
	c.pass(5 * time.Minute) // nobody says anything
	feed(web)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if b.greeted != 1 || len(b.portions) != 3 {
		t.Fatalf("%d greetings, %+v", b.greeted, b.portions)
	}
	p := b.portions[0]
	if p.End != "2026-05-04T12:05:00Z" || p.Portion != 1 || !p.Last || fmt.Sprint(p.Agents) != "[192.0.2.250 192.0.2.251]" || len(p.Rows) != 2 {
		t.Errorf("first period: %+v", p)
	}
	for _, r := range p.Rows {
		if r.Proto == 4 && r != (Row{"192.0.2.250", 3, 10, "001122334455", "66778899aabb", 4, 3_000_000, 2000, 2}) || r.Proto == 6 && (r.Bytes != 100_000 || r.Src != "66778899aabb") {
			t.Errorf("row: %+v", r)
		}
	}
	if p = b.portions[1]; p.End != "2026-05-04T12:10:00Z" || len(p.Rows) != 0 || len(p.Agents) != 1 {
		t.Errorf("only counters: %+v", p)
	}
	if p = b.portions[2]; p.End != "2026-05-04T12:20:00Z" || len(p.Rows) != 1 || !p.Last {
		t.Errorf("cut short by the stop: %+v", p)
	}
}

// The answer to a call can get lost after the server has counted it. A restart
// in the middle of a period loses nothing and counts nothing twice.
func TestTrafficCountsOnce(t *testing.T) {
	b, c := newBook(t), &clock{now: time.Date(2026, 5, 4, 12, 3, 0, 0, time.UTC)}
	b.lose = map[int]bool{2: true, 3: true, 5: true}
	defer func(d time.Duration) { again = d }(again)
	again = time.Millisecond
	x := &Reader{Traffic: b.URL}
	feed, stop := start(t, x, c)
	b.wait(t, 1)
	feed(web)
	c.pass(5 * time.Minute)
	b.wait(t, 3)
	feed(web)
	if err := stop(); err != nil { // the answer to the last portion gets lost, too
		t.Fatal(err)
	}
	b.wait(t, 2)
	feed, stop = start(t, &Reader{Traffic: b.URL}, c)
	b.wait(t, 1)
	feed(web)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if bytes, samples := b.sum(); bytes != 3*1_500_000 || samples != 3 {
		t.Errorf("%d bytes from %d samples, want those of 3", bytes, samples)
	}
	if len(b.portions) != 3 || b.portions[0].Run == b.portions[2].Run || b.portions[1].End != b.portions[2].End {
		t.Errorf("%+v", b.portions)
	}
}

// A server that takes its time does not keep the reader from its samples.
func TestTrafficWhileTheServerIsSlow(t *testing.T) {
	b, c := newBook(t), &clock{now: time.Date(2026, 5, 4, 12, 3, 0, 0, time.UTC)}
	b.hold = make(chan struct{})
	x := &Reader{Traffic: b.URL, Now: c.read, Interval: 5 * time.Millisecond}
	in, out := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- x.Run(t.Context(), in) }()
	began := time.Now()
	_, _ = io.WriteString(out, strings.Repeat(web+"\n", 20_000))
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("reading waited %v for the server", took)
	}
	out.Close() // a signal could come before the last lines have been looked at
	close(b.hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, samples := b.sum(); samples != 20_000 || x.Samples != 20_000 {
		t.Errorf("%d of %d samples arrived", samples, x.Samples)
	}
}

func TestTrafficHasLimits(t *testing.T) {
	before := room
	room = 5
	defer func() { room = before }()
	at := func(minute int) time.Time { return time.Date(2026, 5, 4, 12, minute, 0, 0, time.UTC) }
	one := func(n int) flow { return flow{port: uint32(n)} }
	x := newTally()
	fill := func(minute, rows int) {
		x.at(at(minute))
		x.heard[one(0).agent] = true
		for n := range rows {
			x.add(one(n), load{1000, 10, 1})
		}
	}
	fill(1, 9) // one period alone fills the room
	if len(x.now) != 5 || x.missed != 4 {
		t.Errorf("%d rows, %d missed", len(x.now), x.missed)
	}
	x.add(one(2), load{1000, 10, 1}) // what is there already goes on
	if x.now[one(2)].samples != 2 {
		t.Error("a known pair was turned away")
	}
	x = newTally()
	fill(1, 2)
	fill(6, 2)
	fill(11, 3) // the second period has to go, the first may be on its way
	if len(x.ready) != 1 || x.ready[0].End != "2026-05-04T12:05:00Z" || len(x.now) != 3 || x.missed != 2 {
		t.Errorf("%+v, %d rows, %d missed", x.ready, len(x.now), x.missed)
	}
	p := x.next(at(12))
	if p.Lost != 2 || x.missed != 0 || p.End != "2026-05-04T12:05:00Z" {
		t.Errorf("%+v", p)
	}
	x.missed = 7 // more is lost while the first attempt is under way
	if again := x.next(at(12)); again != p || p.Lost != 2 {
		t.Errorf("a portion changed after it had been sent: %+v", again)
	}
	x.sent()
	x.at(at(16))
	if p = x.next(at(16)); p.Lost != 7 {
		t.Errorf("%+v", p)
	}
	if p = x.next(at(16).Add(24 * time.Hour)); p != nil || x.missed != 3 {
		t.Errorf("the server takes nothing that old: %+v, %d", p, x.missed)
	}

	room = before
	x = newTally()
	fill(1, 2*portionRows+1)
	x.cut()
	if len(x.ready) != 3 || x.ready[1].Last || !x.ready[2].Last || len(x.ready[0].Agents) != 1 || len(x.ready[1].Agents) != 0 || len(x.ready[2].Rows) != 1 || x.ready[2].Portion != 3 {
		t.Error("portions are cut wrongly")
	}
}

func TestTrafficRefusedAndPrinted(t *testing.T) {
	b := newBook(t)
	b.refuse = 403
	in, _ := io.Pipe()
	if err := (&Reader{Traffic: b.URL}).Run(t.Context(), in); !errors.Is(err, ErrRefused) {
		t.Error(err)
	}
	var out bytes.Buffer
	if err := (&Reader{URL: "-", Traffic: "-", Out: &out}).Run(t.Context(), strings.NewReader(web+"\n"+running+"\n")); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var p Portion
	if len(lines) != 2 || !strings.HasPrefix(lines[0], `[{"src":"192.0.2.1"`) || json.Unmarshal([]byte(lines[1]), &p) != nil || len(p.Rows) != 1 || p.Rows[0].Samples != 2 && p.Rows[0].Samples != 1 {
		t.Errorf("%q", lines)
	}
}

// What waits when the reader is stopped goes out before it ends, also when a
// call fails in between. When none gets through, it says how much is lost.
func TestTrafficLastChance(t *testing.T) {
	defer func(d time.Duration) { again = d }(again)
	again = time.Millisecond
	b, c := newBook(t), &clock{now: time.Date(2026, 5, 4, 12, 3, 0, 0, time.UTC)}
	b.hold = make(chan struct{})
	b.lose = map[int]bool{3: true, 5: true, 6: true}
	x := &Reader{Traffic: b.URL}
	feed, stop := start(t, x, c)
	for range 6 {
		feed(web)
		c.pass(5 * time.Minute)
	}
	close(b.hold)
	if err := stop(); err != nil || x.Dropped != 0 {
		t.Errorf("%v, %d dropped", err, x.Dropped)
	}
	if _, samples := b.sum(); samples != 6 {
		t.Errorf("%d of 6 samples arrived", samples)
	}
	b.refuse = 503
	x = &Reader{Traffic: b.URL}
	feed, stop = start(t, x, c)
	feed(web)
	if err := stop(); err == nil || x.Dropped != 1 {
		t.Errorf("nobody heard that samples are lost: %v, %d dropped", err, x.Dropped)
	}
}

// A clock that is put right goes back into a period that has been sent already.
// What comes then is something new, and the server must not take it for a
// repetition.
func TestTrafficWhenTheClockGoesBack(t *testing.T) {
	b, c := newBook(t), &clock{now: time.Date(2026, 5, 4, 12, 4, 0, 0, time.UTC)}
	feed, stop := start(t, &Reader{Traffic: b.URL}, c)
	for _, d := range []time.Duration{2 * time.Minute, -2 * time.Minute, 2 * time.Minute, -time.Hour, time.Hour} {
		feed(web)
		c.pass(d)
	}
	feed(web)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, samples := b.sum(); samples != 6 {
		t.Errorf("%d of 6 samples counted", samples)
	}
}
