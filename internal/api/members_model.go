package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

// MemberRegistration identifies the legal entity behind a member.
type MemberRegistration struct {
	RegisteredName string `json:"registeredName"`
	Number         string `json:"number"`
	Jurisdiction   string `json:"jurisdiction"`
	Address1       string `json:"address1"`
	Address2       string `json:"address2"`
	Address3       string `json:"address3"`
	City           string `json:"city"`
	Postcode       string `json:"postcode"`
	Country        string `json:"country"`
}

// MemberCompany is stored in members.company.
type MemberCompany struct {
	MemberRegistration
	Notes string `json:"notes"` // for exchange staff only
}

// MemberBillingContact is the part of the billing details that members keep
// up to date themselves.
type MemberBillingContact struct {
	ContactName  string `json:"contactName"`
	Address1     string `json:"address1"`
	Address2     string `json:"address2"`
	Address3     string `json:"address3"`
	City         string `json:"city"`
	Postcode     string `json:"postcode"`
	Country      string `json:"country"`
	Email        string `json:"email"`
	Phone        string `json:"phone"`
	InvoiceEmail string `json:"invoiceEmail"` // one or more, separated by commas
}

// MemberBilling is stored in members.billing.
type MemberBilling struct {
	MemberBillingContact
	VATNumber             string `json:"vatNumber"`
	VATRate               string `json:"vatRate"`
	PurchaseOrderRequired bool   `json:"purchaseOrderRequired"`
	PurchaseOrderNumber   string `json:"purchaseOrderNumber"`
	InvoiceMethod         string `json:"invoiceMethod"`
	Frequency             string `json:"frequency"`
	Notes                 string `json:"notes"` // for exchange staff only
}

// MemberNOC is the operational contact and peering stance of a member. The
// member's own managers may edit it.
type MemberNOC struct {
	PeeringPolicy string `json:"peeringPolicy"`
	PeeringEmail  string `json:"peeringEmail"`
	Website       string `json:"website"`
	NOCEmail      string `json:"nocEmail"`
	NOCPhone      string `json:"nocPhone"`
	NOCPhone24h   string `json:"nocPhone24h"`
	NOCHours      string `json:"nocHours"`
	NOCURL        string `json:"nocUrl"`
	InMatrix      bool   `json:"inMatrix"` // whether the peering matrix names the member
}

