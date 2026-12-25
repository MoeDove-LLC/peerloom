package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
)

// PeeringRow is one possible partner in the list.
type PeeringRow struct {
	ID          int64            `json:"id"`
	Name        string           `json:"name"`
	ShortName   string           `json:"shortName"`
	ASN         int64            `json:"asn"`
	Policy      string           `json:"policy"`
	Status      string           `json:"status"`
	Mark        string           `json:"mark"`
	Networks    []PeeringNetwork `json:"networks"`
	Connected   bool             `json:"connected"` // false while no link of the partner is in service
	HasNotes    bool             `json:"hasNotes"`
	CanWrite    bool             `json:"canWrite"` // the partner gave an address for peering requests
	Requests    int              `json:"requests"`
	LastRequest string           `json:"lastRequest"`
	Traffic     *TrafficPair     `json:"traffic"` // bytes of the last week, received from it and sent to it; null while nothing is sampled
}

// peeringLast is when a member last approached a partner. Mail that did not
// go out is not an approach.
const (
	peeringApproach = `(kind IN ('contacted','imported') OR kind = 'request' AND outcome <> 'failed')`
	peeringRowSQL   = `SELECT m.id, m.display_name, m.short_name, m.asn, m.peering_policy, coalesce(m.peering_email,''), coalesce(n.mark,'auto'), coalesce(n.notes,'') <> '',
		coalesce((SELECT sum(requests) FROM peering_history WHERE member_id = ?1 AND partner_id = m.id AND ` + peeringApproach + `), 0),
		coalesce((SELECT max(at) FROM peering_history WHERE member_id = ?1 AND partner_id = m.id AND ` + peeringApproach + `), '')
		FROM members m LEFT JOIN peering_partners n ON n.member_id = ?1 AND n.partner_id = m.id WHERE m.id <> ?1 AND `
)

func (p *PeeringRow) scan(row interface{ Scan(...any) error }) error {
	var registered string
	err := row.Scan(&p.ID, &p.Name, &p.ShortName, &p.ASN, &p.Policy, &registered, &p.Mark, &p.HasNotes, &p.Requests, &p.LastRequest)
	p.CanWrite = peeringMailbox(registered) != ""
	return err
}

// peeringMailbox is the first usable address in what a member registered. The
// older system took lists and other text, which the import keeps as written.
func peeringMailbox(registered string) string {
	for _, v := range strings.FieldsFunc(registered, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) }) {
		c := check{}
		if c.email("v", &v); len(c) == 0 {
			return v
		}
	}
	return ""
}

func (p *PeeringRow) compare(w *peeringWorld, rules []routingRule, source peeringSource) {
	var cells []*PeeringCell
	p.Networks, cells, p.Connected = w.networks(p.ID, &p.ASN, rules)
	p.Status = peeringStatus(p.Mark, cells, source)
}

func peeringJSON(v any) string { b, _ := json.Marshal(v); return string(b) } // only plain values, which always encode

// peeringOrder sorts what needs action first.
var peeringOrder = []string{"possible", "unknown", "route_server", "route_server_idle", "partial", "peered", "declined", "avoid", "apart"}

// peeringUnable says why a member has no peering list, or "".
func peeringUnable(m PeeringSelf, w *peeringWorld) string {
	switch {
	case m.kind == "associate":
		return "associate"
	case m.state == "left":
		return "left"
	case m.ASN == nil:
		return "no_asn"
	case len(w.vlans) == 0:
		return "no_network"
	}
	return ""
}

