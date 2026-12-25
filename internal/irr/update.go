package irr

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/routerconf"
	"peerloom/internal/settings"
)

const (
	DefaultTimeout      = 2 * time.Minute
	DefaultRefreshHours = 6
	retryAfter          = time.Hour
	// A set that suddenly loses most of its entries is more often a registry
	// fault than a real change, and applying it would drop the member's routes.
	shrinkFloor = 20
	sampleSize  = 50
)

// Settings is stored as the JSON setting "irr".
type Settings struct {
	DefaultSourceID int64 `json:"defaultSourceId"` // for members that chose none; 0 for no default
	RefreshHours    int   `json:"refreshHours"`
}

// slots limits how many bgpq4 processes run at once in this process.
var slots = make(chan struct{}, 3)

type Updater struct {
	DB      *sql.DB
	Path    string        // empty means Locate
	Timeout time.Duration // of one query; zero means DefaultTimeout
	Now     func() time.Time
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now().UTC()
	}
	return time.Now().UTC()
}

func (u *Updater) timeout() time.Duration {
	if u.Timeout > 0 {
		return u.Timeout
	}
	return DefaultTimeout
}

const layout = "2006-01-02T15:04:05.000Z" // fixed width, so text order is time order

// Item is the outcome for one list. Code is "updated", "unchanged", "wiped",
// or the code of the Error that kept the stored list as it was.
type Item struct {
	Kind    string   `json:"kind"`
	Family  int      `json:"family"`
	Code    string   `json:"code"`
	Detail  string   `json:"detail,omitempty"`
	Entries int      `json:"entries"`
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	Dropped int      `json:"dropped"`
	New     []string `json:"new,omitempty"` // the first few, to show what changed
	Gone    []string `json:"gone,omitempty"`
}

func (i Item) Failed() bool {
	return i.Code != "updated" && i.Code != "unchanged" && i.Code != "wiped"
}

type Report struct {
	Items  []Item `json:"items"`
	Millis int64  `json:"millis"`
	Error  string `json:"error,omitempty"` // the run itself broke off
}

func (r Report) Failed() bool {
	for _, i := range r.Items {
		if i.Failed() {
			return true
		}
	}
	return r.Error != ""
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func setting(ctx context.Context, q querier, key string, into any) error {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), into); err != nil {
		return fmt.Errorf("%s settings: %w", key, err)
	}
	return nil
}

func LoadSettings(ctx context.Context, q querier) (Settings, error) {
	s := Settings{RefreshHours: DefaultRefreshHours}
	return s, setting(ctx, q, "irr", &s)
}

// Plan is what a member's lists should hold. A family is wanted when the
// member has a route-server session with IRR filtering for it.
type Plan struct {
	Member  int64
	ASN     int64
	Wanted  map[int]bool
	Source  bool // a registry is set for this member
	Queries map[string]Query
}

func listKey(kind string, family int) string { return kind + strconv.Itoa(family) }

const wanted = `EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE p.member_id = m.id AND pv.rs_client = 1 AND pv.irr_filter = 1 AND pv.ipv%d_enabled = 1)`

// LoadPlan mirrors which members the router configuration includes.
func LoadPlan(ctx context.Context, q querier, member int64, now time.Time) (*Plan, error) {
	today, err := settings.Day(ctx, q, now)
	if err != nil {
		return nil, err
	}
	set, conf := Settings{}, routerconf.DefaultSettings()
	if err := setting(ctx, q, "irr", &set); err != nil {
		return nil, err
	}
	if err := setting(ctx, q, "routing", &conf); err != nil {
		return nil, err
	}
	p := &Plan{Member: member, Wanted: map[int]bool{}, Queries: map[string]Query{}}
	var v4, v6, host, sources sql.NullString
	var want4, want6 bool
	err = q.QueryRowContext(ctx, `SELECT m.asn, m.as_set_v4, m.as_set_v6, s.host, s.sources, `+fmt.Sprintf(wanted, 4)+`, `+fmt.Sprintf(wanted, 6)+`
		FROM members m LEFT JOIN irr_sources s ON s.id = coalesce(m.irr_source_id, ?2)
		WHERE m.id = ?1 AND `+current("?3"), member, set.DefaultSourceID, today).Scan(&p.ASN, &v4, &v6, &host, &sources, &want4, &want6)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail("not_current", "the member is suspended, has left or has no ASN")
	}
	if err != nil {
		return nil, err
	}
	p.Wanted[4], p.Wanted[6], p.Source = want4, want6, host.Valid
	own := "AS" + strconv.FormatInt(p.ASN, 10)
	object := map[int]string{4: own, 6: own}
	if s := strings.TrimSpace(v4.String); s != "" {
		object[4], object[6] = s, s
	}
	if s := strings.TrimSpace(v6.String); s != "" {
		object[6] = s
	}
	for family, limit := range map[int]int{4: conf.MaxLen4, 6: conf.MaxLen6} {
		base := Query{Family: family, Object: object[family], Host: host.String, Sources: sources.String}
		prefix, asn := base, base
		prefix.Kind, prefix.MaxLen, asn.Kind = Prefix, limit, ASN
		p.Queries[listKey(Prefix, family)], p.Queries[listKey(ASN, family)] = prefix, asn
	}
	return p, nil
}

