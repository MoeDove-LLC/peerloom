package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/cloudflare"
	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
)

// The page about PTR records at Cloudflare. Reading it shows what the last
// comparison found; only the buttons on it ask Cloudflare.

func (a *API) ptrRoutes(operator chi.Router) {
	handle(operator, "GET", "/ptr", a.ptrPage)
	handle(operator, "PUT", "/ptr/settings", a.ptrSaveSettings)
	handle(operator, "POST", "/ptr/test", a.ptrTest)
	handle(operator, "POST", "/ptr/plan", a.ptrPlan)
	handle(operator, "POST", "/ptr/compare", a.ptrCompareNow)
	handle(operator, "POST", "/ptr/sync", a.ptrSyncNow)
	handle(operator, "POST", "/ptr/subnets", a.ptrOn)
	handle(operator, "POST", "/ptr/subnets/{id}/off", a.ptrOff)
	handle(operator, "POST", "/ptr/subnets/{id}/deletions", a.ptrDeletions)
	handle(operator, "GET", "/ptr/records", a.ptrRecords)
	handle(operator, "POST", "/ptr/choices", a.ptrChoose)
	handle(operator, "GET", "/ptr/marks", a.ptrMarks)
}

// ptrPatience is how long somebody at a page waits for Cloudflare.
const ptrPatience = 50 * time.Second

// PTRSettings are shown without the token.
type PTRSettings struct {
	TTL      int   `json:"ttl"`
	HasToken bool  `json:"hasToken"`
	Version  int64 `json:"version"` // see fresh
}

// PTRSubnet is a VLAN and IP version whose records can be kept, or are.
type PTRSubnet struct {
	ID             int64          `json:"id"` // 0 as long as it is not switched on
	VLANID         int64          `json:"vlanId"`
	VLAN           string         `json:"vlan"`
	Tag            int            `json:"tag"`
	Infrastructure string         `json:"infrastructure"`
	Family         int            `json:"family"`
	Prefix         string         `json:"prefix"`
	Names          int            `json:"names"` // addresses with a host name
	Zones          []PTRZone      `json:"zones"` // as Cloudflare listed them last, or those it needs
	On             bool           `json:"on"`
	Ending         bool           `json:"ending"` // its records are being removed
	Gone           bool           `json:"gone"`   // the VLAN or its subnet is no longer there
	Problem        string         `json:"problem"`
	Detail         string         `json:"detail"`
	ComparedAt     string         `json:"comparedAt"`
	Counts         map[string]int `json:"counts"` // by state
	Held           int            `json:"held"`   // deletions that wait for an answer
}

type ptrPageReply struct {
	Settings  PTRSettings `json:"settings"`
	TokenLost bool        `json:"tokenLost"`
	AskedAt   string      `json:"askedAt"` // Cloudflare, the last time
	Problem   string      `json:"problem"`
	Detail    string      `json:"detail"`
	ExpiresOn string      `json:"expiresOn"`
	RanAt     string      `json:"ranAt"`
	Running   bool        `json:"running"`
	Requested bool        `json:"requested"`
	Subnets   []PTRSubnet `json:"subnets"`
}

func (a *API) ptrShowSettings(ctx context.Context, q portsQuerier) (out PTRSettings, sealed string, err error) {
	// Read first, as for the mail settings.
	if out.Version, err = settingVersion(ctx, q, "ptr"); err != nil {
		return out, "", err
	}
	s, err := ptrLoadSettings(ctx, q)
	out.TTL, out.HasToken = s.TTL, s.TokenEnc != ""
	return out, s.TokenEnc, err
}

func (a *API) ptrRead(ctx context.Context) (out ptrPageReply, err error) {
	err = a.ptrView(ctx, func(tx *sql.Tx) error { return a.ptrReadAt(ctx, tx, &out) })
	return out, err
}