func (a *API) peeringList(w http.ResponseWriter, r *http.Request) error {
	self, err := a.peeringSelf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	set, err := peeringLoadSettings(ctx, tx)
	if err != nil {
		return err
	}
	out := struct {
		Page[PeeringRow]
		Member   PeeringSelf    `json:"member"`
		Unable   string         `json:"unable"` // why there is no list at all
		VLANs    []peeringVLAN  `json:"vlans"`
		Counts   map[string]int `json:"counts"` // by status, before that filter applies
		Sessions peeringSource  `json:"sessions"`
		CanAct   bool           `json:"canAct"`
		Sampled  bool           `json:"sampled"` // the rows say how much traffic there was
	}{Page: Page[PeeringRow]{Items: []PeeringRow{}}, Member: self, Counts: map[string]int{}, CanAct: set.mayAct(identity.From(ctx))}
	if out.Sessions, err = peeringLoadSource(ctx, tx, set); err != nil {
		return err
	}
	world, err := peeringLoadWorld(ctx, tx, set, self.ID, 0)
	if err != nil {
		return err
	}
	out.VLANs = world.vlans
	if out.Unable = peeringUnable(self, world); out.Unable != "" {
		return httpx.JSON(w, 200, out)
	}
	rules, err := routingLoadRules(ctx, tx, self.ID, "live")
	if err != nil {
		return err
	}
	rs, err := tx.QueryContext(ctx, peeringRowSQL+peeringPresent, self.ID)
	all, err := collect(rs, err, func(rs *sql.Rows, p *PeeringRow) error { return p.scan(rs) })
	if err != nil {
		return err
	}
	week, sampled := a.flowsWeek(ctx, self.ID)
	out.Sampled = sampled
	v := r.URL.Query()
	words, policy, status, contacted := strings.Fields(strings.ToLower(v.Get("q"))), v.Get("policy"), v.Get("status"), v.Get("contacted")
	vlan, _ := strconv.ParseInt(v.Get("vlan"), 10, 64)
	family := v.Get("family")
	rows := all[:0]
	for _, p := range all {
		p.compare(world, rules, out.Sessions)
		if sampled {
			had := week[p.ID]
			p.Traffic = &had
		}
		// Somebody on none of our VLANs is listed only when there is
		// something on record that would otherwise become unreachable.
		if len(p.Networks) == 0 && p.Mark == "auto" && !p.HasNotes && p.LastRequest == "" {
			continue
		}
		text := strings.ToLower(p.Name+" "+p.ShortName) + " as" + strconv.FormatInt(p.ASN, 10)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) &&
			(policy == "" || p.Policy == policy) && (contacted == "" || (contacted == "yes") == (p.LastRequest != "")) &&
			(vlan == 0 && family == "" || slices.ContainsFunc(p.Networks, func(n PeeringNetwork) bool {
				return (vlan == 0 || n.VLANID == vlan) && (family != "4" || n.IPv4 != nil) && (family != "6" || n.IPv6 != nil)
			})) {
			out.Counts[p.Status]++
			if status == "" || p.Status == status {
				rows = append(rows, p)
			}
		}
	}
	key, down := strings.CutPrefix(v.Get("sort"), "-")
	by := map[string]func(a, b PeeringRow) int{
		"name":    func(a, b PeeringRow) int { return 0 },
		"asn":     func(a, b PeeringRow) int { return cmp.Compare(a.ASN, b.ASN) },
		"policy":  func(a, b PeeringRow) int { return cmp.Compare(a.Policy, b.Policy) },
		"request": func(a, b PeeringRow) int { return cmp.Compare(a.LastRequest, b.LastRequest) },
		"traffic": func(a, b PeeringRow) int {
			if a.Traffic == nil || b.Traffic == nil {
				return 0
			}
			return trafficCompare(a.Traffic.In+a.Traffic.Out, b.Traffic.In+b.Traffic.Out)
		},
		"status": func(a, b PeeringRow) int {
			return cmp.Compare(slices.Index(peeringOrder, a.Status), slices.Index(peeringOrder, b.Status))
		},
	}[key]
	name := func(a, b PeeringRow) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	}
	slices.SortFunc(rows, func(a, b PeeringRow) int {
		if by == nil {
			return name(a, b)
		}
		n := cmp.Or(by(a, b), name(a, b))
		if down {
			return -n
		}
		return n
	})
	q := parseList(r, map[string]string{"name": ""}, "name")
	out.Total = len(rows)
	out.Items = append(out.Items, rows[min(q.Offset, len(rows)):min(q.Offset+q.Limit, len(rows))]...)
	return httpx.JSON(w, 200, out)
}

// PeeringEvent is one entry of the history with a partner.
type PeeringEvent struct {
	ID       int64    `json:"id"`
	Kind     string   `json:"kind"`
	At       string   `json:"at"`
	Username string   `json:"username"`
	ByStaff  bool     `json:"byStaff"` // somebody of the exchange did it for the member
	Mark     string   `json:"mark"`
	Requests int      `json:"requests"`
	Outcome  string   `json:"outcome"`
	To       string   `json:"to"`
	ReplyTo  string   `json:"replyTo"`
	Copies   []string `json:"copies"`
	Subject  string   `json:"subject"`
	Text     string   `json:"text"`
}