func current(today string) string {
	return `m.asn IS NOT NULL AND m.status <> 'suspended' AND m.kind <> 'associate' AND (m.joined_on IS NULL OR m.joined_on <= ` + today + `) AND (m.left_on IS NULL OR m.left_on >= ` + today + `)`
}

var (
	ErrBusy = fail("busy", "")
	errLost = fail("interrupted", "another run took over")
)

// Job is a claimed member. Run must be called to give the claim back.
type Job struct {
	u      *Updater
	member int64
	owner  string
	force  bool
}

// Start claims the member, or returns ErrBusy while another run holds it.
// force accepts a list that shrank sharply.
func (u *Updater) Start(ctx context.Context, member int64, force bool) (*Job, error) {
	j := &Job{u: u, member: member, owner: rand.Text(), force: force}
	now := u.now()
	res, err := u.DB.ExecContext(ctx, `INSERT INTO irr_jobs (member_id, owner, lease_until, started_at) VALUES (?1,?2,?3,?4)
		ON CONFLICT (member_id) DO UPDATE SET owner = ?2, lease_until = ?3, started_at = ?4 WHERE lease_until IS NULL OR lease_until <= ?4 OR lease_until > ?5`,
		member, j.owner, j.lease(now), now.Format(layout), j.lease(now.Add(time.Hour))) // a clock that ran ahead wrote that
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, errors.Join(err, ErrBusy)
	}
	return j, nil
}

func (j *Job) lease(now time.Time) string {
	return now.Add(2*j.u.timeout() + time.Minute).Format(layout)
}

// renew also tells whether the claim is still ours after a long wait.
func (j *Job) renew(ctx context.Context) error {
	res, err := j.u.DB.ExecContext(ctx, `UPDATE irr_jobs SET lease_until = ? WHERE member_id = ? AND owner = ?`, j.lease(j.u.now()), j.member, j.owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errLost
	}
	return nil
}

