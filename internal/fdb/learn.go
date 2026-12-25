package fdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"sync"
	"time"

	"peerloom/internal/crypt"
)

// Learner records what switches see. Dialer can be replaced in tests.
type Learner struct {
	DB     *sql.DB
	Box    *crypt.Box
	Dialer func(context.Context, Target) (Walker, error)
	Now    func() time.Time
}

// Report says what one run did. A switch that fails is named and does not stop
// the others, and its earlier results stay.
type Report struct {
	Switches  int               `json:"switches"`
	Addresses int               `json:"addresses"`
	Expired   int64             `json:"expired"`
	Failed    map[string]string `json:"failed"`
}

const defaultKeepDays = 30

type device struct {
	id     int64
	name   string
	target Target
	err    error
	vlans  map[int][]int64   // tag to vlan ids
	uses   map[int64][]int64 // the vlan ids of each port
	// Where an interface leads. A LAG is learnt on its aggregate interface.
	byIndex map[int]int64
	byName  map[string]int64
}

type entry struct {
	port, vlan int64
	mac        string
}

// Run asks every active, polled switch, or only the named one.
func (l *Learner) Run(ctx context.Context, only string) (Report, error) {
	rep := Report{Failed: map[string]string{}}
	devices, err := l.devices(ctx, only)
	if err != nil {
		return rep, err
	}
	if only != "" && len(devices) == 0 {
		return rep, fmt.Errorf("no active switch named %q is polled", only)
	}
	found := map[entry]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, d := range devices {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			list, err := l.ask(ctx, d)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				rep.Failed[d.name] = err.Error()
				return
			}
			rep.Switches++
			for _, e := range list {
				found[e] = true
			}
		})
	}
	wg.Wait()
	if rep.Switches == 0 {
		return rep, nil // nothing answered, so nothing may be judged stale
	}
	rep.Addresses = len(found)
	return rep, l.store(ctx, found, &rep)
}