func peeringEvents(ctx context.Context, q peeringQuerier, member, partner int64) ([]PeeringEvent, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, kind, at, username, by_staff, coalesce(mark,''), requests, coalesce(outcome,''), coalesce(recipient,''), coalesce(reply_to,''), coalesce(copies,'[]'), coalesce(subject,''), coalesce(body,'')
		FROM peering_history WHERE member_id = ? AND partner_id = ? ORDER BY at DESC, id DESC LIMIT 200`, member, partner)
	return collect(rs, err, func(rs *sql.Rows, e *PeeringEvent) error {
		var copies string
		if err := rs.Scan(&e.ID, &e.Kind, &e.At, &e.Username, &e.ByStaff, &e.Mark, &e.Requests, &e.Outcome, &e.To, &e.ReplyTo, &copies, &e.Subject, &e.Text); err != nil {
			return err
		}
		return json.Unmarshal([]byte(copies), &e.Copies)
	})
}

type PeeringAddresses struct {
	VLANID int64    `json:"vlanId"`
	Family int      `json:"family"`
	Ours   []string `json:"ours"`
	Theirs []string `json:"theirs"`
	Idle   []string `json:"idle"` // those of both sides whose port is not in service
}

// offered is what a request names of one side: the addresses that answer, or
// all of them with a remark while none does.
func (x PeeringAddresses) offered(side []string, remark string) []string {
	out := []string{}
	for _, ip := range side {
		if !slices.Contains(x.Idle, ip) {
			out = append(out, ip)
		}
	}
	if len(out) == 0 {
		for _, ip := range side {
			out = append(out, ip+remark)
		}
	}
	return out
}

type PeeringDetail struct {
	PeeringRow
	VLANs     []peeringVLAN      `json:"vlans"`
	Addresses []PeeringAddresses `json:"addresses"`
	Contact   struct {
		PeeringEmail  string `json:"peeringEmail"`
		NOCEmail      string `json:"nocEmail"`
		NOCPhone      string `json:"nocPhone"`
		NOCPhone24h   string `json:"nocPhone24h"`
		NOCHours      string `json:"nocHours"`
		NOCURL        string `json:"nocUrl"`
		Website       string `json:"website"`
		AsSetV4       string `json:"asSetV4"`
		AsSetV6       string `json:"asSetV6"`
		MaxPrefixesV4 *int64 `json:"maxPrefixesV4"`
		MaxPrefixesV6 *int64 `json:"maxPrefixesV6"`
		InPeeringDB   bool   `json:"inPeeringdb"`
	} `json:"contact"`
	Notes    string         `json:"notes"`
	History  []PeeringEvent `json:"history"`
	Sessions peeringSource  `json:"sessions"`
	CanAct   bool           `json:"canAct"`
	Refusal  string         `json:"refusal"` // why no request can be sent right now, or ""
	NextAt   string         `json:"nextAt"`  // when it can, if waiting helps
}

// peeringPair is everything about one member and one partner.
type peeringPair struct {
	self   PeeringSelf
	set    peeringSettings
	detail PeeringDetail
}

// peeringLoadPair serves the partner's page and the request built from it.
func peeringLoadPair(ctx context.Context, q peeringQuerier, set peeringSettings, self PeeringSelf, partner int64) (p peeringPair, err error) {
	p.self, p.set = self, set
	d := &p.detail
	if d.Sessions, err = peeringLoadSource(ctx, q, set); err != nil {
		return p, err
	}
	world, err := peeringLoadWorld(ctx, q, set, self.ID, partner)
	if err != nil {
		return p, err
	}
	d.VLANs, d.Addresses = world.vlans, []PeeringAddresses{}
	if reason := peeringUnable(self, world); reason != "" {
		return p, peeringFail(409, "peering_"+reason, "This member has no peering list", nil)
	}
	err = d.scan(q.QueryRowContext(ctx, peeringRowSQL+`m.id = ?2 AND `+peeringPresent, self.ID, partner))
	if errors.Is(err, sql.ErrNoRows) {
		return p, httpx.NotFound("Partner")
	}
	if err != nil {
		return p, err
	}
	c := &d.Contact
	err = q.QueryRowContext(ctx, `SELECT coalesce(m.peering_email,''), coalesce(m.noc_email,''), coalesce(m.noc_phone,''), coalesce(m.noc_phone_24h,''), coalesce(m.noc_hours,''), coalesce(m.noc_url,''), coalesce(m.website,''),
			coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,''), m.max_prefixes_v4, m.max_prefixes_v6, m.in_peeringdb, coalesce((SELECT notes FROM peering_partners WHERE member_id = ?1 AND partner_id = ?2), '') FROM members m WHERE m.id = ?2`, self.ID, partner).
		Scan(&c.PeeringEmail, &c.NOCEmail, &c.NOCPhone, &c.NOCPhone24h, &c.NOCHours, &c.NOCURL, &c.Website, &c.AsSetV4, &c.AsSetV6, &c.MaxPrefixesV4, &c.MaxPrefixesV6, &c.InPeeringDB, &d.Notes)
	if err != nil {
		return p, err
	}
	rules, err := routingLoadRules(ctx, q, self.ID, "live")
	if err != nil {
		return p, err
	}
	d.compare(world, rules, d.Sessions)
	for _, v := range world.vlans {
		for _, family := range []int{4, 6} {
			at := peeringPlace{v.ID, family}
			ours, theirs := world.mine[at], world.other[partner][at]
			if len(ours) == 0 || len(theirs) == 0 {
				continue
			}
			x := PeeringAddresses{VLANID: v.ID, Family: family, Idle: []string{}}
			side := func(ends []peeringEnd) (list []string) {
				for _, e := range ends {
					if list = append(list, e.address); !e.connected {
						x.Idle = append(x.Idle, e.address)
					}
				}
				return list
			}
			x.Ours, x.Theirs = side(ours), side(theirs)
			d.Addresses = append(d.Addresses, x)
		}
	}
	if d.History, err = peeringEvents(ctx, q, self.ID, partner); err != nil {
		return p, err
	}
	d.Refusal, d.NextAt, err = peeringRefusal(ctx, q, p)
	return p, err
}

const peeringPause = 24 * time.Hour // between two requests to the same partner

// peeringRefusal applies the limits that keep the exchange's mail server from
// being used to pester people.
func peeringRefusal(ctx context.Context, q peeringQuerier, p peeringPair) (code, next string, err error) {
	switch d := p.detail; {
	case !d.CanWrite:
		return "no_address", "", nil
	case d.Mark == "avoid":
		return "avoid", "", nil
	case len(d.Networks) == 0:
		return "apart", "", nil
	}
	// The day's limit is about what the mail server sends for a member, so a
	// request also counts when only its copies arrived. Entries from the future
	// date from a time when the clock was wrong.
	var last, counted string
	now := platformNow()
	err = q.QueryRowContext(ctx, `WITH sent AS (SELECT partner_id, at, outcome FROM peering_history h WHERE member_id = ?1 AND kind = 'request' AND at > ?3 AND at <= ?4
			AND (outcome <> 'failed' OR EXISTS (SELECT 1 FROM outbox_mails m JOIN outbox_recipients r ON r.mail_id = m.id WHERE m.peering_id = h.id AND r.status = 'sent')))
		SELECT coalesce((SELECT max(at) FROM sent WHERE partner_id = ?2 AND outcome <> 'failed'), ''), coalesce((SELECT at FROM sent ORDER BY at DESC LIMIT 1 OFFSET ?5), '')`,
		p.self.ID, p.detail.ID, platformStamp(now.Add(-peeringPause)), platformStamp(now.Add(peeringTooEarly)), p.set.RequestsPerDay-1).Scan(&last, &counted)
	if err != nil {
		return "", "", err
	}
	after := func(stamp string) string {
		t, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			return ""
		}
		return platformStamp(t.Add(peeringPause))
	}
	if last != "" {
		return "too_soon", after(last), nil
	}
	if counted != "" { // the request that has to grow old first
		return "daily_limit", after(counted), nil
	}
	return "", "", nil
}

// peeringMailOff puts a missing mail server above the limits, because waiting
// does not help then. The text can still be written here and copied.
func (a *API) peeringMailOff(ctx context.Context, d *PeeringDetail) error {
	if slices.Contains([]string{"no_address", "avoid", "apart"}, d.Refusal) {
		return nil
	}
	err := mail.Ready(ctx, a.DB, a.Mail)
	if errors.Is(err, mail.ErrNotConfigured) {
		d.Refusal, d.NextAt, err = "mail_off", "", nil
	}
	return err
}

func (a *API) peeringPartner(w http.ResponseWriter, r *http.Request) error {
	self, err := a.peeringSelf(r)
	if err != nil {
		return err
	}
	set, err := peeringLoadSettings(r.Context(), a.DB)
	if err != nil {
		return err
	}
	return a.peeringAnswer(w, r, self, set)
}

// peeringAnswer sends the partner as it now is.
func (a *API) peeringAnswer(w http.ResponseWriter, r *http.Request, self PeeringSelf, set peeringSettings) error {
	id, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	p, err := peeringLoadPair(r.Context(), a.DB, set, self, id)
	if err != nil {
		return err
	}
	if err := a.peeringMailOff(r.Context(), &p.detail); err != nil {
		return err
	}
	if week, sampled := a.flowsWeek(r.Context(), self.ID); sampled {
		had := week[id]
		p.detail.Traffic = &had
	}
	who := identity.From(r.Context())
	p.detail.CanAct = set.mayAct(who)
	for i := range p.detail.History {
		if e := &p.detail.History[i]; e.ByStaff && who.Role != identity.Operator {
			e.Username = ""
		}
	}
	return httpx.JSON(w, 200, p.detail)
}

var peeringMarks = []string{"auto", "peered", "declined", "avoid"}

// peeringChange runs fn on the stored note of a pair and answers with the
// partner. The row appears with the first change.
func (a *API) peeringChange(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor) error) error {
	self, set, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	partner, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := peeringLoadPair(ctx, tx, set, self, partner)
		if err != nil {
			return err
		}
		by, err := peeringAuthorOf(ctx, tx)
		if err != nil {
			return err
		}
		return fn(ctx, tx, p, by)
	})
	if err != nil {
		return err
	}
	return a.peeringAnswer(w, r, self, set)
}

// peeringAuthor is who an entry in the history names. Members see that the
// exchange acted for them, whoever it was, and also when somebody of the
// exchange was signed in as one of them.
type peeringAuthor struct {
	name  string
	staff bool
}

func peeringAuthorOf(ctx context.Context, tx *sql.Tx) (by peeringAuthor, err error) {
	p := identity.From(ctx)
	if by = (peeringAuthor{p.Username, p.Role == identity.Operator}); p.ActorID != 0 {
		by.staff = true
		err = tx.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, p.ActorID).Scan(&by.name)
	}
	return by, err
}

func peeringNote(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor, column, value string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO peering_partners (member_id, partner_id, `+column+`, updated_at, updated_by) VALUES (?1,?2,?3,?4,?5)
		ON CONFLICT (member_id, partner_id) DO UPDATE SET `+column+` = ?3, updated_at = ?4, updated_by = ?5`, p.self.ID, p.detail.ID, value, platformStamp(platformNow()), by.name)
	return err
}