// Cancel gives the claim back without a run.
func (j *Job) Cancel(ctx context.Context) {
	if _, err := j.u.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE irr_jobs SET owner = NULL, lease_until = NULL WHERE member_id = ? AND owner = ?`, j.member, j.owner); err != nil {
		slog.Error("IRR job not cancelled", "member", j.member, "err", err)
	}
}

// Run refreshes every list of the member. One failing list does not hold back
// the others.
func (j *Job) Run(ctx context.Context) Report {
	began := time.Now()
	r := Report{Items: []Item{}}
	if err := j.refresh(ctx, &r); err != nil {
		var e *Error
		if r.Error = "internal"; errors.As(err, &e) {
			r.Error = e.Code
		} else {
			slog.Error("IRR refresh broke off", "member", j.member, "err", err)
		}
	}
	r.Millis = time.Since(began).Milliseconds()
	b, _ := json.Marshal(r)
	// The claim must be returned even when the caller has given up.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := j.u.DB.ExecContext(end, `UPDATE irr_jobs SET owner = NULL, lease_until = NULL, finished_at = ?, report = ? WHERE member_id = ? AND owner = ?`, j.u.now().Format(layout), string(b), j.member, j.owner); err != nil {
		slog.Error("IRR job not closed", "member", j.member, "err", err)
	}
	return r
}

func (j *Job) refresh(ctx context.Context, r *Report) error {
	plan, err := LoadPlan(ctx, j.u.DB, j.member, j.u.now())
	if err != nil {
		return err
	}
	path := j.u.Path
	var missing error
	if path == "" {
		path, missing = Locate()
	}
	type reply struct {
		Answer
		err error
	}
	asked := map[string]reply{} // both families often share one ASN query
	for _, family := range []int{4, 6} {
		if !plan.Wanted[family] {
			items, err := j.wipe(ctx, family)
			if err != nil {
				return err
			}
			r.Items = append(r.Items, items...)
			continue
		}
		for _, kind := range []string{Prefix, ASN} {
			q := plan.Queries[listKey(kind, family)]
			got, done := asked[q.key()]
			switch {
			case done:
			case !plan.Source:
				got.err = fail("no_source", "")
			case missing != nil:
				got.err = missing
			default:
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				if got.err = j.renew(ctx); got.err == nil {
					got.Answer, got.err = Ask(ctx, path, q, j.u.timeout())
				}
				<-slots
				if ctx.Err() != nil {
					return ctx.Err()
				}
			}
			asked[q.key()] = got
			item, err := j.store(ctx, q, got.Answer, got.err)
			if err != nil {
				return err
			}
			r.Items = append(r.Items, item)
		}
	}
	return nil
}

func table(kind string) (name, column string) {
	if kind == ASN {
		return "irr_asns", "asn"
	}
	return "irr_prefixes", "prefix"
}

func (j *Job) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := j.u.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM irr_jobs WHERE member_id = ? AND owner = ?)`, j.member, j.owner).Scan(&held); err != nil {
		return err
	}
	if !held {
		return errLost
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// wipe clears a family that is no longer filtered, so old data cannot come
// back unnoticed when it is switched on again.
func (j *Job) wipe(ctx context.Context, family int) (items []Item, err error) {
	return items, j.tx(ctx, func(tx *sql.Tx) error {
		for _, kind := range []string{Prefix, ASN} {
			name, _ := table(kind)
			res, err := tx.ExecContext(ctx, `DELETE FROM `+name+` WHERE member_id = ? AND family = ?`, j.member, family)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				items = append(items, Item{Kind: kind, Family: family, Code: "wiped", Removed: int(n)})
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM irr_runs WHERE member_id = ? AND family = ?`, j.member, family)
		return err
	})
}

// store applies an answer, or records why the stored list was kept. Nothing is
// ever removed because of a failed or an empty answer.
func (j *Job) store(ctx context.Context, q Query, a Answer, cause error) (Item, error) {
	item := Item{Kind: q.Kind, Family: q.Family, Dropped: a.Dropped}
	name, column := table(q.Kind)
	now := j.u.now().Format(layout)
	err := j.tx(ctx, func(tx *sql.Tx) error {
		// The member may have changed its AS-SET while the registry was busy.
		plan, err := LoadPlan(ctx, tx, j.member, j.u.now())
		if err != nil {
			return err
		}
		if cur := plan.Queries[listKey(q.Kind, q.Family)]; cause == nil && (!plan.Wanted[q.Family] || cur.key() != q.key()) {
			cause = fail("changed", "the settings changed during the run")
		}
		old := map[string]bool{}
		rs, err := tx.QueryContext(ctx, `SELECT `+column+` FROM `+name+` WHERE member_id = ? AND family = ?`, j.member, q.Family)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var v string
			if err := rs.Scan(&v); err != nil {
				return err
			}
			old[v] = true
		}
		if err := rs.Err(); err != nil {
			return err
		}
		item.Entries = len(old)
		var added, gone []string
		for _, e := range a.Entries {
			if !old[e] {
				added = append(added, e)
			}
			delete(old, e)
		}
		for e := range old {
			gone = append(gone, e)
		}
		Sort(gone, q.Kind)
		switch {
		case cause != nil:
		case len(a.Entries) == 0:
			cause = fail("empty", "")
		case !j.force && len(gone) > shrinkFloor && len(a.Entries)*2 < item.Entries:
			cause = fail("shrunk", "%d > %d", item.Entries, len(a.Entries))
		}
		if cause != nil {
			var e *Error
			if !errors.As(cause, &e) {
				return cause
			}
			item.Code, item.Detail = e.Code, e.Detail
			_, err := tx.ExecContext(ctx, `INSERT INTO irr_runs (member_id, family, kind, attempted_at, error, detail, query) VALUES (?,?,?,?,?,?,?)
				ON CONFLICT DO UPDATE SET attempted_at = excluded.attempted_at, error = excluded.error, detail = excluded.detail, query = excluded.query`, j.member, q.Family, q.Kind, now, e.Code, e.Detail, q.key())
			return err
		}
		for _, change := range []struct {
			sql     string
			entries []string
			extra   []any
		}{{`INSERT INTO ` + name + ` (member_id, family, ` + column + `, first_seen) VALUES (?,?,?,?)`, added, []any{now}}, {`DELETE FROM ` + name + ` WHERE member_id = ? AND family = ? AND ` + column + ` = ?`, gone, nil}} {
			st, err := tx.PrepareContext(ctx, change.sql)
			if err != nil {
				return err
			}
			defer st.Close()
			for _, e := range change.entries {
				var v any = e
				if q.Kind == ASN {
					v, _ = strconv.ParseInt(e, 10, 64)
				}
				if _, err := st.ExecContext(ctx, append([]any{j.member, q.Family, v}, change.extra...)...); err != nil {
					return err
				}
			}
		}
		item.Code, item.Entries, item.Added, item.Removed = "unchanged", len(a.Entries), len(added), len(gone)
		if len(added)+len(gone) > 0 {
			item.Code = "updated"
		}
		item.New, item.Gone = added[:min(len(added), sampleSize)], gone[:min(len(gone), sampleSize)]
		_, err = tx.ExecContext(ctx, `INSERT INTO irr_runs (member_id, family, kind, attempted_at, succeeded_at, query, entries) VALUES (?1,?2,?3,?4,?4,?5,?6)
			ON CONFLICT DO UPDATE SET attempted_at = ?4, succeeded_at = ?4, error = NULL, detail = NULL, query = ?5, entries = ?6`, j.member, q.Family, q.Kind, now, q.key(), len(a.Entries))
		return err
	})
	return item, err
}