func (l *Learner) devices(ctx context.Context, only string) ([]*device, error) {
	rs, err := l.DB.QueryContext(ctx, `SELECT s.id, s.name, coalesce(nullif(s.hostname,''), s.mgmt_ipv4, s.mgmt_ipv6, ''), s.snmp_port, coalesce(s.snmp_community_enc,''),
		(SELECT json_group_array(json_array(v.tag, v.id) ORDER BY v.id) FROM vlans v WHERE v.infrastructure_id = s.infrastructure_id)
		FROM switches s WHERE s.active = 1 AND s.poll = 1 AND (?1 = '' OR s.name = ?1) ORDER BY s.name`, only)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []*device
	for rs.Next() {
		d := &device{vlans: map[int][]int64{}, uses: map[int64][]int64{}, byIndex: map[int]int64{}, byName: map[string]int64{}}
		var host, port, sealed, vlans string
		if err := rs.Scan(&d.id, &d.name, &host, &port, &sealed, &vlans); err != nil {
			return nil, err
		}
		d.target.Host = net.JoinHostPort(host, port)
		var pairs [][2]int64
		if err := json.Unmarshal([]byte(vlans), &pairs); err != nil {
			return nil, err
		}
		for _, p := range pairs {
			d.vlans[int(p[0])] = append(d.vlans[int(p[0])], p[1])
		}
		d.target.Community, d.err = l.Box.Open(fmt.Sprintf("switch:%d:snmp", d.id), sealed)
		if d.err == nil && d.target.Community == "" {
			d.err = errNoCommunity
		}
		out = append(out, d)
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil {
		return nil, err
	}
	for _, d := range out {
		if err := l.places(ctx, d); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (l *Learner) places(ctx context.Context, d *device) error {
	rs, err := l.DB.QueryContext(ctx, `SELECT p.id, sp.if_index, sp.lag_if_index, sp.name, coalesce(sp.if_name,''), CASE WHEN p.lag = 1 AND p.name <> '' AND p.lag_number IS NOT NULL THEN p.name || p.lag_number ELSE '' END,
		(SELECT json_group_array(vlan_id ORDER BY vlan_id) FROM port_vlans WHERE port_id = p.id)
		FROM switch_ports sp JOIN port_links l ON l.switch_port_id = sp.id JOIN ports p ON p.id = l.port_id
		WHERE sp.switch_id = ? AND NOT EXISTS (SELECT 1 FROM core_links c WHERE c.link_a_id = l.id OR c.link_b_id = l.id)`, d.id)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var port int64
		var index, lag sql.NullInt64
		var names [3]string
		var vlans string
		if err := rs.Scan(&port, &index, &lag, &names[0], &names[1], &names[2], &vlans); err != nil {
			return err
		}
		var uses []int64
		if err := json.Unmarshal([]byte(vlans), &uses); err != nil {
			return err
		}
		d.uses[port] = uses
		for _, n := range []sql.NullInt64{index, lag} {
			if n.Int64 > 0 {
				d.byIndex[int(n.Int64)] = port
			}
		}
		for _, n := range names {
			if n != "" {
				d.byName[n] = port
			}
		}
	}
	return rs.Err()
}

func (l *Learner) ask(ctx context.Context, d *device) ([]entry, error) {
	if d.err != nil {
		return nil, d.err
	}
	if len(d.vlans) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	dial := l.Dialer
	if dial == nil {
		dial = Dial
	}
	w, err := dial(ctx, d.target)
	if err != nil {
		return nil, err
	}
	defer w.Close()
	var tags []int
	for t := range d.vlans {
		tags = append(tags, t)
	}
	sort.Ints(tags)
	seen, err := Read(w, tags, func(tag int) (Walker, error) {
		return dial(ctx, Target{d.target.Host, fmt.Sprintf("%s@%d", d.target.Community, tag)})
	})
	if err != nil {
		return nil, err
	}
	var out []entry
	for _, s := range seen {
		port, ok := d.byIndex[s.IfIndex]
		if !ok {
			port, ok = d.byName[s.IfName]
		}
		if ok { // anything else is an uplink or an unassigned port
			out = append(out, entry{port, d.vlan(port, s.VLAN), s.MAC})
		}
	}
	return out, nil
}

// vlan names the VLAN behind a tag. Several VLANs of one infrastructure can
// carry the same tag; the one the port uses is meant, if it uses any of them.
func (d *device) vlan(port int64, tag int) int64 {
	for _, id := range d.vlans[tag] {
		if slices.Contains(d.uses[port], id) {
			return id
		}
	}
	return d.vlans[tag][0]
}

func (l *Learner) store(ctx context.Context, found map[entry]bool, rep *Report) error {
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	stamp := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	tx, err := l.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := defaultKeepDays
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(value, '$.learnedMacDays'), ?) FROM settings WHERE key = 'ports'`, keep).Scan(&keep); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// The port or VLAN may have been deleted while the switches were answering.
	st, err := tx.PrepareContext(ctx, `INSERT INTO learned_macs (port_id, vlan_id, mac, first_seen, last_seen) SELECT p.id, v.id, ?3, ?4, ?4 FROM ports p, vlans v WHERE p.id = ?1 AND v.id = ?2
		ON CONFLICT (port_id, vlan_id, mac) DO UPDATE SET last_seen = excluded.last_seen`)
	if err != nil {
		return err
	}
	defer st.Close()
	for e := range found {
		if _, err := st.ExecContext(ctx, e.port, e.vlan, e.mac, stamp(now)); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM learned_macs WHERE last_seen < ? OR port_id NOT IN (SELECT port_id FROM port_vlans)`, stamp(now.AddDate(0, 0, -keep)))
	if err != nil {
		return err
	}
	rep.Expired, _ = res.RowsAffected()
	return tx.Commit()
}
