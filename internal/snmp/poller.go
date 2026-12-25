package snmp

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"peerloom/internal/crypt"
)

// Poller refreshes switches from the devices and stores what they say.
type Poller struct {
	DB       *sql.DB
	Box      *crypt.Box
	Workers  int           // devices read at the same time; 8 when zero
	Deadline time.Duration // for one device; 2 minutes when zero
	Timeout  time.Duration // for one request; 3 seconds when zero
}

var (
	ErrBusy        = errors.New("this switch is being polled already")
	ErrNoCommunity = errors.New("no SNMP community is stored for this switch")
	ErrInactive    = errors.New("this switch is not active")
	ErrChanged     = errors.New("the switch was changed meanwhile")
)

// CommunityPlace names where a community is sealed; see crypt.Box. The importer
// and the MAC address collection rely on the same place.
func CommunityPlace(switchID int64) string { return fmt.Sprintf("switch:%d:snmp", switchID) }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// busy lists the devices being read, whether by schedule or by request, so
// that a slow one is never asked twice at once.
var busy sync.Map

type busyKey struct {
	db *sql.DB
	id int64
}

// Result is the outcome of polling one switch.
type Result struct {
	SwitchID int64   `json:"switchId"`
	Name     string  `json:"name"`
	Created  []int64 `json:"created"` // new ports, role still to be set
	New      []Port  `json:"-"`       // what they are, also filled by a dry run
	Updated  int     `json:"updated"`
	Missing  []int64 `json:"missing"` // stored ports the device no longer lists
	Shift    *Shift  `json:"shift"`
}

type Summary struct{ Polled, Failed, Skipped int }

func (s Summary) String() string {
	return fmt.Sprintf("%d switches polled, %d failed, %d skipped", s.Polled, s.Failed, s.Skipped)
}

// PollAll reads every active switch that has polling on and a community. One
// failing device does not stop the others; its error is kept with it.
func (p *Poller) PollAll(ctx context.Context) (Summary, error) {
	rs, err := p.DB.QueryContext(ctx, `SELECT id FROM switches WHERE active = 1 AND poll = 1 AND snmp_community_enc <> '' ORDER BY last_attempt_at, id`)
	if err != nil {
		return Summary{}, err
	}
	defer rs.Close()
	var ids []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return Summary{}, err
		}
		ids = append(ids, id)
	}
	if err := rs.Err(); err != nil {
		return Summary{}, err
	}
	rs.Close()
	var (
		sum  Summary
		mu   sync.Mutex
		wg   sync.WaitGroup
		slot = make(chan struct{}, cmp.Or(p.Workers, 8))
	)
	for _, id := range ids {
		select {
		case slot <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return sum, ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slot }()
			_, err := p.Poll(ctx, id)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				sum.Polled++
			case errors.Is(err, ErrBusy), errors.Is(err, ErrChanged), errors.Is(err, sql.ErrNoRows):
				sum.Skipped++
			default:
				sum.Failed++
				slog.Warn("switch poll failed", "switch", id, "err", err)
			}
		})
	}
	wg.Wait()
	return sum, ctx.Err()
}

// Poll reads one switch and stores the result, or the reason it failed.
func (p *Poller) Poll(ctx context.Context, id int64) (*Result, error) { return p.poll(ctx, id, true) }

// Preview reads one switch and reports what Poll would do.
func (p *Poller) Preview(ctx context.Context, id int64) (*Result, error) {
	return p.poll(ctx, id, false)
}

func (p *Poller) poll(ctx context.Context, id int64, write bool) (*Result, error) {
	key := busyKey{p.DB, id}
	if _, running := busy.LoadOrStore(key, true); running {
		return nil, ErrBusy
	}
	defer busy.Delete(key)

	t := Target{Timeout: p.Timeout, Retries: 2}
	res := &Result{SwitchID: id, Created: []int64{}, Missing: []int64{}}
	var sealed string
	var active bool
	if err := p.DB.QueryRowContext(ctx, `SELECT name, hostname, snmp_port, coalesce(snmp_community_enc,''), active FROM switches WHERE id = ?`, id).
		Scan(&res.Name, &t.Host, &t.Port, &sealed, &active); err != nil {
		return nil, err
	}
	if !active {
		return nil, ErrInactive
	}
	if sealed == "" {
		return nil, ErrNoCommunity
	}
	var err error
	if t.Community, err = p.Box.Open(CommunityPlace(id), sealed); err != nil {
		return nil, p.failed(ctx, id, sealed, t, &Error{"credential", err}, write)
	}
	if t.Types, err = InterfaceTypes(ctx, p.DB); err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, cmp.Or(p.Deadline, 2*time.Minute))
	defer cancel()
	reading, err := Read(readCtx, t)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, p.failed(ctx, id, sealed, t, err, write)
	}

	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Reading took a while. Drop the result when it belongs to a device the
	// record no longer points at.
	var same bool
	if err := tx.QueryRowContext(ctx, `SELECT hostname = ? AND snmp_port = ? AND coalesce(snmp_community_enc,'') = ? AND active = 1 FROM switches WHERE id = ?`, t.Host, t.Port, sealed, id).Scan(&same); err != nil {
		return nil, err
	}
	if !same {
		return nil, ErrChanged
	}
	if err := Store(ctx, tx, id, reading, res); err != nil {
		return nil, err
	}
	if !write {
		return res, nil
	}
	return res, tx.Commit()
}