// MemberFields is everything an operator can edit on a member.
type MemberFields struct {
	Name          string `json:"name"`
	ShortName     string `json:"shortName"` // appears in file names and graph names
	DisplayName   string `json:"displayName"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	ASN           *int64 `json:"asn"`
	AsSetV4       string `json:"asSetV4"`
	AsSetV6       string `json:"asSetV6"` // empty means the IPv4 one covers both
	IRRSourceID   *int64 `json:"irrSourceId"`
	MaxPrefixesV4 *int64 `json:"maxPrefixesV4"`
	MaxPrefixesV6 *int64 `json:"maxPrefixesV6"`
	MemberNOC
	JoinedOn            string        `json:"joinedOn"`
	LeftOn              string        `json:"leftOn"` // last day of membership
	IsReseller          bool          `json:"isReseller"`
	ResellerID          *int64        `json:"resellerId"`
	AllowPeeringDBLogin bool          `json:"allowPeeringdbLogin"`
	Company             MemberCompany `json:"company"`
	Billing             MemberBilling `json:"billing"`
}

type MemberTagRef struct {
	ID    int64  `json:"id"`
	Slug  string `json:"slug"`
	Label string `json:"label"`
}

type MemberRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	ASN   *int64 `json:"asn"`
	State string `json:"state"`
}

// Member is the full record as operators see it.
type Member struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
	MemberFields
	State            string         `json:"state"` // upcoming, current, leaving or left; derived from the dates
	InMANRS          bool           `json:"inManrs"`
	InPeeringDB      bool           `json:"inPeeringdb"`
	MANRSCheckedAt   string         `json:"manrsCheckedAt"` // empty for a mark from the older system, see members_marks.go
	PeeringDBChecked string         `json:"peeringdbCheckedAt"`
	IRRSource        string         `json:"irrSource"`
	ResellerName     string         `json:"resellerName"`
	BilledByReseller bool           `json:"billedByReseller"`
	Resold           []MemberRef    `json:"resold"`
	Tags             []MemberTagRef `json:"tags"`
	Ports            int            `json:"ports"`
	CapacityMbps     int64          `json:"capacityMbps"`
	RSClient         bool           `json:"rsClient"`
	Contacts         int            `json:"contacts"`
	Notes            int            `json:"notes"`
	UnreadNotes      int            `json:"unreadNotes"`
	CreatedAt        string         `json:"createdAt"`
	UpdatedAt        string         `json:"updatedAt"`
}

type membersQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// membersNow keeps milliseconds, so a note written just after someone read the
// others still counts as unread.
func membersNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// membersState decides everywhere whether a member has left. The leave date
// itself is still a day of membership, by the exchange's own calendar.
func membersState(table string) string {
	return strings.NewReplacer("@", table, "$", settings.Today).Replace(`CASE WHEN @.left_on < $ THEN 'left' WHEN @.joined_on > $ THEN 'upcoming' WHEN @.left_on > $ THEN 'leaving' ELSE 'current' END`)
}

const (
	// Rate limits count instead of the line rate, because that is what was sold.
	membersCapacity = `(SELECT coalesce(sum(coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0)), 0) FROM ports p JOIN port_links l ON l.port_id = p.id
		LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE p.member_id = m.id AND l.state = 'connected')`
	membersPortCount = `(SELECT count(*) FROM ports p WHERE p.member_id = m.id)`
	membersRSClient  = `EXISTS (SELECT 1 FROM ports p JOIN port_vlans pv ON pv.port_id = p.id WHERE p.member_id = m.id AND pv.rs_client = 1)`
	membersTagList   = `(SELECT json_group_array(json_object('id', t.id, 'slug', t.slug, 'label', t.label) ORDER BY t.label COLLATE NOCASE) FROM member_tags mt JOIN tags t ON t.id = mt.tag_id WHERE mt.member_id = m.id)`
)

// MemberSettings is the 'members' row of the settings table.
type MemberSettings struct {
	PublicDirectory  bool `json:"publicDirectory"`  // false asks visitors to sign in first
	BilledByReseller bool `json:"billedByReseller"` // resold members get no invoices from the exchange
}

func membersSettings(ctx context.Context, q membersQuerier) (MemberSettings, error) {
	s := MemberSettings{PublicDirectory: true}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'members'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	}
	if err != nil {
		return s, fmt.Errorf("members settings: %w", err)
	}
	return s, nil
}

// membersGet reads the full record. reader decides which notes are unread; 0
// leaves that count at the total.
func membersGet(ctx context.Context, q membersQuerier, id, reader int64) (Member, error) {
	var m Member
	var tags, company, billing string
	err := q.QueryRowContext(ctx, `SELECT m.id, m.version, m.name, m.short_name, m.display_name, m.kind, m.status, m.asn, coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,''), m.irr_source_id,
			m.max_prefixes_v4, m.max_prefixes_v6, m.peering_policy, coalesce(m.peering_email,''), coalesce(m.website,''), coalesce(m.noc_email,''), coalesce(m.noc_phone,''),
			coalesce(m.noc_phone_24h,''), coalesce(m.noc_hours,''), coalesce(m.noc_url,''), m.in_matrix, coalesce(m.joined_on,''), coalesce(m.left_on,''), m.is_reseller, m.reseller_id,
			m.allow_peeringdb_login, m.company, m.billing, `+membersState("m")+`, m.in_manrs, m.in_peeringdb, coalesce(m.manrs_checked_at,''), coalesce(m.peeringdb_checked_at,''), coalesce((SELECT sources FROM irr_sources WHERE id = m.irr_source_id),''),
			coalesce((SELECT display_name FROM members WHERE id = m.reseller_id),''), `+membersTagList+`, `+membersPortCount+`, `+membersCapacity+`, `+membersRSClient+`,
			(SELECT count(*) FROM contacts WHERE member_id = m.id), (SELECT count(*) FROM member_notes WHERE member_id = m.id),
			(SELECT count(*) FROM member_notes n WHERE n.member_id = m.id AND n.updated_at > coalesce((SELECT read_at FROM member_note_reads WHERE user_id = ?2 AND member_id = m.id), '')),
			m.created_at, m.updated_at
		FROM members m WHERE m.id = ?1`, id, reader).
		Scan(&m.ID, &m.Version, &m.Name, &m.ShortName, &m.DisplayName, &m.Kind, &m.Status, &m.ASN, &m.AsSetV4, &m.AsSetV6, &m.IRRSourceID,
			&m.MaxPrefixesV4, &m.MaxPrefixesV6, &m.PeeringPolicy, &m.PeeringEmail, &m.Website, &m.NOCEmail, &m.NOCPhone,
			&m.NOCPhone24h, &m.NOCHours, &m.NOCURL, &m.InMatrix, &m.JoinedOn, &m.LeftOn, &m.IsReseller, &m.ResellerID,
			&m.AllowPeeringDBLogin, &company, &billing, &m.State, &m.InMANRS, &m.InPeeringDB, &m.MANRSCheckedAt, &m.PeeringDBChecked, &m.IRRSource,
			&m.ResellerName, &tags, &m.Ports, &m.CapacityMbps, &m.RSClient, &m.Contacts, &m.Notes, &m.UnreadNotes, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, httpx.NotFound("Member")
	}
	if err != nil {
		return m, err
	}
	for raw, into := range map[string]any{tags: &m.Tags, company: &m.Company, billing: &m.Billing} {
		if err := json.Unmarshal([]byte(raw), into); err != nil {
			return m, fmt.Errorf("member %d: %w", id, err)
		}
	}
	set, err := membersSettings(ctx, q)
	if err != nil {
		return m, err
	}
	m.BilledByReseller = set.BilledByReseller && m.ResellerID != nil
	rs, err := q.QueryContext(ctx, `SELECT r.id, r.display_name, r.asn, `+membersState("r")+` FROM members r WHERE r.reseller_id = ? ORDER BY r.display_name COLLATE NOCASE, r.id`, id)
	m.Resold, err = collect(rs, err, func(rs *sql.Rows, r *MemberRef) error { return rs.Scan(&r.ID, &r.Name, &r.ASN, &r.State) })
	return m, err
}

var (
	membersKinds       = []string{"full", "associate", "internal", "probono"}
	membersStatuses    = []string{"normal", "not_connected", "suspended"}
	membersPolicies    = []string{"open", "selective", "mandatory", "closed"}
	membersHours       = []string{"", "24x7", "8x5", "8x7", "12x5", "12x7"}
	membersInvoicing   = []string{"", "email", "post"}
	membersFrequencies = []string{"", "monthly", "bimonthly", "quarterly", "half_yearly", "annually", "none"}

	membersShortName = regexp.MustCompile(`^[a-z0-9]{1,30}$`)
	membersSetPart   = regexp.MustCompile(`^(AS-[A-Z0-9_-]+|AS[1-9][0-9]{0,9})$`)
	membersSetSource = regexp.MustCompile(`^[A-Z][A-Z0-9_-]*$`)
)

// membersAsSet normalises an IRR set name. It accepts several levels joined by
// colons, a single ASN, and an optional "SOURCE::" prefix, returned apart.
func membersAsSet(v string) (set, source string, ok bool) {
	set = strings.ToUpper(strings.TrimSpace(v))
	if before, after, found := strings.Cut(set, "::"); found {
		if !membersSetSource.MatchString(before) {
			return set, "", false
		}
		source, set = before, after
	}
	named := false
	parts := strings.Split(set, ":")
	for _, p := range parts {
		if !membersSetPart.MatchString(p) {
			return set, source, false
		}
		named = named || strings.HasPrefix(p, "AS-")
	}
	return set, source, named || len(parts) == 1
}

func membersOneOf(c check, field, v string, allowed []string) {
	if !slices.Contains(allowed, v) {
		c[field] = "choice"
	}
}

// link accepts a web address and adds the scheme people tend to leave out.
func membersLink(c check, field string, v *string) {
	c.text(field, v, false, 255)
	if *v == "" {
		return
	}
	if !strings.Contains(*v, "://") {
		*v = "https://" + *v
	}
	u, err := url.Parse(*v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.Contains(u.Hostname(), ".") || strings.ContainsAny(*v, " \t\r\n<>\"") {
		c[field] = "url"
	}
}

func membersEmails(c check, field string, v *string) {
	c.text(field, v, false, 1000)
	var out []string
	for part := range strings.FieldsFuncSeq(*v, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		if a, err := mail.ParseAddress(part); err != nil || a.Address != part {
			c[field] = "email"
			return
		}
		out = append(out, part)
	}
	*v = strings.Join(out, ", ")
}

func membersDate(c check, field string, v *string) {
	*v = strings.TrimSpace(*v)
	if _, err := time.Parse(time.DateOnly, *v); *v != "" && err != nil {
		c[field] = "date"
	}
}

func (n *MemberNOC) check(c check) {
	membersOneOf(c, "peeringPolicy", n.PeeringPolicy, membersPolicies)
	c.email("peeringEmail", &n.PeeringEmail)
	membersLink(c, "website", &n.Website)
	c.email("nocEmail", &n.NOCEmail)
	c.line("nocPhone", &n.NOCPhone, false, 25)
	c.line("nocPhone24h", &n.NOCPhone24h, false, 25)
	membersOneOf(c, "nocHours", n.NOCHours, membersHours)
	membersLink(c, "nocUrl", &n.NOCURL)
}

func (b *MemberBillingContact) check(c check) {
	for name, v := range map[string]*string{"contactName": &b.ContactName, "address1": &b.Address1, "address2": &b.Address2, "address3": &b.Address3, "city": &b.City, "postcode": &b.Postcode} {
		c.line("billing."+name, v, false, 255)
	}
	c.country("billing.country", &b.Country)
	c.email("billing.email", &b.Email)
	c.line("billing.phone", &b.Phone, false, 25)
	membersEmails(c, "billing.invoiceEmail", &b.InvoiceEmail)
}

// membersFlat lists every field by its dotted path, which names it in field
// errors, in the audit log and in the interface alike.
func membersFlat(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var nested map[string]any
	if err := json.Unmarshal(b, &nested); err != nil {
		return nil, err
	}
	out := map[string]any{}
	var walk func(string, map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if sub, ok := v.(map[string]any); ok {
				walk(prefix+k+".", sub)
			} else {
				out[prefix+k] = v
			}
		}
	}
	walk("", nested)
	return out, nil
}

// membersWithout drops empty values, so creating a member logs what was
// entered instead of forty blanks.
func membersWithout(m map[string]any) map[string]any {
	maps.DeleteFunc(m, func(_ string, v any) bool { return v == nil || v == "" || v == false })
	return m
}

// validate normalises the fields and reports what is wrong. When old is given,
// problems in fields the edit did not touch are left alone, so an imported
// record with a flaw can still be corrected one field at a time.
func (f *MemberFields) validate(ctx context.Context, tx *sql.Tx, id int64, old *MemberFields) error {
	changed := map[string]bool{}
	if old != nil {
		before, err := membersFlat(old)
		if err != nil {
			return err
		}
		after, err := membersFlat(f)
		if err != nil {
			return err
		}
		for k, v := range after {
			changed[k] = before[k] != v
		}
	}
	c := check{}
	c.line("name", &f.Name, true, 255)
	c.line("displayName", &f.DisplayName, false, 30)
	if f.DisplayName == "" {
		f.DisplayName = membersCut(f.Name, 30)
	}
	if f.ShortName = strings.TrimSpace(f.ShortName); f.ShortName == "" {
		c["shortName"] = "required"
	} else if !membersShortName.MatchString(f.ShortName) {
		c["shortName"] = "short_name"
	}
	membersOneOf(c, "kind", f.Kind, membersKinds)
	membersOneOf(c, "status", f.Status, membersStatuses)
	switch {
	case f.ASN != nil:
		if *f.ASN < 1 || *f.ASN > 4294967294 || *f.ASN == 23456 || *f.ASN == 65535 {
			c["asn"] = "asn"
		}
	case f.Kind == "full" || f.Kind == "probono":
		c["asn"] = "required"
	}
	for field, v := range map[string]*int64{"maxPrefixesV4": f.MaxPrefixesV4, "maxPrefixesV6": f.MaxPrefixesV6} {
		if v != nil && (*v < 0 || *v > 10_000_000) {
			c[field] = "range"
		}
	}
	f.MemberNOC.check(c)
	membersDate(c, "joinedOn", &f.JoinedOn)
	membersDate(c, "leftOn", &f.LeftOn)
	if f.JoinedOn == "" {
		c["joinedOn"] = "required"
	}
	if c["leftOn"] == "" && f.LeftOn != "" && f.LeftOn < f.JoinedOn {
		c["leftOn"] = "before_join"
	}
	for name, v := range map[string]*string{"registeredName": &f.Company.RegisteredName, "number": &f.Company.Number, "jurisdiction": &f.Company.Jurisdiction, "address1": &f.Company.Address1,
		"address2": &f.Company.Address2, "address3": &f.Company.Address3, "city": &f.Company.City, "postcode": &f.Company.Postcode} {
		c.line("company."+name, v, false, 255)
	}
	c.country("company.country", &f.Company.Country)
	c.text("company.notes", &f.Company.Notes, false, 65535)
	f.Billing.MemberBillingContact.check(c)
	c.line("billing.vatNumber", &f.Billing.VATNumber, false, 255)
	c.line("billing.vatRate", &f.Billing.VATRate, false, 255)
	c.line("billing.purchaseOrderNumber", &f.Billing.PurchaseOrderNumber, false, 50)
	membersOneOf(c, "billing.invoiceMethod", f.Billing.InvoiceMethod, membersInvoicing)
	membersOneOf(c, "billing.frequency", f.Billing.Frequency, membersFrequencies)
	c.text("billing.notes", &f.Billing.Notes, false, 65535)

	if err := f.checkRouting(ctx, tx, c); err != nil {
		return err
	}
	if err := f.checkRelations(ctx, tx, id, old, c); err != nil {
		return err
	}
	if old != nil {
		// A rule that compares two fields applies when either one changed.
		also := map[string][]string{"asn": {"kind"}, "leftOn": {"joinedOn"}, "resellerId": {"isReseller"}, "asSetV4": {"irrSourceId"}, "asSetV6": {"irrSourceId"}}
		maps.DeleteFunc(c, func(field, _ string) bool {
			return !changed[field] && !slices.ContainsFunc(also[field], func(k string) bool { return changed[k] })
		})
	}
	return c.err()
}

func membersCut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n]))
}

// checkRouting validates the AS-SETs together with the IRR source they are
// looked up in.
func (f *MemberFields) checkRouting(ctx context.Context, tx *sql.Tx, c check) error {
	rs, err := tx.QueryContext(ctx, `SELECT id, sources FROM irr_sources ORDER BY id`)
	type source struct {
		id    int64
		names []string
	}
	known, err := collect(rs, err, func(rs *sql.Rows, s *source) error {
		var names string
		err := rs.Scan(&s.id, &names)
		s.names = strings.FieldsFunc(strings.ToUpper(names), func(r rune) bool { return r == ',' || r == ' ' })
		return err
	})
	if err != nil {
		return err
	}
	if f.IRRSourceID != nil && !slices.ContainsFunc(known, func(s source) bool { return s.id == *f.IRRSourceID }) {
		c["irrSourceId"] = "missing"
	}
	for _, x := range []struct {
		field string
		v     *string
	}{{"asSetV4", &f.AsSetV4}, {"asSetV6", &f.AsSetV6}} {
		if *x.v = strings.TrimSpace(*x.v); *x.v == "" {
			continue
		}
		c.text(x.field, x.v, false, 255)
		set, prefix, ok := membersAsSet(*x.v)
		if !ok {
			c[x.field] = "as_set"
			continue
		}
		*x.v = set
		if prefix == "" {
			continue
		}
		// "RIPE::AS-EXAMPLE" also names the registry. Keep that information
		// instead of dropping it, and say so when it cannot be kept.
		at := slices.IndexFunc(known, func(s source) bool {
			return slices.Contains(s.names, prefix) && (f.IRRSourceID == nil || s.id == *f.IRRSourceID)
		})
		switch {
		case at >= 0:
			f.IRRSourceID = &known[at].id
		case f.IRRSourceID != nil:
			c[x.field] = "irr_source_conflict"
		default:
			c[x.field] = "irr_source_unknown"
		}
	}
	return nil
}

func (f *MemberFields) checkRelations(ctx context.Context, tx *sql.Tx, id int64, old *MemberFields, c check) error {
	if f.IsReseller && f.ResellerID != nil {
		c["resellerId"] = "reseller_resold"
	} else if f.ResellerID != nil {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ? AND is_reseller = 1 AND id <> ?)`, *f.ResellerID, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			c["resellerId"] = "missing"
		}
	}
	if old == nil {
		return nil
	}
	if old.IsReseller && !f.IsReseller {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM members WHERE reseller_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			c["isReseller"] = "has_resold"
		}
	}
	if old.ResellerID != nil && (f.ResellerID == nil || *f.ResellerID != *old.ResellerID) {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM port_links l JOIN ports p ON p.id = l.port_id JOIN port_links fl ON fl.id = l.fanout_link_id OR fl.fanout_link_id = l.id
			JOIN ports fp ON fp.id = fl.port_id WHERE p.member_id = ? AND fp.member_id = ?`, id, *old.ResellerID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			c["resellerId"] = "fanout_in_use"
		}
	}
	// Operators sign in through an internal member. Closing or converting it
	// would lock every one of them out, and so would a leave date once it has
	// passed. By then nobody could correct it any more.
	closing := map[string]bool{"kind": f.Kind != "internal", "status": f.Status == "suspended", "leftOn": f.LeftOn != ""}
	if closing["kind"] || closing["status"] || closing["leftOn"] {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memberships WHERE member_id = ? AND role = 'operator'`, id).Scan(&n); err != nil {
			return err
		}
		for field, bad := range closing {
			if bad && n > 0 && c[field] == "" {
				c[field] = "has_operators"
			}
		}
	}
	return nil
}