func (a *API) ptrReadAt(ctx context.Context, tx *sql.Tx, out *ptrPageReply) (err error) {
	var sealed, zoneList string
	if out.Settings, sealed, err = a.ptrShowSettings(ctx, tx); err != nil {
		return err
	}
	_, bad := a.Box.Open(PTRTokenPlace, sealed)
	out.TokenLost = bad != nil
	// The job also counts as running while it lets a moment pass before it begins.
	now := platformNow()
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(asked_at,''), problem, detail, expires_on, coalesce(ran_at,''), zones, EXISTS (SELECT 1 FROM jobs WHERE name = ?3 AND requested_at IS NOT NULL),
			`+ptrLeased+` OR EXISTS (SELECT 1 FROM jobs WHERE name = ?3 AND status = 'running' AND lease_until BETWEEN ?1 AND ?2) FROM ptr_state`, now.Format(ptrLeaseTime), now.Add(2*ptrLease).Format(ptrLeaseTime), ptrJob).
		Scan(&out.AskedAt, &out.Problem, &out.Detail, &out.ExpiresOn, &out.RanAt, &zoneList, &out.Requested, &out.Running); err != nil {
		return err
	}
	var zones []cloudflare.Zone
	if err := json.Unmarshal([]byte(zoneList), &zones); err != nil {
		return err
	}
	// Those that can be switched on, and those that outlasted their VLAN or subnet.
	rs, err := tx.QueryContext(ctx, `SELECT coalesce(p.id, 0), v.id, v.name, v.tag, i.name, s.family, s.prefix, coalesce(p.ending, 0), 0, coalesce(p.problem, ''), coalesce(p.detail, ''), coalesce(p.compared_at, ''),
			(SELECT count(*) FROM port_vlans pv WHERE pv.vlan_id = v.id AND CASE s.family WHEN 4 THEN pv.ipv4_id IS NOT NULL AND trim(coalesce(pv.ipv4_hostname, ''), ' .') <> '' ELSE pv.ipv6_id IS NOT NULL AND trim(coalesce(pv.ipv6_hostname, ''), ' .') <> '' END)
		FROM subnets s JOIN vlans v ON v.id = s.vlan_id JOIN infrastructures i ON i.id = v.infrastructure_id LEFT JOIN ptr_subnets p ON p.vlan_id = v.id AND p.family = s.family
		UNION ALL SELECT p.id, coalesce(p.vlan_id, 0), coalesce(v.name, p.vlan), coalesce(v.tag, 0), '', p.family, p.prefix, p.ending, 1, p.problem, p.detail, coalesce(p.compared_at, ''), 0
		FROM ptr_subnets p LEFT JOIN vlans v ON v.id = p.vlan_id WHERE NOT EXISTS (SELECT 1 FROM subnets s WHERE s.vlan_id = p.vlan_id AND s.family = p.family) ORDER BY 3, 2, 6`)
	if out.Subnets, err = collect(rs, err, func(rs *sql.Rows, x *PTRSubnet) error {
		x.Counts, x.Zones = map[string]int{}, []PTRZone{}
		err := rs.Scan(&x.ID, &x.VLANID, &x.VLAN, &x.Tag, &x.Infrastructure, &x.Family, &x.Prefix, &x.Ending, &x.Gone, &x.Problem, &x.Detail, &x.ComparedAt, &x.Names)
		x.On = x.ID != 0 && !x.Ending
		return err
	}); err != nil {
		return err
	}
	lines, err := ptrLines(ctx, tx)
	if err != nil {
		return err
	}
	for i := range out.Subnets {
		x := &out.Subnets[i]
		if p, err := netip.ParsePrefix(x.Prefix); err == nil && !x.Gone {
			x.Zones = ptrZonesFor(zones, p)
			if out.AskedAt == "" {
				for j := range x.Zones {
					x.Zones[j].Status = "unasked"
				}
			} else if x.On && x.Problem != "overlap" {
				x.Problem, x.Detail = ptrProblem(x.Zones)
			}
		}
		for _, l := range lines {
			if x.ID != 0 && l.SubnetID == x.ID {
				x.Counts[l.State]++
				if l.Reason == "held" {
					x.Held++
				}
			}
		}
	}
	return nil
}

func (a *API) ptrPage(w http.ResponseWriter, r *http.Request) error {
	out, err := a.ptrRead(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) ptrSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		TTL     int     `json:"ttl"`
		Token   *string `json:"token"` // absent keeps the stored one, empty removes it
		Version int64   `json:"version"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	c := check{}
	if in.TTL != 1 && (in.TTL < 60 || in.TTL > 86400) {
		c["ttl"] = "ptr_ttl"
	}
	if in.Token != nil {
		if c.line("token", in.Token, false, 255); strings.ContainsAny(*in.Token, " \t") {
			c["token"] = "characters"
		}
	}
	if err := c.err(); err != nil {
		return err
	}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		shown, sealed, err := a.ptrShowSettings(ctx, tx)
		if err != nil {
			return err
		}
		if err := freshSetting(ctx, tx, in.Version, shown, "ptr"); err != nil {
			return err
		}
		var on bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ptr_subnets)`).Scan(&on); err != nil {
			return err
		}
		next := ptrSettings{sealed, in.TTL}
		if in.Token != nil {
			switch {
			case *in.Token == "" && !shown.HasToken:
				return httpx.Invalid(map[string]string{"token": "required"})
			case *in.Token == "" && on:
				return httpx.Invalid(map[string]string{"token": "ptr_in_use"})
			}
			next.TokenEnc = a.Box.Seal(PTRTokenPlace, *in.Token)
			// What was found out with the old one says nothing about the new one.
			if _, err := tx.ExecContext(ctx, `UPDATE ptr_state SET asked_at = NULL, problem = '', detail = '', expires_on = '', zones = '[]'`); err != nil {
				return err
			}
		}
		b, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ('ptr', ?1, ?2) ON CONFLICT (key) DO UPDATE SET value = ?1, updated_by = ?2, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?1`, string(b), identity.From(ctx).UserID); err != nil {
			return err
		}
		type logged struct {
			TTL   int    `json:"ttl"`
			Token string `json:"token,omitempty"`
		}
		before, after := logged{TTL: shown.TTL}, logged{TTL: in.TTL}
		if in.Token != nil {
			before.Token, after.Token = map[bool]string{true: "set", false: "not set"}[shown.HasToken], "changed"
			if *in.Token == "" {
				after.Token = "not set"
			}
		}
		if err := audit(ctx, tx, "update", "setting", 0, 0, "ptr", before, after); err != nil || !on {
			return err
		}
		return ptrSoon(ctx, tx)
	}); err != nil {
		return err
	}
	return a.ptrPage(w, r)
}

