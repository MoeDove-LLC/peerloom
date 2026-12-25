package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"time"

	"peerloom/internal/cloudflare"
	"peerloom/internal/jobs"
)

const ptrJob = "ptr-records"

// ptrPause lies between two runs, so that many changes in a row become one run.
var ptrPause = 30 * time.Second

// PTRJobs bring the records at Cloudflare in step. Changes of host names ask
// for a run at once, see migration 0048.
func (a *API) PTRJobs() []jobs.Job {
	return []jobs.Job{{Name: ptrJob, When: jobs.Every(6 * time.Hour), Timeout: 30 * time.Minute, Run: a.ptrJob}}
}

// ptrSettings is the row "ptr" of the settings.
type ptrSettings struct {
	TokenEnc string `json:"tokenEnc,omitempty"`
	TTL      int    `json:"ttl"` // seconds, 1 for automatic
}

// PTRTokenPlace is what the token is sealed for.
const PTRTokenPlace = "settings:ptr:token"

var (
	errPTRBusy  = errors.New("another comparison with Cloudflare is under way")
	errPTROff   = errors.New("no token for Cloudflare is stored")
	errPTRToken = errors.New("the stored token for Cloudflare cannot be read, because the secret key was changed; enter it again")
)

func ptrLoadSettings(ctx context.Context, q portsQuerier) (s ptrSettings, err error) {
	s.TTL = 1
	var raw string
	err = q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'ptr'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	}
	return s, err
}

// ptrClient is ready to ask Cloudflare.
func (a *API) ptrClient(ctx context.Context) (*cloudflare.Client, ptrSettings, error) {
	s, err := ptrLoadSettings(ctx, a.DB)
	if err != nil {
		return nil, s, err
	}
	if s.TokenEnc == "" {
		return nil, s, errPTROff
	}
	token, err := a.Box.Open(PTRTokenPlace, s.TokenEnc)
	if err != nil {
		return nil, s, errPTRToken
	}
	return &cloudflare.Client{Token: token, Via: a.Cloudflare, Calls: 300}, s, nil
}

const (
	ptrLease = time.Minute
	// Its end also tells whose lease it is, so it is exact.
	ptrLeaseTime = "2006-01-02T15:04:05.000000000Z"
	// An end that no clock running right could have written does not count.
	ptrLeased = `(coalesce(lease_until, '') >= ?1 AND lease_until <= ?2)`
)

// ptrHold keeps everybody else, also a command on the shell, from comparing at
// the same time. Two at once would undo what the other notes. held ends when the
// lease is lost, after a long sleep of the machine for example.
func (a *API) ptrHold(ctx context.Context) (held context.Context, release func(), err error) {
	stamp := func(in time.Duration) string { return platformNow().Add(in).Format(ptrLeaseTime) }
	mine := stamp(ptrLease)
	res, err := a.DB.ExecContext(ctx, `UPDATE ptr_state SET lease_until = ?3 WHERE NOT `+ptrLeased, stamp(0), stamp(2*ptrLease), mine)
	if err != nil {
		return nil, nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, nil, errors.Join(err, errPTRBusy)
	}
	held, lost := context.WithCancel(ctx)
	stop, stopped, free := make(chan struct{}), make(chan struct{}), context.WithoutCancel(ctx)
	// put writes another end while the lease is ours.
	put := func(end any) (still bool, err error) {
		res, err := a.DB.ExecContext(free, `UPDATE ptr_state SET lease_until = ? WHERE lease_until = ?`, end, mine)
		if err != nil {
			slog.WarnContext(free, "changing the lease for PTR records", "err", err)
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	}
	go func() {
		defer close(stopped)
		tick := time.NewTicker(ptrLease / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				next := stamp(ptrLease)
				still, err := put(next)
				if err != nil {
					continue
				}
				if !still {
					slog.WarnContext(free, "another run took over the PTR records")
					lost()
					return
				}
				mine = next
			}
		}
	}()
	return held, func() {
		close(stop)
		<-stopped
		lost()
		put(nil)
	}, nil
}

// ptrView reads from one state of the database, also while others change it.
func (a *API) ptrView(ctx context.Context, read func(*sql.Tx) error) error {
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(tx)
}