func peeringRecord(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor, kind string, mark any) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO peering_history (member_id, partner_id, kind, at, username, by_staff, mark, requests) VALUES (?1,?2,?3,?4,?5,?6,?7, ?3 = 'contacted')`,
		p.self.ID, p.detail.ID, kind, platformStamp(platformNow()), by.name, by.staff, mark)
	return err
}

func (a *API) peeringSaveMark(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Mark string `json:"mark"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	return a.peeringChange(w, r, func(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor) error {
		if !slices.Contains(peeringMarks, in.Mark) {
			return httpx.Invalid(map[string]string{"mark": "choice"})
		}
		old := p.detail.Mark
		if old == in.Mark {
			return nil
		}
		if err := peeringNote(ctx, tx, p, by, "mark", in.Mark); err != nil {
			return err
		}
		if err := peeringRecord(ctx, tx, p, by, "mark", in.Mark); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "peering", p.detail.ID, p.self.ID, p.detail.Name, map[string]string{"mark": old}, map[string]string{"mark": in.Mark})
	})
}

// peeringSaveNotes replaces the notes. before is the text the writer started
// from: when a colleague saved in the meantime, nothing is overwritten.
func (a *API) peeringSaveNotes(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Notes  string `json:"notes"`
		Before string `json:"before"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	return a.peeringChange(w, r, func(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor) error {
		in.Notes = strings.ReplaceAll(in.Notes, "\r\n", "\n")
		c := check{}
		if c.text("notes", &in.Notes, false, 20_000); len(c) > 0 {
			return c.err()
		}
		old := p.detail.Notes
		if old == in.Notes {
			return nil
		}
		if old != in.Before {
			return peeringFail(409, "notes_changed", "Someone else changed these notes in the meantime", map[string]string{"notes": old})
		}
		if err := peeringNote(ctx, tx, p, by, "notes", in.Notes); err != nil {
			return err
		}
		if err := peeringRecord(ctx, tx, p, by, "notes", nil); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "peering", p.detail.ID, p.self.ID, p.detail.Name, map[string]string{"notes": old}, map[string]string{"notes": in.Notes})
	})
}

// peeringContacted records a request that was made some other way.
func (a *API) peeringContacted(w http.ResponseWriter, r *http.Request) error {
	return a.peeringChange(w, r, func(ctx context.Context, tx *sql.Tx, p peeringPair, by peeringAuthor) error {
		if err := peeringRecord(ctx, tx, p, by, "contacted", nil); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "peering", p.detail.ID, p.self.ID, p.detail.Name, map[string]any{"contacted": p.detail.LastRequest}, map[string]any{"contacted": platformStamp(platformNow())})
	})
}