// ptrSoon asks for a run in the name of whoever sent the request.
func ptrSoon(ctx context.Context, tx *sql.Tx) error {
	return jobs.RequestAfter(ctx, tx, ptrJob, identity.From(ctx).UserID, platformNow())
}

// ptrRefusal turns a failure at Cloudflare into an answer that the page can
// explain: details hold our code for it and the words of Cloudflare.
func ptrRefusal(err error) error {
	e := (*cloudflare.Error)(nil)
	switch {
	case errors.Is(err, errPTRBusy):
		return &httpx.Error{Status: 409, Code: "ptr_busy", Message: "Another comparison with Cloudflare is under way"}
	case errors.Is(err, errPTROff):
		return &httpx.Error{Status: 409, Code: "ptr_no_token", Message: "No token for Cloudflare is stored"}
	case errors.Is(err, errPTRToken):
		return &httpx.Error{Status: 409, Code: "ptr_token_lost", Message: "The stored token cannot be read. Enter it again"}
	case errors.As(err, &e):
		return &httpx.Error{Status: 502, Code: "ptr_cloudflare", Message: "Cloudflare could not be used", Details: map[string]any{"problem": e.Code, "detail": e.Detail, "seconds": int(e.Retry.Seconds())}}
	}
	return err
}

// ptrTest finds out whether the token is good for what it is needed for. It
// changes no record.
func (a *API) ptrTest(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), ptrPatience)
	defer cancel()
	c, _, err := a.ptrClient(ctx)
	if err != nil {
		return ptrRefusal(err)
	}
	zones, expires, err := a.ptrProbe(ctx, c)
	if e := (*cloudflare.Error)(nil); err != nil && !errors.As(err, &e) {
		return err
	}
	if err := a.ptrAnswered(ctx, zones, err); err != nil {
		return err
	}
	if err == nil {
		if _, err := a.DB.ExecContext(ctx, `UPDATE ptr_state SET expires_on = ?`, expires); err != nil {
			return err
		}
	}
	return a.ptrPage(w, r)
}