// failed keeps the reason next to the switch and leaves all data as it was.
func (p *Poller) failed(ctx context.Context, id int64, sealed string, t Target, cause error, write bool) error {
	if !write {
		return cause
	}
	// Also when the request behind this poll has just run out of time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	msg := cause.Error()
	if t.Community != "" {
		msg = strings.ReplaceAll(msg, t.Community, "***")
	}
	if _, err := p.DB.ExecContext(ctx, `UPDATE switches SET last_attempt_at = ?, last_poll_error = ? WHERE id = ? AND hostname = ? AND snmp_port = ? AND snmp_community_enc = ?`,
		stamp(time.Now()), clip(msg), id, t.Host, t.Port, sealed); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// Config is the "network" row of the settings table.
type Config struct {
	// Interface types imported as ports; see DefaultTypes.
	InterfaceTypes []int `json:"interfaceTypes"`
	// Whether members see the connections of other members, limited to what
	// the member export publishes. On unless switched off.
	MembersSeePorts *bool `json:"membersSeePorts"`
}

func LoadConfig(ctx context.Context, db *sql.DB) (c Config, err error) {
	var raw string
	switch err = db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'network'`).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
		return c, nil
	case err != nil:
		return c, err
	}
	if err = json.Unmarshal([]byte(raw), &c); err != nil {
		err = fmt.Errorf("network settings: %w", err)
	}
	return c, err
}

func InterfaceTypes(ctx context.Context, db *sql.DB) ([]int, error) {
	c, err := LoadConfig(ctx, db)
	return c.InterfaceTypes, err
}

// Store writes a reading for a switch. Roles and the active flag belong to
// the operator and are never touched here.
func Store(ctx context.Context, tx *sql.Tx, id int64, r *Reading, res *Result) error {
	d, at := r.Device, stamp(r.At)
	if _, err := tx.ExecContext(ctx, `UPDATE switches SET model = coalesce(nullif(?,''), model), serial = coalesce(nullif(?,''), serial), os = coalesce(nullif(?,''), os),
			os_version = coalesce(nullif(?,''), os_version), os_date = coalesce(nullif(?,''), os_date), supports_mau = coalesce(?, supports_mau),
			uptime_ticks = ?, engine_time = ?, engine_boots = ?, last_polled_at = ?, last_attempt_at = ?, last_poll_error = NULL WHERE id = ?`,
		d.Model, d.Serial, d.OS, d.OSVersion, d.OSDate, d.SupportsMAU, d.UptimeTicks, d.EngineTime, d.EngineBoots, at, at, id); err != nil {
		return err
	}
	have, changed, err := storedPorts(ctx, tx, id)
	if err != nil {
		return err
	}
	m := compare(have, r.Ports)
	update, err := tx.PrepareContext(ctx, `UPDATE switch_ports SET name = ?1, if_name = nullif(?2,''), if_alias = nullif(?3,''), if_index = ?4, speed_mbps = nullif(?5,0), mtu = nullif(?6,0), mac = nullif(?7,''),
		admin_state = nullif(?8,0), oper_state = nullif(?9,0), last_change_at = ?10, last_polled_at = ?11, lag_if_index = CASE WHEN ?12 THEN nullif(?13,0) ELSE lag_if_index END,
		mau = CASE WHEN ?14 THEN ?15 ELSE mau END, missing = 0 WHERE id = ?16`)
	if err != nil {
		return err
	}
	defer update.Close()
	write := func(port int64, p Port) error {
		mau, err := json.Marshal(p.MAU)
		if err != nil {
			return err
		}
		if p.MAU == nil {
			mau = []byte("{}")
		}
		_, err = update.ExecContext(ctx, p.Name, p.IfName, p.Alias, p.Index, p.SpeedMbps, p.MTU, p.MAC, p.Admin, p.Oper, lastChange(changed[port], p.LastChange), at,
			r.LAGKnown, p.LAG, d.SupportsMAU != nil, string(mau), port)
		return err
	}
	for port, p := range m.Update {
		if err := write(port, p); err != nil {
			return err
		}
	}
	for _, p := range m.Create {
		var port int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO switch_ports (switch_id, name) VALUES (?, ?) RETURNING id`, id, p.Name).Scan(&port); err != nil {
			return err
		}
		if err := write(port, p); err != nil {
			return err
		}
		res.Created = append(res.Created, port)
	}
	for _, port := range m.Missing {
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET missing = 1 WHERE id = ?`, port); err != nil {
			return err
		}
	}
	res.New, res.Updated, res.Missing = m.Create, len(m.Update), append(res.Missing, m.Missing...)
	res.Shift = m.Shift
	return saveShift(ctx, tx, id, m.Shift, at)
}

func storedPorts(ctx context.Context, tx *sql.Tx, id int64) ([]stored, map[int64]string, error) {
	rs, err := tx.QueryContext(ctx, `SELECT id, coalesce(if_index,0), name, coalesce(if_name,''), coalesce(last_change_at,'') FROM switch_ports WHERE switch_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()
	var have []stored
	changed := map[int64]string{}
	for rs.Next() {
		var s stored
		var at string
		if err := rs.Scan(&s.ID, &s.Index, &s.Name, &s.IfName, &at); err != nil {
			return nil, nil, err
		}
		have, changed[s.ID] = append(have, s), at
	}
	return have, changed, rs.Err()
}

