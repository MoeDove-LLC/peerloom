package traffic

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/snmp"
)

// Poller reads the counters of all switches and stores what changed since the
// last time. Records come from DB; nothing is ever written there.
type Poller struct {
	DB       *sql.DB
	Box      *crypt.Box
	Store    *Store
	Workers  int              // switches read at the same time; 16 when zero
	Deadline time.Duration    // for one switch; 90 seconds when zero
	Timeout  time.Duration    // for one request; 3 seconds when zero
	Spare    time.Duration    // of the time Run has, kept for storing; 20 seconds when zero
	Now      func() time.Time // tests
}

type Summary struct {
	Read    int // switches that answered
	Failed  int
	Already int // had been read for this period
	Ports   int // that have a rate now
}

func (s Summary) String() string {
	text := fmt.Sprintf("%d ports measured on %d switches", s.Ports, s.Read)
	if s.Failed > 0 {
		text += fmt.Sprintf(", %d switches did not answer", s.Failed)
	}
	if s.Already > 0 {
		text += fmt.Sprintf(", %d were read moments ago", s.Already)
	}
	return text
}

// Two readings that follow each other faster than this give no fair rate,
// because many switches bring their counters up to date only now and then. The
// next reading covers both periods instead. It happens after a restart shortly
// before a round time.
const soon = time.Minute

var ErrBusy = errors.New("the switches are being read already")

// agentState is what the last reading of a switch left behind.
type agentState struct {
	address  string
	slot     int64
	clock    clock
	failures int
	counters map[int64]portState
}

type portState struct {
	snapshot
	problem string
}

// outcome is one switch read, or not.
type outcome struct {
	agent    Agent
	before   agentState
	answer   *snmp.Counters
	err      error
	took     time.Duration
	already  bool
	ahead    bool // the last reading is from the future
	clock    clock
	problems map[int64]string // by switch port; "" for a port with a rate
	now      map[int64]snapshot
	rates    map[int64]Rates
	missed   bool // the reading before this one is missing; its period gets the same average
}