func (a *API) ptrProbe(ctx context.Context, c *cloudflare.Client) (zones []cloudflare.Zone, expires string, err error) {
	if zones, err = c.Zones(ctx); err != nil {
		return nil, "", ptrWhy(ctx, c, err)
	}
	if len(zones) == 0 {
		return zones, "", &cloudflare.Error{Code: "no_zones"}
	}
	zones = slices.DeleteFunc(zones, func(z cloudflare.Zone) bool { return !strings.HasSuffix(z.Name, ".arpa") })
	if len(zones) == 0 {
		return zones, "", &cloudflare.Error{Code: "no_reverse"}
	}
	// A token of an account is not known to this question, but may well work.
	if _, expires, err = c.Verify(ctx); err != nil && cloudflare.Code(err) != "denied" {
		return zones, "", err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT prefix FROM subnets ORDER BY vlan_id, family`)
	subnets, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	if err != nil {
		return zones, "", err
	}
	try := []cloudflare.Zone{}
	for _, s := range subnets {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return zones, "", err
		}
		for _, piece := range ptrPieces(p) {
			if z, ok := ptrZone(zones, ptrZoneName(piece)); ok && !slices.Contains(try, z) {
				try = append(try, z)
			}
		}
	}
	if len(try) == 0 {
		try = zones[:1]
	}
	for _, right := range []struct {
		code string
		may  func(context.Context, string) (bool, error)
	}{{"no_read", c.MayRead}, {"no_write", c.MayChange}} {
		var names []string
		for _, z := range try[:min(len(try), 20)] {
			may, err := right.may(ctx, z.ID)
			if err != nil {
				return zones, "", err
			}
			if !may {
				names = append(names, z.Name)
			}
		}
		if len(names) > 0 {
			return zones, expires, &cloudflare.Error{Code: right.code, Detail: strings.Join(names, ", ")}
		}
	}
	return zones, expires, nil
}

type ptrTarget struct {
	VLANID int64 `json:"vlanId"`
	Family int   `json:"family"`
}

// find names the subnet that somebody wants to switch on, and refuses when that
// cannot be.
func (x ptrTarget) find(ctx context.Context, q portsQuerier) (*ptrSubnet, error) {
	s := &ptrSubnet{vlanID: x.VLANID, family: x.Family}
	err := q.QueryRowContext(ctx, `SELECT v.name, s.prefix, coalesce((SELECT id FROM ptr_subnets WHERE vlan_id = v.id AND family = s.family), 0) FROM vlans v JOIN subnets s ON s.vlan_id = v.id WHERE v.id = ? AND s.family = ?`, x.VLANID, x.Family).Scan(&s.vlan, &s.text, &s.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("Subnet")
	}
	if err != nil {
		return nil, err
	}
	if s.prefix, err = netip.ParsePrefix(s.text); err != nil {
		return nil, err
	}
	all, err := ptrLoad(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		if o.id != s.id && o.prefix.IsValid() && o.prefix.Overlaps(s.prefix) {
			// Two host names for one address would undo each other for ever.
			return nil, &httpx.Error{Status: 409, Code: "ptr_overlap", Message: "Another VLAN with these addresses is switched on already", Details: map[string]string{"vlan": o.vlan, "subnet": o.text}}
		}
		// Records inside whose subnet is gone or being switched off are taken along.
		o.ours = slices.DeleteFunc(o.ours, func(r *ptrRecord) bool { return !s.prefix.Contains(r.address) })
		s.ours = append(s.ours, o.ours...)
	}
	return s, s.load(ctx, q)
}

// ptrPlan shows what switching a subnet on would do.
func (a *API) ptrPlan(w http.ResponseWriter, r *http.Request) error {
	var in ptrTarget
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), ptrPatience)
	defer cancel()
	c, set, err := a.ptrClient(ctx)
	if err != nil {
		return ptrRefusal(err)
	}
	var s *ptrSubnet
	if err := a.ptrView(ctx, func(tx *sql.Tx) (err error) { s, err = in.find(ctx, tx); return err }); err != nil {
		return err
	}
	zones, err := a.ptrLook(ctx, c, set, []*ptrSubnet{s})
	if e := a.ptrAnswered(ctx, zones, err); e != nil || err != nil {
		return cmp.Or(ptrRefusal(err), e)
	}
	out := struct {
		PTRSubnet
		Counts map[string]int `json:"counts"` // add, change, remove, take, conflict, unknown, failed and same
		Lines  []PTRLine      `json:"lines"`
		More   int            `json:"more"` // lines that are left out
	}{PTRSubnet{ID: s.id, VLANID: s.vlanID, VLAN: s.vlan, Family: s.family, Prefix: s.text, Zones: ptrZonesFor(zones, s.prefix), Problem: s.problem, Detail: s.detail, Names: len(s.want) + len(s.misfit)}, map[string]int{}, []PTRLine{}, 0}
	for i, f := range s.found {
		x := PTRLine{ID: int64(i + 1), Address: f.addr.String(), State: f.state, Step: f.step, Here: f.here, There: append([]string{}, f.there...), Reason: f.reason, Detail: f.detail}
		kind := f.state
		switch {
		case f.state == "waiting":
			kind = f.step
		case f.state == "ok" && len(f.todo) > 0:
			x.State, kind = "take", "take"
		case f.state == "ok":
			kind = "same"
		}
		if out.Counts[kind]++; len(out.Lines) < 500 {
			out.Lines = append(out.Lines, x)
		} else {
			out.More++
		}
	}
	return httpx.JSON(w, 200, out)
}

// ptrOn switches a subnet on. The first run does what the plan showed; it can
// remove nothing, because nothing there is ours yet.
func (a *API) ptrOn(w http.ResponseWriter, r *http.Request) error {
	var in ptrTarget
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if _, _, err := a.ptrClient(ctx); err != nil {
		return ptrRefusal(err)
	}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		s, err := in.find(ctx, tx)
		if err != nil {
			return err
		}
		var raw string
		var zones []cloudflare.Zone
		if err := tx.QueryRowContext(ctx, `SELECT zones FROM ptr_state`).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &zones); err != nil {
			return err
		}
		if !slices.ContainsFunc(ptrZonesFor(zones, s.prefix), func(z PTRZone) bool { return z.Status != "missing" }) {
			return &httpx.Error{Status: 409, Code: "ptr_no_zone", Message: "Cloudflare has no zone for this subnet"}
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO ptr_subnets (vlan_id, family, vlan, prefix) VALUES (?1,?2,?3,?4) ON CONFLICT (vlan_id, family) DO UPDATE SET ending = 0 RETURNING id`, s.vlanID, s.family, s.vlan, s.text).Scan(&s.id); err != nil {
			return err
		}
		if err := audit(ctx, tx, "switch_on", "ptr", s.id, 0, s.vlan+" "+s.text, nil, nil); err != nil {
			return err
		}
		return ptrSoon(ctx, tx)
	}); err != nil {
		return err
	}
	return a.ptrPage(w, r)
}