// lastChange keeps the stored time when the new one differs by a minute or
// less: it is derived from two clocks and moves a little on every poll.
func lastChange(old string, now time.Time) any {
	if now.IsZero() {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, old); err == nil && t.Sub(now).Abs() <= time.Minute {
		return old
	}
	return stamp(now)
}

func saveShift(ctx context.Context, tx *sql.Tx, id int64, s *Shift, at string) error {
	if s == nil {
		_, err := tx.ExecContext(ctx, `UPDATE switches SET index_shift = NULL WHERE id = ?`, id)
		return err
	}
	s.DetectedAt = at
	if old, err := PendingShift(ctx, tx, id); err != nil {
		return err
	} else if old != nil && old.Token == s.Token {
		s.DetectedAt = old.DetectedAt
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE switches SET index_shift = ? WHERE id = ?`, string(b), id)
	return err
}

// PendingShift returns the renumbering that waits for a decision, or nil.
func PendingShift(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (*Shift, error) {
	var raw sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT index_shift FROM switches WHERE id = ?`, id).Scan(&raw); err != nil || !raw.Valid {
		return nil, err
	}
	s := &Shift{}
	return s, json.Unmarshal([]byte(raw.String), s)
}

// Follow says what a stored port means after a renumbering.
type Follow string

const (
	Names   Follow = "names"   // the port is the socket with this name; its number changed
	Numbers Follow = "numbers" // the port is this number; the device renamed it
)

// Resolve applies a decision about a renumbering. Shifting several ports by
// one would collide with the unique numbers on the way, so all are released
// before any is set.
func (s *Shift) Resolve(ctx context.Context, tx *sql.Tx, switchID int64, follow Follow) error {
	exec := func(set string, port int64, args ...any) error {
		_, err := tx.ExecContext(ctx, `UPDATE switch_ports SET `+set+` WHERE id = ? AND switch_id = ?`, append(args, port, switchID)...)
		return err
	}
	for _, c := range s.Changes {
		var err error
		switch {
		case follow == Numbers && c.NowDesc != "":
			err = exec(`name = ?, if_name = nullif(?,'')`, c.PortID, c.NowDesc, c.NowName)
		case follow == Numbers, c.Kind != ambiguous:
			err = exec(`if_index = NULL, missing = 1`, c.PortID)
		}
		if err != nil {
			return err
		}
	}
	for _, c := range s.Changes {
		if follow == Names && c.Kind == moved {
			if err := exec(`if_index = ?, missing = 0`, c.PortID, c.To); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE switches SET index_shift = NULL WHERE id = ?`, switchID)
	return err
}