// Run reads every switch once. All results are stored together, so sums never
// show half the exchange. A period belongs to the full five minutes that have
// just ended; asking twice within one adds only the switches still missing.
func (p *Poller) Run(ctx context.Context) (Summary, error) {
	if !p.Store.reading.TryLock() {
		return Summary{}, ErrBusy
	}
	defer p.Store.reading.Unlock()
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	at := closed(now.Unix(), slot)
	layout, err := p.layout(ctx)
	if err != nil {
		return Summary{}, err
	}
	states, err := p.Store.states(ctx)
	if err != nil {
		return Summary{}, p.Store.explain(err)
	}
	all := make([]outcome, len(layout.Agents))
	var wg sync.WaitGroup
	free := make(chan struct{}, cmp.Or(p.Workers, 16))
	// When time runs out, what has been read by then is stored all the same.
	reading, stop := ctx, context.CancelFunc(func() {})
	if end, ok := ctx.Deadline(); ok {
		reading, stop = context.WithDeadline(ctx, end.Add(-cmp.Or(p.Spare, 20*time.Second)))
	}
	defer stop()
	for i, a := range layout.Agents {
		o := &all[i]
		o.agent, o.before = a, states[a.ID]
		if o.before.slot > at+2*slot {
			o.before.slot, o.ahead = 0, true // the server's clock was ahead once
		}
		if since := now.Sub(o.before.clock.At); o.before.slot >= at || since >= 0 && since < soon {
			o.already = true
			continue
		}
		wg.Go(func() {
			select {
			case free <- struct{}{}:
				defer func() { <-free }()
				p.read(reading, o)
			case <-reading.Done():
				o.err = &snmp.Error{Code: "late", Err: reading.Err()}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	var sum Summary
	for i := range all {
		o := &all[i]
		switch {
		case o.already:
			sum.Already++
		case o.err != nil:
			sum.Failed++
			slog.Warn("reading traffic counters failed", "switch", o.agent.ID, "err", o.err)
		default:
			sum.Read++
			o.compare(layout, at, p.Now)
			for _, r := range o.rates {
				if r.known() {
					sum.Ports++
				}
			}
		}
	}
	return sum, p.Store.explain(p.Store.save(ctx, layout, all, states, at, now))
}

func (p *Poller) layout(ctx context.Context) (*Layout, error) {
	tx, err := p.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return LoadLayout(ctx, tx)
}

func (p *Poller) read(ctx context.Context, o *outcome) {
	began := time.Now()
	defer func() { o.took = time.Since(began) }()
	community, err := p.Box.Open(snmp.CommunityPlace(o.agent.ID), o.agent.Sealed)
	if err != nil {
		o.err = &snmp.Error{Code: "credential", Err: err}
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(p.Deadline, 90*time.Second))
	defer cancel()
	o.answer, err = snmp.ReadCounters(ctx, snmp.Target{Host: o.agent.Host, Port: o.agent.Port, Community: community, Timeout: p.Timeout, Retries: 2})
	if err != nil {
		code := "protocol"
		var known *snmp.Error
		if errors.As(err, &known) {
			code, err = known.Code, known.Err
		} else if ctx.Err() != nil {
			code = "timeout"
		}
		// The library may quote what it sent.
		o.err = &snmp.Error{Code: code, Err: errors.New(strings.ReplaceAll(err.Error(), community, "***"))}
	}
}

// compare turns the answer into rates.
func (o *outcome) compare(l *Layout, at int64, now func() time.Time) {
	o.problems, o.now, o.rates = map[int64]string{}, map[int64]snapshot{}, map[int64]Rates{}
	o.clock = clock{At: o.answer.At, Uptime: o.answer.Uptime}
	if now != nil {
		o.clock.At = now()
	}
	elapsed, restarted := o.clock.since(o.before.clock)
	periods := (at - o.before.slot) / slot
	o.missed = periods == 2
	names := map[string]int64{}
	for i, p := range o.answer.Interfaces {
		if _, twice := names[p.Name]; twice {
			i = 0
		}
		names[p.Name] = i
	}
	for _, p := range l.Ports {
		if p.SwitchID != o.agent.ID {
			continue
		}
		index, found := locate(p, o.answer.Interfaces, names)
		if found == nil {
			o.problems[p.ID] = notPlugged
			continue
		}
		cur := snapshot{Index: index, Discontinuity: found.Discontinuity, Values: found.Values}
		o.now[p.ID] = cur
		before, had := o.before.counters[p.ID]
		r, why := unknown(), ""
		switch {
		case !had || o.before.address != o.agent.address():
			why = firstReading
			if cur.Values[snmp.OctetsIn].Bits == 0 || cur.Values[snmp.OctetsOut].Bits == 0 {
				why = noValues
			}
		case periods > 2:
			why = longGap
		case restarted:
			why = switchRestart
		default:
			speed := max(found.SpeedMbps, p.SpeedMbps)
			r, why = rates(before.snapshot, cur, elapsed, speed)
			if why == noValues {
				if _, always := rates(before.snapshot, before.snapshot, slot, speed); always != noValues {
					why = leftOut
				}
			}
		}
		if why == tooFast {
			slog.Warn("a port counted more than it can carry; the reading is dropped", "switch", o.agent.ID, "port", p.Name)
		}
		o.problems[p.ID], o.rates[p.ID] = why, r
	}
}

// locate finds a port on the switch. Interface numbers may change when a
// switch starts again, so the name has to fit too; if it does not, the name
// decides and the number is taken from the switch.
func locate(p Port, all map[int64]*snmp.InterfaceCounters, names map[string]int64) (int64, *snmp.InterfaceCounters) {
	want := cmp.Or(p.IfName, p.Name)
	if i := all[p.Index]; i != nil && (i.Name == want || i.Name == "") {
		return p.Index, i
	}
	if n := names[want]; n != 0 {
		return n, all[n]
	}
	return 0, nil
}

func (s *Store) states(ctx context.Context) (map[int64]agentState, error) {
	out := map[int64]agentState{}
	rs, err := s.db.QueryContext(ctx, `SELECT switch_id, address, slot, read_at, uptime, failures FROM agents`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var id, read int64
		var uptime sql.Null[int64]
		a := agentState{counters: map[int64]portState{}}
		if err := rs.Scan(&id, &a.address, &a.slot, &read, &uptime, &a.failures); err != nil {
			return nil, err
		}
		a.clock.At = time.UnixMilli(read)
		if uptime.Valid {
			ticks := uint32(uptime.V)
			a.clock.Uptime = &ticks
		}
		out[id] = a
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	rs, err = s.db.QueryContext(ctx, `SELECT switch_id, switch_port_id, if_index, discontinuity, raw, problem FROM counters`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var on, port int64
		var c portState
		var raw string
		if err := rs.Scan(&on, &port, &c.Index, &c.Discontinuity, &raw, &c.problem); err != nil {
			return nil, err
		}
		if c.Values, err = unpack(raw); err != nil {
			slog.Warn("stored traffic counters are not readable", "port", port, "err", err)
			continue
		}
		if a, ok := out[on]; ok {
			a.counters[port] = c
		}
	}
	return out, rs.Err()
}

// total is a series being added up for one period.
type total struct {
	rates             Rates
	present, expected int
}

// save writes one period: the state of every switch that was asked, a row for
// each series, and the longer periods that end with it.
func (s *Store) save(ctx context.Context, l *Layout, all []outcome, states map[int64]agentState, at int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	byAgent := map[int64]*outcome{}
	for i := range all {
		byAgent[all[i].agent.ID] = &all[i]
	}
	current, previous := map[Subject]*total{}, map[Subject]*total{}
	add := func(m map[Subject]*total, subject Subject, r Rates, measured, expected bool) {
		t := m[subject]
		if t == nil {
			t = &total{rates: unknown()}
			m[subject] = t
		}
		if expected {
			t.expected++
		}
		if measured {
			t.present++
			t.rates = t.rates.plus(r)
		}
	}
	// Rows of a period for which no switch has been read stem from a clock that
	// was ahead. What is measured now would be added to them. A switch that is
	// no longer polled counts too.
	fresh := func(end int64) bool {
		for _, a := range states {
			if a.slot >= end && a.slot <= at+2*slot {
				return false
			}
		}
		return true
	}
	redo := at // the earliest period written
	for _, p := range l.Ports {
		o := byAgent[p.SwitchID]
		if o == nil {
			continue
		}
		r, read := o.rates[p.ID]
		measured := read && r.known()
		// A port that cannot be measured at all is a matter for the switch
		// page. It must not mark every sum as incomplete for good.
		expected := measured
		if read {
			expected = o.problems[p.ID] != noValues
		} else if before, had := o.before.counters[p.ID]; had && o.problems[p.ID] == "" {
			expected = before.problem != noValues
		}
		for _, subject := range p.Subjects() {
			add(current, subject, r, measured, expected)
			add(previous, subject, r, measured && o.missed, expected)
		}
		if measured && o.missed {
			redo = at - slot
		}
	}
	want := map[Subject]bool{}
	for subject, t := range current {
		if t.present > 0 {
			want[subject] = true
		}
	}
	number, err := ids(ctx, tx, want)
	if err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO rates_5m (subject, time, present, expected, `+strings.Join(rateColumns, ", ")+`)
		VALUES (?, ?, ?, ?`+strings.Repeat(", ?", len(rateColumns))+`)
		ON CONFLICT (subject, time) DO UPDATE SET present = present + excluded.present, expected = max(excluded.expected, present + excluded.present), `+
		each(rateColumns, `$ = CASE WHEN $ IS NULL THEN excluded.$ ELSE $ + coalesce(excluded.$, 0) END`))
	if err != nil {
		return err
	}
	defer insert.Close()
	for end, m := range map[int64]map[Subject]*total{at: current, at - slot: previous} {
		measured := false
		for _, t := range m {
			measured = measured || t.present > 0
		}
		if measured && fresh(end) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM rates_5m WHERE time = ? AND subject IN (SELECT id FROM subjects WHERE kind NOT IN `+flowKinds+`)`, end); err != nil {
				return err
			}
		}
		for subject, t := range m {
			if t.present == 0 {
				continue
			}
			row := []any{number[subject], end, t.present, t.expected}
			for i, v := range t.rates {
				if math.IsNaN(v) {
					row = append(row, nil)
				} else {
					row = append(row, int64(math.Round(v*Category(i/2).scale())))
				}
			}
			if _, err := insert.ExecContext(ctx, row...); err != nil {
				return err
			}
		}
	}
	for i := range all {
		if err := all[i].save(ctx, tx, at, now); err != nil {
			return err
		}
	}
	if err := rollUp(ctx, tx, at, redo, false); err != nil {
		return err
	}
	return tx.Commit()
}

func (o *outcome) save(ctx context.Context, tx *sql.Tx, at int64, now time.Time) error {
	id := o.agent.ID
	switch {
	case o.already:
		return nil
	case o.err != nil:
		code := "protocol"
		var known *snmp.Error
		if errors.As(o.err, &known) {
			code = known.Code
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO agents (switch_id, tried_at, took_ms, failures, error) VALUES (?1,?2,?3,1,?4)
			ON CONFLICT (switch_id) DO UPDATE SET tried_at = ?2, took_ms = ?3, failures = failures + 1, error = ?4, slot = CASE WHEN ?5 THEN 0 ELSE slot END`, id, now.Unix(), o.took.Milliseconds(), code, o.ahead)
		return err
	}
	silent := map[string]int{}
	for _, why := range o.problems {
		if why != "" {
			silent[why]++
		}
	}
	reasons, err := json.Marshal(silent)
	if err != nil {
		return err
	}
	var uptime any
	if u := o.clock.Uptime; u != nil {
		uptime = int64(*u)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agents (switch_id, address, slot, read_at, uptime, tried_at, took_ms, ports, silent) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)
		ON CONFLICT (switch_id) DO UPDATE SET address = ?2, slot = ?3, read_at = ?4, uptime = ?5, tried_at = ?6, took_ms = ?7, ports = ?8, silent = ?9, failures = 0, error = ''`,
		id, o.agent.address(), at, o.clock.At.UnixMilli(), uptime, now.Unix(), o.took.Milliseconds(), len(o.problems), string(reasons)); err != nil {
		return err
	}
	// Ports the switch did not list lose their counters: when they come back,
	// there is nothing to compare with.
	if _, err := tx.ExecContext(ctx, `DELETE FROM counters WHERE switch_id = ?`, id); err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO counters (switch_port_id, switch_id, if_index, discontinuity, raw, problem) VALUES (?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for port, c := range o.now {
		if _, err := insert.ExecContext(ctx, port, id, c.Index, int64(c.Discontinuity), c.pack(), o.problems[port]); err != nil {
			return err
		}
	}
	return nil
}