// ptrWait is how long switching off waits for a run under way.
var ptrWait = 15 * time.Second

// ptrAlone runs a change that a run under way would undo: it could add a record
// after everything about it was forgotten here.
func (a *API) ptrAlone(ctx context.Context, fn func(*sql.Tx) error) error {
	for from := time.Now(); ; {
		_, release, err := a.ptrHold(ctx)
		if err == nil {
			defer release()
			return a.tx(ctx, fn)
		}
		if !errors.Is(err, errPTRBusy) || time.Since(from) >= ptrWait {
			return ptrRefusal(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func ptrTitle(ctx context.Context, tx *sql.Tx, id int64) (title string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(v.name, p.vlan) || ' ' || p.prefix FROM ptr_subnets p LEFT JOIN vlans v ON v.id = p.vlan_id WHERE p.id = ?`, id).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Subnet")
	}
	return title, err
}

func (a *API) ptrOff(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Records string `json:"records"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Records != "stay" && in.Records != "go" {
		return httpx.Invalid(map[string]string{"records": "choice"})
	}
	ctx := r.Context()
	run := a.tx
	if in.Records == "stay" {
		run = a.ptrAlone
	}
	if err := run(ctx, func(tx *sql.Tx) error {
		title, err := ptrTitle(ctx, tx, id)
		if err != nil {
			return err
		}
		q := `DELETE FROM ptr_subnets WHERE id = ?`
		if in.Records == "go" {
			q = `UPDATE ptr_subnets SET ending = 1 WHERE id = ?`
		}
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
		if err := audit(ctx, tx, "switch_off", "ptr", id, 0, title, nil, in); err != nil || in.Records == "stay" {
			return err
		}
		return ptrSoon(ctx, tx)
	}); err != nil {
		return err
	}
	return a.ptrPage(w, r)
}

// ptrDeletions answers the question about many deletions at once.
func (a *API) ptrDeletions(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Records string `json:"records"`
		Count   int    `json:"count"` // as the question said
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Records != "stay" && in.Records != "go" {
		return httpx.Invalid(map[string]string{"records": "choice"})
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		title, err := ptrTitle(ctx, tx, id)
		if err != nil {
			return err
		}
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ptr_findings WHERE subnet_id = ? AND reason = 'held'`, id).Scan(&held); err != nil {
			return err
		}
		if held != in.Count {
			return &httpx.Error{Status: 409, Code: "ptr_changed", Message: "Another number of records waits for an answer by now"}
		}
		const asked = `id IN (SELECT record FROM ptr_findings WHERE subnet_id = ? AND reason = 'held')`
		steps := []string{`UPDATE ptr_records SET may_go = 1 WHERE ` + asked}
		if in.Records == "stay" { // then they are no longer ours
			steps = []string{`DELETE FROM ptr_records WHERE ` + asked, `DELETE FROM ptr_findings WHERE subnet_id = ? AND reason = 'held'`}
		}
		for _, q := range steps {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		if err := audit(ctx, tx, "decide", "ptr", id, 0, title, nil, in); err != nil {
			return err
		}
		return ptrSoon(ctx, tx)
	}); err != nil {
		return err
	}
	return a.ptrPage(w, r)
}

// PTRLine is one address with what Peerloom and Cloudflare say about it.
type PTRLine struct {
	ID       int64    `json:"id"`
	SubnetID int64    `json:"subnetId"`
	Address  string   `json:"address"`
	State    string   `json:"state"` // ok, waiting, failed, conflict, left or unknown
	Step     string   `json:"step"`  // for waiting: add, change or remove
	Here     string   `json:"here"`  // the host name in Peerloom
	There    []string `json:"there"` // names at Cloudflare that differ
	Reason   string   `json:"reason"`
	Detail   string   `json:"detail"` // words of Cloudflare, or the name of a zone
	Since    string   `json:"since"`
	VLAN     string   `json:"vlan"`
	PortID   *int64   `json:"portId"`
	Member   string   `json:"member"`
	family   int
}

// ptrLines joins what the last comparison found with the host names of now, so
// that a name that was changed a moment ago does not count as in step.
func ptrLines(ctx context.Context, q portsQuerier) ([]PTRLine, error) {
	all, err := ptrLoad(ctx, q)
	if err != nil {
		return nil, err
	}
	out := []PTRLine{}
	for _, s := range all {
		rs, err := q.QueryContext(ctx, `SELECT id, address, state, step, here, there, reason, detail, since FROM ptr_findings WHERE subnet_id = ?`, s.id)
		found, err := collect(rs, err, func(rs *sql.Rows, x *PTRLine) error {
			var there string
			if err := rs.Scan(&x.ID, &x.Address, &x.State, &x.Step, &x.Here, &there, &x.Reason, &x.Detail, &x.Since); err != nil {
				return err
			}
			return json.Unmarshal([]byte(there), &x.There)
		})
		if err != nil {
			return nil, err
		}
		now := map[string]string{}
		for ip, name := range s.want {
			now[ip.String()] = name
		}
		for ip, x := range s.misfit {
			now[ip.String()] = x.name
		}
		told := map[string]bool{}
		lines := []PTRLine{}
		for _, x := range found {
			name := now[x.Address]
			switch {
			case x.Here == "" && x.State == "unknown" && name != "":
				continue // it has a host name by now, see below
			case x.Here != "" && x.Here != name && s.problem != "overlap":
				old := x.Here
				x.State, x.Step, x.Here, x.There, x.Reason, x.Detail = "waiting", "change", name, []string{old}, "", ""
				if name == "" {
					x.Step = "remove"
				}
			}
			told[x.Address] = told[x.Address] || x.Here != ""
			lines = append(lines, x)
		}
		for ip, name := range now {
			if !told[ip] {
				lines = append(lines, PTRLine{ID: -int64(len(lines)) - 1, Address: ip, State: "waiting", Step: "add", Here: name, There: []string{}})
			}
		}
		type holder struct {
			port   int64
			member string
		}
		holders := map[string]holder{}
		f := strconv.Itoa(s.family)
		rs, err = q.QueryContext(ctx, `SELECT i.address, p.id, m.display_name FROM port_vlans pv JOIN ip_addresses i ON i.id = pv.ipv`+f+`_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE pv.vlan_id = ?`, s.vlanID)
		if _, err := collect(rs, err, func(rs *sql.Rows, _ *int) error {
			var ip string
			var h holder
			err := rs.Scan(&ip, &h.port, &h.member)
			holders[ip] = h
			return err
		}); err != nil {
			return nil, err
		}
		for i := range lines {
			x := &lines[i]
			x.SubnetID, x.VLAN, x.family = s.id, s.vlan, s.family
			if h, ok := holders[x.Address]; ok {
				x.PortID, x.Member = &h.port, h.member
			}
		}
		slices.SortFunc(lines, func(x, y PTRLine) int {
			a, _ := netip.ParseAddr(x.Address)
			b, _ := netip.ParseAddr(y.Address)
			return cmp.Or(a.Compare(b), cmp.Compare(x.ID, y.ID))
		})
		out = append(out, lines...)
	}
	return out, nil
}

func (a *API) ptrLinesNow(ctx context.Context) (out []PTRLine, err error) {
	err = a.ptrView(ctx, func(tx *sql.Tx) (err error) { out, err = ptrLines(ctx, tx); return err })
	return out, err
}

func (a *API) ptrRecords(w http.ResponseWriter, r *http.Request) error {
	lines, err := a.ptrLinesNow(r.Context())
	if err != nil {
		return err
	}
	v, subnet := r.URL.Query(), portsInt(r, "subnet")
	find := strings.ToLower(strings.TrimSpace(v.Get("q")))
	if ip, err := netip.ParseAddr(find); err == nil {
		find = ip.String()
	}
	lines = slices.DeleteFunc(lines, func(x PTRLine) bool {
		text := strings.ToLower(x.Address + " " + x.Here + " " + strings.Join(x.There, " ") + " " + x.Member)
		return subnet != 0 && x.SubnetID != subnet || v.Get("state") != "" && x.State != v.Get("state") || !strings.Contains(text, find)
	})
	list := parseList(r, map[string]string{"address": ""}, "address")
	page := Page[PTRLine]{Total: len(lines)}
	from := min(list.Offset, len(lines))
	page.Items = append([]PTRLine{}, lines[from:min(from+list.Limit, len(lines))]...)
	return httpx.JSON(w, 200, page)
}

// ptrChoose decides about records of others at addresses that have a name here:
// take them over, leave them, or ask again. forget is for our records in a zone
// that the token no longer sees.
func (a *API) ptrChoose(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Choice  string `json:"choice"`
		Records []struct {
			SubnetID int64    `json:"subnetId"`
			Address  string   `json:"address"`
			There    []string `json:"there"` // the names somebody saw when deciding
		} `json:"records"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains([]string{"take", "leave", "ask", "forget"}, in.Choice) {
		return httpx.Invalid(map[string]string{"choice": "choice"})
	}
	ctx, changed := r.Context(), 0
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		names := []string{}
		for _, x := range in.Records {
			steps := []string{`INSERT INTO ptr_choices (subnet_id, address, choice, there) SELECT subnet_id, address, '` + in.Choice + `', there FROM ptr_findings WHERE subnet_id = ?1 AND address = ?2 AND state IN ('conflict','left') AND there = ?3
				ON CONFLICT (subnet_id, address) DO UPDATE SET choice = excluded.choice, there = excluded.there`}
			switch in.Choice {
			case "take":
				steps = append(steps, `UPDATE ptr_findings SET state = 'waiting', step = 'change' WHERE subnet_id = ?1 AND address = ?2 AND state IN ('conflict','left') AND there = ?3`)
			case "leave":
				steps = append(steps, `UPDATE ptr_findings SET state = 'left' WHERE subnet_id = ?1 AND address = ?2 AND state = 'conflict' AND there = ?3`)
			case "ask":
				steps = []string{`DELETE FROM ptr_choices WHERE subnet_id = ?1 AND address = ?2`, `UPDATE ptr_findings SET state = 'conflict' WHERE subnet_id = ?1 AND address = ?2 AND state = 'left'`}
			case "forget":
				steps = []string{`DELETE FROM ptr_records WHERE id IN (SELECT record FROM ptr_findings WHERE subnet_id = ?1 AND address = ?2 AND reason = 'zone_gone')`, `DELETE FROM ptr_findings WHERE subnet_id = ?1 AND address = ?2 AND reason = 'zone_gone'`}
			}
			did := false
			for _, q := range steps {
				res, err := tx.ExecContext(ctx, q, x.SubnetID, x.Address, ptrList(x.There))
				if err != nil {
					return err
				}
				n, _ := res.RowsAffected()
				did = did || n > 0
			}
			if did {
				changed++
				names = append(names, x.Address)
			}
		}
		if changed == 0 {
			return nil
		}
		if names = names[:min(len(names), 5)]; len(names) < changed {
			names = append(names, "…")
		}
		if err := audit(ctx, tx, "decide", "ptr", 0, 0, strings.Join(names, ", "), nil, map[string]any{"choice": in.Choice, "count": changed}); err != nil {
			return err
		}
		return ptrSoon(ctx, tx)
	}); err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]int{"changed": changed})
}

// ptrCompareNow looks at Cloudflare again and changes nothing there.
func (a *API) ptrCompareNow(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), ptrPatience)
	defer cancel()
	if _, err := a.ptrWork(ctx, 0, false); err != nil {
		return ptrRefusal(err)
	}
	return a.ptrPage(w, r)
}