// ptrLoad reads the subnets that are switched on, with what they want and what
// is ours.
func ptrLoad(ctx context.Context, q portsQuerier) ([]*ptrSubnet, error) {
	rs, err := q.QueryContext(ctx, `SELECT p.id, coalesce(p.vlan_id, 0), p.family, coalesce(v.name, p.vlan), coalesce(s.prefix, p.prefix), s.prefix IS NOT NULL, p.ending, p.problem, p.detail
		FROM ptr_subnets p LEFT JOIN vlans v ON v.id = p.vlan_id LEFT JOIN subnets s ON s.vlan_id = p.vlan_id AND s.family = p.family ORDER BY p.id`)
	all, err := collect(rs, err, func(rs *sql.Rows, x **ptrSubnet) error {
		s, there := &ptrSubnet{}, false
		if err := rs.Scan(&s.id, &s.vlanID, &s.family, &s.vlan, &s.text, &there, &s.ending, &s.problem, &s.detail); err != nil {
			return err
		}
		if there && !s.ending {
			if s.prefix, err = netip.ParsePrefix(s.text); err != nil {
				return err
			}
		}
		*x = s
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, s := range all {
		if s.problem == "overlap" {
			s.problem, s.detail = "", ""
		}
		for _, o := range all[:i] {
			// The one that came first decides about the addresses both have.
			if s.problem != "overlap" && s.prefix.IsValid() && o.prefix.IsValid() && o.prefix.Overlaps(s.prefix) {
				s.problem, s.detail = "overlap", o.vlan+" "+o.text
			}
		}
		if err := s.load(ctx, q); err != nil {
			return nil, err
		}
	}
	rs, err = q.QueryContext(ctx, `SELECT id, subnet_id, address, zone_id, zone, coalesce(record_id, ''), content, made, may_go FROM ptr_records ORDER BY id`)
	if _, err = collect(rs, err, func(rs *sql.Rows, _ *int) error {
		r, of, text := &ptrRecord{}, int64(0), ""
		if err := rs.Scan(&r.id, &of, &text, &r.zoneID, &r.zone, &r.recordID, &r.content, &r.made, &r.mayGo); err != nil {
			return err
		}
		if r.address, err = netip.ParseAddr(text); err != nil {
			return err
		}
		// An address can move from one subnet to another, with its record.
		i := slices.IndexFunc(all, func(s *ptrSubnet) bool { return s.id == of })
		if now := slices.IndexFunc(all, func(s *ptrSubnet) bool { return s.kept() && s.prefix.Contains(r.address) }); now >= 0 && all[i].problem != "overlap" {
			i = now
		}
		all[i].ours = append(all[i].ours, r)
		return nil
	}); err != nil {
		return nil, err
	}
	return all, nil
}

// load reads the host names of the addresses in the subnet, and what was
// decided about them.
func (s *ptrSubnet) load(ctx context.Context, q portsQuerier) error {
	s.want, s.misfit, s.choices, s.refused = map[netip.Addr]string{}, map[netip.Addr]ptrWant{}, map[netip.Addr]ptrChoice{}, map[netip.Addr]string{}
	if !s.kept() {
		return nil
	}
	names, err := dnsNames(ctx, q, s.vlanID, s.family)
	if err != nil {
		return err
	}
	for _, x := range names {
		ip, err := netip.ParseAddr(x.Address)
		switch {
		case err != nil:
			return err
		case !s.prefix.Contains(ip):
			s.misfit[ip] = ptrWant{x.Hostname, "outside"}
		case !dnsUsable(x.Hostname):
			s.misfit[ip] = ptrWant{x.Hostname, "bad_name"}
		default:
			s.want[ip] = x.Hostname
		}
	}
	rs, err := q.QueryContext(ctx, `SELECT address, choice = 'take', there FROM ptr_choices WHERE subnet_id = ?`, s.id)
	_, err = collect(rs, err, func(rs *sql.Rows, _ *int) error {
		var text, there string
		var c ptrChoice
		if err := rs.Scan(&text, &c.take, &there); err != nil {
			return err
		}
		ip, err := netip.ParseAddr(text)
		if err == nil {
			err = json.Unmarshal([]byte(there), &c.there)
		}
		s.choices[ip] = c
		return err
	})
	if err != nil {
		return err
	}
	rs, err = q.QueryContext(ctx, `SELECT address, here FROM ptr_findings WHERE subnet_id = ? AND reason = 'refused'`, s.id)
	_, err = collect(rs, err, func(rs *sql.Rows, _ *int) error {
		var text, here string
		if err := rs.Scan(&text, &here); err != nil {
			return err
		}
		ip, err := netip.ParseAddr(text)
		s.refused[ip] = here
		return err
	})
	return err
}

// ptrOutcome sums up a run.
type ptrOutcome struct {
	subnets                      []*ptrSubnet
	added, changed, removed      int
	taken, failed, held, waiting int
	conflicts, same              int
	moved                        bool     // the zone was no longer as it was listed
	names                        []string // of the first few that changed
}

// ptrLook asks Cloudflare what is there and compares. It changes nothing, here
// or there.
func (a *API) ptrLook(ctx context.Context, c *cloudflare.Client, set ptrSettings, all []*ptrSubnet) ([]cloudflare.Zone, error) {
	zones, err := c.Zones(ctx)
	if err != nil {
		return nil, ptrWhy(ctx, c, err)
	}
	zones = slices.DeleteFunc(zones, func(z cloudflare.Zone) bool { return !strings.HasSuffix(z.Name, ".arpa") })
	needed := map[string]bool{}
	noted, frozen := map[[2]string]bool{}, map[netip.Addr]string{}
	for _, s := range all {
		if s.kept() {
			for _, p := range ptrPieces(s.prefix) {
				if z, ok := ptrZone(zones, ptrZoneName(p)); ok {
					needed[z.ID] = true
				}
			}
			// The closest zone can also be one inside such a piece.
			for ip := range s.want {
				if z, ok := ptrZone(zones, ptrName(ip)); ok {
					needed[z.ID] = true
				}
			}
		}
		for _, r := range s.ours {
			needed[r.zoneID] = true
			if r.recordID != "" {
				noted[[2]string{r.zoneID, r.recordID}] = true
			}
			if s.problem == "overlap" {
				frozen[r.address] = s.vlan + " " + s.text
			}
		}
	}
	there := ptrThere{}
	for _, z := range zones {
		if !needed[z.ID] {
			continue
		}
		list, err := c.Pointers(ctx, z.ID)
		if e := (*cloudflare.Error)(nil); errors.As(err, &e) && e.Code == "denied" {
			err = &cloudflare.Error{Code: "no_read", Detail: z.Name + ": " + e.Detail}
		}
		if err != nil {
			return zones, err
		}
		there[z.ID] = map[netip.Addr][]cloudflare.Record{}
		for _, r := range list {
			if ip, ok := ptrAddress(r.Name); ok {
				there[z.ID][ip] = append(there[z.ID][ip], r)
			}
		}
	}
	for _, s := range all {
		ptrCompare(s, zones, there, noted, frozen, set.TTL)
		if s.kept() {
			s.problem, s.detail = ptrProblem(ptrZonesFor(zones, s.prefix))
		} else if s.problem != "overlap" {
			s.problem, s.detail = "", ""
		}
	}
	return zones, nil
}

// ptrWhy finds out why the token may not see zones.
func ptrWhy(ctx context.Context, c *cloudflare.Client, err error) error {
	e := (*cloudflare.Error)(nil)
	if !errors.As(err, &e) || e.Code != "denied" {
		return err
	}
	status, _, bad := c.Verify(ctx)
	switch {
	case cloudflare.Code(bad) == "denied":
		return &cloudflare.Error{Code: "token_wrong", Detail: e.Detail}
	case bad != nil:
		return e
	case status == "disabled", status == "expired":
		return &cloudflare.Error{Code: "token_" + status, Detail: e.Detail}
	}
	return &cloudflare.Error{Code: "no_zone_right", Detail: e.Detail}
}

// ptrRun compares all subnets and, with apply, brings the records in step. The
// caller holds the lease. patience is how long it may wait, in all, when
// Cloudflare wants a pause; a person at a page is told instead.
func (a *API) ptrRun(ctx context.Context, c *cloudflare.Client, set ptrSettings, patience time.Duration, apply bool) (out ptrOutcome, err error) {
	// What was done there has to be stored here, also while the server shuts down.
	save := context.WithoutCancel(ctx)
	answered := func(zones []cloudflare.Zone, err error) error {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil // the server stops, which says nothing about Cloudflare
		}
		return a.ptrAnswered(save, zones, err)
	}
	for looks := 1; ; {
		if err = a.ptrView(ctx, func(tx *sql.Tx) (err error) { out.subnets, err = ptrLoad(ctx, tx); return err }); err != nil || len(out.subnets) == 0 {
			break // with nothing switched on, nobody is asked
		}
		out.moved = false
		var zones []cloudflare.Zone
		zones, err = a.ptrLook(ctx, c, set, out.subnets)
		err = errors.Join(err, answered(zones, err))
		seen := err == nil
		if seen {
			if apply {
				err = a.ptrApply(ctx, c, set, &out)
			}
			if e := a.ptrStore(save, &out, apply); e != nil {
				err = errors.Join(err, e)
				break
			}
		}
		e := (*cloudflare.Error)(nil)
		if known := errors.As(err, &e); ctx.Err() != nil {
			break
		} else if known && e.Code == "busy" && e.Retry <= patience {
			// What was seen before the pause may be old after it, so it begins again.
			patience -= e.Retry
			select {
			case <-ctx.Done():
			case <-time.After(e.Retry):
			}
			continue
		} else if looks == 3 || !seen || !out.moved && (!known || !e.Unclear()) {
			break
		}
		// When no answer came to a change, nobody knows whether it was made, and a
		// refusal can mean that somebody was faster. Look again instead of sending
		// it again.
		looks++
	}
	if err != nil {
		err = errors.Join(err, answered(nil, err))
	} else if apply && len(out.subnets) > 0 {
		_, err = a.DB.ExecContext(save, `UPDATE ptr_state SET ran_at = ? WHERE id = 1`, platformStamp(platformNow()))
	}
	return out, errors.Join(err, a.ptrLog(save, &out))
}

// ptrAnswered remembers for the page how Cloudflare answered, and which zones
// it listed.
func (a *API) ptrAnswered(ctx context.Context, zones []cloudflare.Zone, failed error) error {
	problem, detail := "", ""
	if e := (*cloudflare.Error)(nil); errors.As(failed, &e) {
		problem, detail = e.Code, e.Detail
	} else if failed != nil {
		return nil
	}
	list := any(nil)
	if zones != nil {
		b, err := json.Marshal(zones)
		if err != nil {
			return err
		}
		list = string(b)
	}
	_, err := a.DB.ExecContext(ctx, `UPDATE ptr_state SET asked_at = ?, problem = ?, detail = ?, zones = coalesce(?, zones) WHERE id = 1`, platformStamp(platformNow()), problem, detail, list)
	return err
}

// ptrApply makes the changes that ptrCompare found, zone by zone.
func (a *API) ptrApply(ctx context.Context, c *cloudflare.Client, set ptrSettings, out *ptrOutcome) error {
	// Room before anything new. A record of others goes last, when the one that
	// takes its place is there.
	order := []string{"remove", "change", "add", "clear"}
	zones, todo, again := []string{}, map[string][]*ptrTodo{}, [][]*ptrTodo{}
	for _, s := range out.subnets {
		if err := a.ptrNote(ctx, s, out); err != nil {
			return err
		}
		for _, f := range s.found {
			list := slices.DeleteFunc(slices.Clone(f.todo), func(t *ptrTodo) bool { return t.kind == "take" })
			if len(list) == 0 {
				continue
			}
			if name, ok := s.refused[f.addr]; ok && name == f.here && f.here != "" {
				again = append(again, list)
				continue
			}
			zone := list[0].zone.ID
			if todo[zone] == nil {
				zones = append(zones, zone)
			}
			todo[zone] = append(todo[zone], list...)
		}
	}
	full, denied := map[string]bool{}, error(nil)
	for _, zone := range zones {
		list := todo[zone]
		slices.SortStableFunc(list, func(x, y *ptrTodo) int { return slices.Index(order, x.kind) - slices.Index(order, y.kind) })
		for part := range slices.Chunk(list, cloudflare.PerCall) {
			err := a.ptrSend(ctx, c, set, zone, part, full, out)
			if cloudflare.Code(err) == "no_write" {
				denied = err // the other zones can still be served
				break
			}
			if err != nil {
				return err
			}
		}
	}
	// Those refused the last time come after everybody else, a few at once and
	// never the same ones first, or they would use up what a run may ask for.
	rand.Shuffle(len(again), func(i, j int) { again[i], again[j] = again[j], again[i] })
	for _, list := range again[:min(len(again), ptrTries)] {
		if err := a.ptrSend(ctx, c, set, list[0].zone.ID, list, full, out); err != nil {
			return errors.Join(denied, err)
		}
	}
	return denied
}

// ptrTries is how many records that were refused before are tried again in a run.
const ptrTries = 30

// ptrNote stores what the comparison found out about our records without a
// change there: those that are gone, those taken over, and the ids of those
// whose answer was lost.
func (a *API) ptrNote(ctx context.Context, s *ptrSubnet, out *ptrOutcome) error {
	return a.tx(ctx, func(tx *sql.Tx) error {
		for _, r := range s.ours {
			var err error
			if r.lost {
				_, err = tx.ExecContext(ctx, `DELETE FROM ptr_records WHERE id = ?`, r.id)
			} else {
				_, err = tx.ExecContext(ctx, `UPDATE ptr_records SET subnet_id = ?1, record_id = nullif(?2, ''), may_go = iif(?4, 0, may_go) WHERE id = ?3 AND (subnet_id <> ?1 OR record_id IS NOT nullif(?2, '') OR ?4 AND may_go)`, s.id, r.recordID, r.id, r.wanted)
			}
			if err != nil {
				return err
			}
		}
		for _, f := range s.found {
			for _, t := range f.todo {
				if t.kind != "take" {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO ptr_records (subnet_id, address, zone_id, zone, record_id, content, made) VALUES (?,?,?,?,?,?,?)`, s.id, f.addr.String(), t.zone.ID, t.zone.Name, t.record, t.content, t.marked); err != nil {
					return err
				}
				t.done = true
				out.taken++
				out.name(f)
			}
		}
		return nil
	})
}

func (o *ptrOutcome) name(f *ptrFinding) {
	if n := f.addr.String(); len(o.names) < 5 && !slices.Contains(o.names, n) {
		o.names = append(o.names, n)
	}
}

// ptrSend makes a part of the changes in one zone. Cloudflare makes all or
// none, so when it refuses, halves are tried until those at fault stand alone.
func (a *API) ptrSend(ctx context.Context, c *cloudflare.Client, set ptrSettings, zone string, part []*ptrTodo, full map[string]bool, out *ptrOutcome) error {
	rest := []*ptrTodo{}
	for _, t := range part {
		if t.kind == "clear" && t.finding.state == "failed" {
			continue // nothing took its place
		}
		if t.kind != "add" || !full[zone] {
			rest = append(rest, t)
		} else if err := a.ptrUnsent(ctx, t, "full", ""); err != nil { // another attempt would only use up requests
			return err
		}
	}
	part = rest
	if len(part) == 0 {
		return nil
	}
	var b cloudflare.Batch
	for _, t := range part {
		r := cloudflare.Record{ID: t.record}
		if t.kind == "add" || t.kind == "change" {
			r.Content, r.TTL, r.Comment = t.content, set.TTL, ptrMark
		}
		switch t.kind {
		case "add":
			r.Type, r.Name = "PTR", ptrName(t.finding.addr)
			b.Posts = append(b.Posts, r)
		case "change":
			b.Patches = append(b.Patches, r)
		default:
			b.Deletes = append(b.Deletes, r)
		}
	}
	if err := a.ptrBefore(ctx, part); err != nil {
		return err
	}
	done, err := c.Change(ctx, zone, b)
	e := (*cloudflare.Error)(nil)
	if errors.As(err, &e) && (e.Code == "refused" || e.Code == "full") {
		if len(part) > 1 {
			half := len(part) / 2
			if err := a.ptrSend(ctx, c, set, zone, part[:half], full, out); err != nil {
				return err
			}
			return a.ptrSend(ctx, c, set, zone, part[half:], full, out)
		}
		t := part[0]
		if e.Gone && (t.kind == "remove" || t.kind == "clear") {
			return a.ptrAfter(ctx, part, done, out) // somebody was faster
		}
		full[zone] = full[zone] || e.Code == "full" && t.kind == "add"
		out.moved = out.moved || e.Gone || e.Twin
		return a.ptrUnsent(ctx, t, e.Code, e.Detail)
	}
	if e != nil && e.Code == "denied" {
		return &cloudflare.Error{Code: "no_write", Detail: part[0].zone.Name + ": " + e.Detail}
	}
	if err != nil {
		return err
	}
	return a.ptrAfter(context.WithoutCancel(ctx), part, done, out)
}

// ptrUnsent takes back the note about a record that was not added.
func (a *API) ptrUnsent(ctx context.Context, t *ptrTodo, reason, detail string) error {
	t.finding.fail(reason, detail)
	if t.kind != "add" || t.ours == nil {
		return nil
	}
	_, err := a.DB.ExecContext(ctx, `DELETE FROM ptr_records WHERE id = ?`, t.ours.id)
	t.ours = nil
	return err
}

// ptrBefore notes new records before they are sent, because the answer can get
// lost on its way.
func (a *API) ptrBefore(ctx context.Context, part []*ptrTodo) error {
	return a.tx(ctx, func(tx *sql.Tx) error {
		for _, t := range part {
			if t.kind != "add" || t.ours != nil {
				continue
			}
			r := &ptrRecord{address: t.finding.addr, zoneID: t.zone.ID, zone: t.zone.Name, content: t.content, made: true}
			if err := tx.QueryRowContext(ctx, `INSERT INTO ptr_records (subnet_id, address, zone_id, zone, content) VALUES (?,?,?,?,?) RETURNING id`, t.finding.subnet, r.address.String(), r.zoneID, r.zone, r.content).Scan(&r.id); err != nil {
				return err
			}
			t.ours = r
		}
		return nil
	})
}

// ptrAfter stores the changes that were made.
func (a *API) ptrAfter(ctx context.Context, part []*ptrTodo, done cloudflare.Batch, out *ptrOutcome) error {
	return a.tx(ctx, func(tx *sql.Tx) error {
		for _, t := range part {
			var err error
			name := ptrName(t.finding.addr)
			switch t.kind {
			case "add":
				// Without its id in the answer, the next comparison finds it.
				for _, r := range done.Posts {
					if strings.EqualFold(r.Name, name) && ptrSame(strings.TrimSuffix(r.Content, "."), t.content) {
						_, err = tx.ExecContext(ctx, `UPDATE ptr_records SET record_id = ? WHERE id = ?`, r.ID, t.ours.id)
					}
				}
			case "change":
				if t.ours != nil {
					_, err = tx.ExecContext(ctx, `UPDATE ptr_records SET content = ?, made = 1 WHERE id = ?`, t.content, t.ours.id)
				} else {
					_, err = tx.ExecContext(ctx, `INSERT INTO ptr_records (subnet_id, address, zone_id, zone, record_id, content) VALUES (?,?,?,?,?,?)`, t.finding.subnet, t.finding.addr.String(), t.zone.ID, t.zone.Name, t.record, t.content)
				}
			case "remove":
				_, err = tx.ExecContext(ctx, `DELETE FROM ptr_records WHERE id = ?`, t.ours.id)
			}
			if err != nil {
				return err
			}
		}
		for _, t := range part {
			t.done = true
			out.name(t.finding)
			switch t.kind {
			case "add":
				out.added++
			case "change":
				out.changed++
			default:
				out.removed++
			}
		}
		return nil
	})
}

// ptrStore writes the findings for the pages and ends what is over.
func (a *API) ptrStore(ctx context.Context, out *ptrOutcome, applied bool) error {
	now := platformStamp(platformNow())
	out.failed, out.held, out.waiting, out.conflicts, out.same = 0, 0, 0, 0, 0
	return a.tx(ctx, func(tx *sql.Tx) error {
		for _, s := range out.subnets {
			type earlier struct{ here, state, reason, detail, since string }
			was := map[string]earlier{} // by address and host name
			rs, err := tx.QueryContext(ctx, `SELECT address, here, state, reason, detail, since FROM ptr_findings WHERE subnet_id = ?`, s.id)
			if _, err := collect(rs, err, func(rs *sql.Rows, _ *int) error {
				var ip string
				var x earlier
				err := rs.Scan(&ip, &x.here, &x.state, &x.reason, &x.detail, &x.since)
				was[ip+" "+x.here] = x
				return err
			}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ptr_findings WHERE subnet_id = ?`, s.id); err != nil {
				return err
			}
			for _, f := range s.found {
				open := slices.ContainsFunc(f.todo, func(t *ptrTodo) bool { return !t.done })
				if applied && !open && len(f.todo) > 0 && f.state == "waiting" {
					if f.here == "" {
						continue // removed
					}
					f.state, f.step, f.there = "ok", "", nil
				} else if !applied && f.state == "ok" && open {
					f.state = "waiting" // to be taken over: nothing changes at Cloudflare, but it is not ours yet
				}
				before := was[f.addr.String()+" "+f.here]
				if open && f.state == "waiting" && (before.reason == "refused" || before.reason == "full") {
					// Nobody tried again yet, so the last answer still stands.
					f.fail(before.reason, before.detail)
				}
				switch f.state {
				case "ok":
					out.same++
				case "failed":
					out.failed++
				case "conflict":
					out.conflicts++
				case "waiting":
					if out.waiting++; f.reason == "held" {
						out.held++
					}
				}
				at := now
				if before.state == f.state && before.reason == f.reason {
					at = before.since
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO ptr_findings (subnet_id, address, state, step, here, there, reason, detail, since, record) VALUES (?,?,?,?,?,?,?,?,?,nullif(?, 0))`,
					s.id, f.addr.String(), f.state, f.step, f.here, ptrList(f.there), f.reason, f.detail, at, f.record); err != nil {
					return err
				}
				if c, ok := s.choices[f.addr]; ok && (c.take && applied && !open || !slices.Equal(c.there, f.there) && f.state != "left") {
					if _, err := tx.ExecContext(ctx, `DELETE FROM ptr_choices WHERE subnet_id = ? AND address = ? AND there = ?`, s.id, f.addr.String(), ptrList(c.there)); err != nil {
						return err
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ptr_choices WHERE subnet_id = ?1 AND address NOT IN (SELECT address FROM ptr_findings WHERE subnet_id = ?1)`, s.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE ptr_subnets SET vlan = ?1, prefix = ?2, problem_since = CASE ?3 WHEN '' THEN NULL WHEN problem THEN coalesce(problem_since, ?5) ELSE ?5 END, problem = ?3, detail = ?4, compared_at = ?5 WHERE id = ?6`,
				s.vlan, s.text, s.problem, s.detail, now, s.id); err != nil {
				return err
			}
			if !s.prefix.IsValid() && s.problem != "overlap" {
				// Switched off, or without a VLAN or subnet: over once nothing of it is left
				// there, unless somebody has switched it on again meanwhile.
				if _, err := tx.ExecContext(ctx, `DELETE FROM ptr_subnets WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM ptr_records WHERE subnet_id = ?1)
					AND (ending = 1 OR NOT EXISTS (SELECT 1 FROM subnets WHERE vlan_id = ptr_subnets.vlan_id AND family = ptr_subnets.family))`, s.id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ptrLog writes one entry for a run that changed something.
func (a *API) ptrLog(ctx context.Context, out *ptrOutcome) error {
	said := map[string]int{"recordsAdded": out.added, "recordsChanged": out.changed, "recordsRemoved": out.removed, "recordsTaken": out.taken}
	changes, total := map[string][2]any{}, 0
	for k, n := range said {
		if total += n; n > 0 {
			changes[k] = [2]any{nil, n}
		}
	}
	if total == 0 {
		return nil
	}
	auditSeen("ptr", said)
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	names := strings.Join(out.names, ", ")
	if total > len(out.names) {
		names += " …"
	}
	// The scheduler works for nobody in particular.
	_, err = a.DB.ExecContext(ctx, `INSERT INTO audit_log (action, entity, summary, changes) VALUES ('sync', 'ptr', ?, ?)`, names, string(b))
	return err
}

// ptrJob is the scheduled run.
func (a *API) ptrJob(ctx context.Context) (string, error) {
	var on bool
	var last string
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ptr_subnets), coalesce((SELECT asked_at FROM ptr_state WHERE (SELECT requested_by FROM job_runs WHERE job = ? ORDER BY id DESC LIMIT 1) IS NULL), '')`, ptrJob).Scan(&on, &last); err != nil || !on {
		return jobs.Say("ptr_off"), err
	}
	if at, err := time.Parse(time.RFC3339, last); err == nil { // nobody is waiting for it
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(min(ptrPause, at.Add(ptrPause).Sub(platformNow()))):
		}
	}
	out, err := a.ptrSync(ctx, 10*time.Minute)
	if errors.Is(err, errPTRBusy) {
		return jobs.Say("ptr_busy"), jobs.Sooner(ctx, a.DB, ptrJob, time.Now().Add(time.Minute))
	}
	e := (*cloudflare.Error)(nil)
	if errors.As(err, &e) && ctx.Err() == nil {
		// The first attempts follow soon, later ones take their time.
		var before int
		if err := a.DB.QueryRowContext(ctx, `SELECT coalesce(max(failures), 0) FROM jobs WHERE name = ?`, ptrJob).Scan(&before); err != nil {
			return "", err
		}
		wait := max(5*time.Minute<<min(before, 6), e.Retry)
		if e.Code == "spent" {
			wait = 5 * time.Minute
		}
		if err := jobs.Sooner(ctx, a.DB, ptrJob, time.Now().Add(wait)); err != nil {
			return "", err
		}
		if e.Code == "spent" {
			return ptrSaid(out), nil // the rest waits for the next run
		}
	}
	if err == nil && out.failed > 0 {
		err = jobs.Sooner(ctx, a.DB, ptrJob, time.Now().Add(time.Hour))
	}
	return ptrSaid(out), ptrFailure(err)
}

func ptrSaid(o ptrOutcome) string {
	return jobs.Say("ptr_synced", "same", o.same, "added", o.added, "changed", o.changed, "removed", o.removed, "taken", o.taken, "failed", o.failed, "conflicts", o.conflicts, "held", o.held)
}

// ptrFailure gives a failure its words for the page of the jobs.
func ptrFailure(err error) error {
	e := (*cloudflare.Error)(nil)
	switch {
	case errors.Is(err, errPTROff):
		return jobs.Fail("ptr_no_token", err, "")
	case errors.Is(err, errPTRToken):
		return jobs.Fail("ptr_token_lost", err, "")
	case !errors.As(err, &e):
		return err
	}
	switch e.Code {
	case "token_wrong", "denied":
		return jobs.Fail("ptr_token_wrong", err, e.Detail)
	case "token_disabled":
		return jobs.Fail("ptr_token_disabled", err, e.Detail)
	case "token_expired":
		return jobs.Fail("ptr_token_expired", err, e.Detail)
	case "no_zone_right", "no_read", "no_write":
		return jobs.Fail("ptr_no_right", err, e.Detail)
	case "busy":
		return jobs.Fail("ptr_throttled", err, e.Detail)
	case "unreachable":
		return jobs.Fail("ptr_unreachable", err, e.Detail)
	}
	return jobs.Fail("ptr_trouble", err, e.Detail)
}

// ptrSync takes the lease and brings everything in step.
func (a *API) ptrSync(ctx context.Context, patience time.Duration) (out ptrOutcome, err error) {
	return a.ptrWork(ctx, patience, true)
}

func (a *API) ptrWork(ctx context.Context, patience time.Duration, apply bool) (out ptrOutcome, err error) {
	c, set, err := a.ptrClient(ctx)
	if err != nil {
		return out, err
	}
	held, release, err := a.ptrHold(ctx)
	if err != nil {
		return out, err
	}
	defer release()
	return a.ptrRun(held, c, set, patience, apply)
}