func (a *API) ptrSyncNow(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if _, _, err := a.ptrClient(ctx); err != nil {
		return ptrRefusal(err)
	}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := ptrSoon(ctx, tx); err != nil {
			return err
		}
		return audit(ctx, tx, "run", "job", 0, 0, ptrJob, nil, nil)
	}); err != nil {
		return err
	}
	return a.ptrPage(w, r)
}

// PTRMark is what stands beside a host name on other pages.
type PTRMark struct {
	SubnetID int64    `json:"subnetId"`
	State    string   `json:"state"`
	Step     string   `json:"step"`
	There    []string `json:"there"`
	Reason   string   `json:"reason"`
	Detail   string   `json:"detail"`
}

// ptrMarks are those of a port or a VLAN, by address. Addresses whose records
// are not kept have none.
func (a *API) ptrMarks(w http.ResponseWriter, r *http.Request) error {
	port, vlan := portsInt(r, "port"), portsInt(r, "vlan")
	out := map[string]PTRMark{}
	var on bool
	if err := a.DB.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM ptr_subnets WHERE ending = 0 AND (vlan_id = ?1 OR vlan_id IN (SELECT vlan_id FROM port_vlans WHERE port_id = ?2)))`, vlan, port).Scan(&on); err != nil {
		return err
	}
	if on {
		lines, err := a.ptrLinesNow(r.Context())
		if err != nil {
			return err
		}
		of := map[int64]bool{}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT id FROM ptr_subnets WHERE vlan_id = ? AND ending = 0`, vlan)
		if _, err := collect(rs, err, func(rs *sql.Rows, _ *int) error {
			var id int64
			err := rs.Scan(&id)
			of[id] = true
			return err
		}); err != nil {
			return err
		}
		for _, x := range lines {
			if x.Here != "" && (of[x.SubnetID] || port != 0 && x.PortID != nil && *x.PortID == port) {
				out[x.Address] = PTRMark{x.SubnetID, x.State, x.Step, x.There, x.Reason, x.Detail}
			}
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}
