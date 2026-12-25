package api

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/ixf"
	"peerloom/internal/settings"
)

// SearchHit is one answer. Detail holds data only, such as names and
// addresses; State and Seen are codes the interface translates.
type SearchHit struct {
	Type     string   `json:"type"`
	ID       int64    `json:"id"`
	Title    string   `json:"title"`
	Detail   []string `json:"detail"`
	State    string   `json:"state,omitempty"`
	Seen     string   `json:"seen,omitempty"`    // last time a MAC address was observed
	Slug     string   `json:"slug,omitempty"`    // short name of a member, handle of a router, name of a switch port, address of a page
	TitleZh  string   `json:"titleZh,omitempty"` // of a page that has one in both languages
	MemberID int64    `json:"memberId,omitempty"`
	PortID   int64    `json:"portId,omitempty"`
	SwitchID int64    `json:"switchId,omitempty"` // the switch of a switch port
	VLANID   int64    `json:"vlanId,omitempty"`   // the VLAN of an address
	rank     int      // 0 is an exact identifier
}

type searchGroup struct {
	Type  string      `json:"type"`
	Items []SearchHit `json:"items"`
}

// searchOrder decides between groups whose best hit is equally good.
var searchOrder = []string{"address", "mac", "cross_connect", "member", "port", "switch_port", "switch", "router", "vlan", "subnet", "user", "contact", "facility", "rack", "panel", "document", "page", "mail"}

// platformSearch understands every way people write an identifier. It tries
// all readings that fit instead of picking one: "100" is an ASN, a VLAN tag
// and a cross-connect number.
func (a *API) platformSearch(w http.ResponseWriter, r *http.Request) error {
	v := r.URL.Query()
	text := strings.Join(strings.Fields(v.Get("q")), " ")
	limit, _ := strconv.Atoi(v.Get("limit"))
	if limit < 1 || limit > 25 {
		limit = 8
	}
	groups := []searchGroup{}
	if utf8.RuneCountInString(text) > 200 {
		return httpx.Invalid(map[string]string{"q": "too_long"})
	}
	if text != "" {
		tx, err := a.DB.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		s := &search{ctx: r.Context(), q: tx, who: identity.From(r.Context()), limit: limit, found: map[string][]SearchHit{}}
		s.operator = s.who.Role == identity.Operator
		if s.shared, err = a.has(s.ctx, s.who, fnDocuments); err != nil {
			return err
		}
		s.run(text)
		if s.err != nil {
			return s.err
		}
		groups = s.groups()
	}
	return httpx.JSON(w, 200, map[string]any{"query": text, "groups": groups})
}

type search struct {
	ctx      context.Context
	q        platformQuery
	who      *identity.Principal
	operator bool
	shared   bool // whether the reader has documents, see functions.go
	limit    int
	found    map[string][]SearchHit
	err      error
}

var (
	searchASN    = regexp.MustCompile(`^(?i:as ?)?([0-9]{1,10})$`)
	searchPatch  = regexp.MustCompile(`^(?i:ppp)[- ]?0*([1-9][0-9]{0,14})$`)
	searchMAC    = regexp.MustCompile(`^(?i)([0-9a-f]{6,12}|[0-9a-f]{2}([:-][0-9a-f]{2}){2,5}[:-]?|[0-9a-f]{4}([.-][0-9a-f]{1,4}){1,2}\.?|[0-9a-f]{2}( [0-9a-f]{2}){5})$`)
	searchTail4  = regexp.MustCompile(`^(\.[0-9]{1,3}){1,3}$`)
	searchHead4  = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){1,2}\.?$`)
	searchTail6  = regexp.MustCompile(`^(?i)::?[0-9a-f]{1,4}(:[0-9a-f]{1,4}){0,6}$`)
	searchHead6  = regexp.MustCompile(`^(?i)[0-9a-f]{1,4}(:[0-9a-f]{1,4}){1,6}::?$`)
	searchASSet  = regexp.MustCompile(`^(?i)([a-z0-9-]+::)?(as[0-9]+:)*as-[a-z0-9_:-]+$`)
	searchEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
)

func (s *search) run(text string) {
	if ref, ok := strings.CutPrefix(strings.ToLower(text), "xc:"); ok {
		s.crossConnects(0, strings.TrimSpace(ref))
		return
	}
	if name, ok := strings.CutPrefix(text, "@"); ok {
		s.people(name, false)
		return
	}
	if m := searchPatch.FindStringSubmatch(text); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		s.crossConnects(n, "")
	}
	if m := searchASN.FindStringSubmatch(text); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		s.members(`m.asn = ?1`, 0, n)
		if m[1] == text { // "as100" can only be an AS number
			s.vlans(`v.tag = ?1`, 1, n)
			s.crossConnects(n, "")
		}
	}
	if searchASSet.MatchString(text) {
		set := strings.ToUpper(text)
		if _, name, ok := strings.Cut(set, "::"); ok {
			set = name // "RIPE::AS-FOO" names the registry first
		}
		s.members(`upper(m.as_set_v4) = ?1 OR upper(m.as_set_v6) = ?1`, 0, set)
	}
	if searchMAC.MatchString(text) {
		s.macs(strings.ToLower(strings.NewReplacer(":", "", ".", "", "-", "", " ", "").Replace(text)))
	}
	if ip, err := netip.ParseAddr(text); err == nil && ip.Zone() == "" {
		s.address(ip.Unmap())
	} else if p, err := netip.ParsePrefix(text); err == nil {
		s.subnet(p.Masked())
	}
	switch lower := strings.ToLower(text); {
	case searchTail4.MatchString(text), searchTail6.MatchString(text):
		s.addresses(`%`+strings.Replace(lower, "::", ":", 1), 1)
	case searchHead4.MatchString(text):
		s.addresses(strings.TrimSuffix(text, ".")+".%", 2)
	case searchHead6.MatchString(text):
		s.addresses(lower+"%", 2)
	}
	if len(text) >= 2 { // one Latin letter matches everything, one Chinese character does not
		if strings.Contains(text, "@") {
			s.people(text, true)
			s.mail(text)
		}
		s.words(text)
	}
}

// add runs a query whose columns are id, title, state and then any details,
// and keeps the first s.limit rows per type.
func (s *search) add(kind string, rank int, scan func(*sql.Rows, *SearchHit) error, query string, args ...any) {
	if s.err != nil {
		return
	}
	rs, err := s.q.QueryContext(s.ctx, query+` LIMIT `+strconv.Itoa(s.limit), args...)
	list, err := collect(rs, err, func(rs *sql.Rows, h *SearchHit) error {
		h.Type, h.rank, h.Detail = kind, rank, []string{}
		return scan(rs, h)
	})
	if s.err = err; err == nil {
		s.found[kind] = append(s.found[kind], list...)
	}
}

func (h *SearchHit) detail(v ...string) {
	for _, s := range v {
		if s != "" {
			h.Detail = append(h.Detail, s)
		}
	}
}

func (s *search) groups() []searchGroup {
	out := []searchGroup{}
	for _, kind := range searchOrder {
		hits := s.found[kind]
		slices.SortStableFunc(hits, func(a, b SearchHit) int { return cmp.Compare(a.rank, b.rank) })
		kept, seen := []SearchHit{}, map[string]bool{}
		for _, h := range hits {
			key := strconv.FormatInt(h.ID, 10)
			if kind == "mac" || kind == "address" {
				key += h.Title + strconv.FormatInt(h.PortID, 10)
			}
			if !seen[key] && len(kept) < s.limit {
				seen[key] = true
				kept = append(kept, h)
			}
		}
		if len(kept) > 0 {
			out = append(out, searchGroup{kind, kept})
		}
	}
	slices.SortStableFunc(out, func(a, b searchGroup) int { return cmp.Compare(a.Items[0].rank, b.Items[0].rank) })
	return out
}

func asn(n sql.NullInt64) string {
	if !n.Valid {
		return ""
	}
	return "AS" + strconv.FormatInt(n.Int64, 10)
}

// members finds member records. Operators see everyone; members see what the
// directory shows them: current members and the exchange's own record.
func (s *search) members(where string, rank int, args ...any) {
	if !s.operator {
		where = `(` + where + `) AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= ` + settings.Today + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.Today + `)`
	}
	s.add("member", rank, func(rs *sql.Rows, h *SearchHit) error {
		var n sql.NullInt64
		var left bool
		if err := rs.Scan(&h.ID, &h.Title, &h.Slug, &n, &h.State, &left); err != nil {
			return err
		}
		if left {
			h.State = "left"
		}
		h.MemberID = h.ID
		h.detail(asn(n))
		return nil
	}, `SELECT m.id, m.name, m.short_name, m.asn, m.status, coalesce(m.left_on < `+settings.Today+`, 0) FROM members m WHERE `+where+` ORDER BY coalesce(m.left_on < `+settings.Today+`, 0), m.name`, args...)
}

// pages are those that the exchange has written, in as far as the reader's role
// may open them.
func (s *search) pages(where string, rank int, args ...any) {
	for _, role := range documentRoles(s.who) {
		args = append(args, role)
	}
	roles := strings.Repeat(",?", len(documentRoles(s.who)))[1:]
	s.add("page", rank, func(rs *sql.Rows, h *SearchHit) error { return rs.Scan(&h.ID, &h.Slug, &h.Title, &h.TitleZh) },
		`SELECT p.id, p.slug, iif(p.title_en = '', p.title_zh, p.title_en), iif(p.title_en = '', '', p.title_zh) FROM pages p WHERE `+where+` AND p.min_role IN (`+roles+`) ORDER BY p.position, p.id`, args...)
}

func (s *search) vlans(where string, rank int, args ...any) {
	if !s.operator {
		return
	}
	s.add("vlan", rank, func(rs *sql.Rows, h *SearchHit) error {
		var tag, infra string
		err := rs.Scan(&h.ID, &h.Title, &tag, &infra)
		h.detail("VLAN "+tag, infra)
		return err
	}, `SELECT v.id, v.name, v.tag, i.name FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE `+where+` ORDER BY v.tag, v.id`, args...)
}

// own limits rows to the caller's member unless they run the exchange. Its two
// arguments are numbers 8 and 9, which scoped fills in.
const own = ` AND (?8 OR p.member_id = ?9) `

func (s *search) scoped(args ...any) []any {
	out := make([]any, 9)
	copy(out, args)
	out[7], out[8] = s.operator, s.who.MemberID
	return out
}

// placeOf names the switch ports a port uses, for example "sw1 Ethernet12".
const placeOf = `coalesce((SELECT group_concat(sw.name || ' ' || sp.name, ', ' ORDER BY l.id) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches sw ON sw.id = sp.switch_id WHERE l.port_id = p.id), '')`

const addressRows = `SELECT ip.id, ip.vlan_id, ip.address, coalesce(ip.reserved_for,''), v.name, coalesce(p.id,0), coalesce(m.id,0), coalesce(m.display_name,''), CASE WHEN p.id IS NULL THEN '' ELSE ` + placeOf + ` END,
		coalesce((SELECT r.name FROM routers r WHERE r.vlan_id = ip.vlan_id AND r.peering_ip = ip.address ORDER BY r.id LIMIT 1), '')
	FROM ip_addresses ip JOIN vlans v ON v.id = ip.vlan_id LEFT JOIN port_vlans pv ON pv.ipv4_id = ip.id OR pv.ipv6_id = ip.id LEFT JOIN ports p ON p.id = pv.port_id LEFT JOIN members m ON m.id = p.member_id WHERE `

func scanAddress(rs *sql.Rows, h *SearchHit) error {
	var reserved, vlan, member, place, router string
	if err := rs.Scan(&h.ID, &h.VLANID, &h.Title, &reserved, &vlan, &h.PortID, &h.MemberID, &member, &place, &router); err != nil {
		return err
	}
	switch {
	case h.PortID != 0:
		h.State = "assigned"
	case router != "":
		h.State = "router"
	case reserved != "":
		h.State = "reserved"
	default:
		h.State = "free"
	}
	if h.State == "reserved" {
		h.detail(reserved)
	}
	h.detail(member, router, place, vlan)
	return nil
}

func (s *search) addresses(pattern string, rank int) {
	s.add("address", rank, scanAddress, addressRows+`ip.address LIKE ?1`+own+`ORDER BY p.id IS NULL, ip.sort_key, ip.vlan_id`, s.scoped(pattern)...)
}

// address answers "what is this address", also for one nobody uses.
func (s *search) address(ip netip.Addr) {
	s.add("address", 0, scanAddress, addressRows+`ip.address = ?1`+own+`ORDER BY p.id IS NULL, ip.vlan_id`, s.scoped(ip.String())...)
	if !s.operator {
		return
	}
	s.add("router", 0, scanRouter, routerRows+`r.peering_ip = ?1 OR r.router_id = ?1 OR r.mgmt_host = ?1 ORDER BY r.handle`, ip.String())
	s.add("switch", 0, scanSwitch, switchRows+`s.mgmt_ipv4 = ?1 OR s.mgmt_ipv6 = ?1 OR s.loopback_ip = ?1 ORDER BY s.name`, ip.String())
	if s.err != nil || len(s.found["address"]) > 0 {
		return
	}
	for _, n := range s.subnets() {
		if n.prefix.Contains(ip) {
			h := SearchHit{Type: "address", VLANID: n.vlan, Title: ip.String(), State: "not_listed", Detail: []string{n.name, n.prefix.String()}}
			s.found["address"] = append(s.found["address"], h)
		}
	}
}

type searchSubnet struct {
	vlan   int64
	name   string
	prefix netip.Prefix
}

func (s *search) subnets() []searchSubnet {
	rs, err := s.q.QueryContext(s.ctx, `SELECT n.vlan_id, v.name, n.prefix FROM subnets n JOIN vlans v ON v.id = n.vlan_id ORDER BY n.vlan_id, n.family`)
	list, err := collect(rs, err, func(rs *sql.Rows, x *searchSubnet) error {
		var p string
		if err := rs.Scan(&x.vlan, &x.name, &p); err != nil {
			return err
		}
		x.prefix, _ = netip.ParsePrefix(p) // a damaged row matches nothing
		return nil
	})
	s.err = err
	return list
}

func (s *search) subnet(p netip.Prefix) {
	if !s.operator || s.err != nil {
		return
	}
	for _, n := range s.subnets() {
		if n.prefix.IsValid() && n.prefix.Overlaps(p) {
			h := SearchHit{Type: "subnet", ID: n.vlan, Title: n.prefix.String(), Detail: []string{n.name}, rank: 1}
			if n.prefix == p {
				h.rank = 0
			}
			s.found["subnet"] = append(s.found["subnet"], h)
		}
	}
}

// macs looks at configured, observed and equipment addresses. digits is lower
// case hex, 6 to 12 characters.
func (s *search) macs(digits string) {
	rank := 0
	if len(digits) < 12 {
		rank = 1
	}
	var vendor string
	// The longest matching block wins: vendors may own 24, 28 or 36 bits.
	s.err = s.q.QueryRowContext(s.ctx, `SELECT coalesce((SELECT organisation FROM oui WHERE lower(prefix) IN (substr(?1,1,9), substr(?1,1,7), substr(?1,1,6)) ORDER BY length(prefix) DESC LIMIT 1), '')`, digits).Scan(&vendor)
	scan := func(state string) func(*sql.Rows, *SearchHit) error {
		return func(rs *sql.Rows, h *SearchHit) error {
			var member, place, vlan string
			if err := rs.Scan(&h.ID, &h.Title, &h.Seen, &h.PortID, &h.MemberID, &member, &place, &vlan); err != nil {
				return err
			}
			if h.State = state; state == "configured" && h.Seen != "" {
				h.State = "configured_seen"
			}
			h.Title = ixf.Colons(h.Title)
			h.detail(member, place, vlan, vendor)
			return nil
		}
	}
	pattern := digits + "%"
	s.add("mac", rank, scan("configured"), `SELECT pv.id, x.mac, coalesce((SELECT l.last_seen FROM learned_macs l WHERE l.port_id = p.id AND l.vlan_id = pv.vlan_id AND l.mac = x.mac),''), p.id, m.id, m.display_name, `+placeOf+`, v.name
		FROM port_macs x JOIN port_vlans pv ON pv.id = x.port_vlan_id JOIN vlans v ON v.id = pv.vlan_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE x.mac LIKE ?1`+own+`ORDER BY x.mac, pv.id`, s.scoped(pattern)...)
	s.add("mac", rank, scan("seen"), `SELECT 0, x.mac, x.last_seen, p.id, m.id, m.display_name, `+placeOf+`, v.name
		FROM learned_macs x JOIN vlans v ON v.id = x.vlan_id JOIN ports p ON p.id = x.port_id JOIN members m ON m.id = p.member_id
		WHERE x.mac LIKE ?1 AND NOT EXISTS (SELECT 1 FROM port_macs c JOIN port_vlans pv ON pv.id = c.port_vlan_id WHERE pv.port_id = x.port_id AND c.vlan_id = x.vlan_id AND c.mac = x.mac)`+own+`ORDER BY x.last_seen DESC`, s.scoped(pattern)...)
	if s.operator {
		plain := `lower(replace(replace(replace(%s,':',''),'-',''),'.',''))`
		s.add("switch", rank, scanSwitch, switchRows+strings.Replace(plain, "%s", "s.mgmt_mac", 1)+` LIKE ?1 ORDER BY s.name`, pattern)
		s.add("switch_port", rank, s.scanSwitchPort, switchPortRows+strings.Replace(plain, "%s", "sp.mac", 1)+` LIKE ?1 ORDER BY s.name, sp.id`, pattern)
	}
}

// crossConnects finds a patch port by its printed number, or by the text of a
// facility or ticket reference.
func (s *search) crossConnects(id int64, ref string) {
	where, args := `x.id = ?1`, []any{id}
	if ref != "" {
		where, args = `(x.colo_circuit_ref LIKE ?1 ESCAPE '\' OR x.colo_billing_ref LIKE ?1 ESCAPE '\' OR ?8 AND x.ticket_ref LIKE ?1 ESCAPE '\')`, []any{"%" + searchEscape.Replace(ref) + "%"}
	} else if id == 0 {
		return
	}
	s.add("cross_connect", 0, func(rs *sql.Rows, h *SearchHit) error {
		var panel, member, circuit string
		if err := rs.Scan(&h.ID, &panel, &h.State, &h.MemberID, &member, &circuit); err != nil {
			return err
		}
		h.Title = "PPP-" + strings.Repeat("0", max(0, 5-len(strconv.FormatInt(h.ID, 10)))) + strconv.FormatInt(h.ID, 10)
		h.detail(member, panel, circuit)
		return nil
	}, `SELECT x.id, `+patchPlaceSQL("x")+`, x.state, coalesce(x.member_id,0), coalesce(m.display_name,''), coalesce(x.colo_circuit_ref,'') FROM patch_ports x JOIN patch_panels pp ON pp.id = x.panel_id LEFT JOIN members m ON m.id = x.member_id
		WHERE `+where+strings.ReplaceAll(own, "p.member_id", "x.member_id")+`ORDER BY x.id`, s.scoped(args...)...)
}

// people finds users and contacts by name, username or whole mail address.
func (s *search) people(text string, email bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	pattern, rank := "%"+searchEscape.Replace(text)+"%", 1
	users, contacts := `(u.username LIKE ?1 ESCAPE '\' OR u.name LIKE ?1 ESCAPE '\')`, `c.name LIKE ?1 ESCAPE '\'`
	if email {
		pattern, rank = text, 0
		users, contacts = `u.email = ?1 COLLATE NOCASE`, `c.email = ?1 COLLATE NOCASE`
	}
	// A person's address is shown to operators and to the member's managers.
	mail := s.who.Role.AtLeast(identity.Manager)
	if email && !mail {
		return
	}
	s.add("user", rank, func(rs *sql.Rows, h *SearchHit) error {
		var name, address, members string
		var disabled bool
		if err := rs.Scan(&h.ID, &h.Title, &name, &address, &disabled, &members, &h.MemberID); err != nil {
			return err
		}
		if disabled {
			h.State = "disabled"
		}
		if !mail {
			address = ""
		}
		h.detail(name, address, members)
		return nil
	}, `SELECT u.id, u.username, u.name, u.email, u.disabled, coalesce((SELECT group_concat(m.display_name, ', ' ORDER BY m.display_name) FROM memberships p JOIN members m ON m.id = p.member_id WHERE p.user_id = u.id`+own+`), ''),
			coalesce((SELECT min(p.member_id) FROM memberships p WHERE p.user_id = u.id`+own+`), 0)
		FROM users u WHERE `+users+` AND (?8 OR EXISTS (SELECT 1 FROM memberships p WHERE p.user_id = u.id AND p.member_id = ?9)) ORDER BY u.username`, s.scoped(pattern)...)
	if mail {
		s.add("contact", rank+1, func(rs *sql.Rows, h *SearchHit) error {
			var address, member string
			err := rs.Scan(&h.ID, &h.Title, &address, &member, &h.MemberID)
			h.detail(address, member)
			return err
		}, `SELECT c.id, c.name, coalesce(c.email,''), m.display_name, m.id FROM contacts c JOIN members m ON m.id = c.member_id WHERE `+contacts+strings.ReplaceAll(own, "p.member_id", "c.member_id")+`ORDER BY c.name, c.id`, s.scoped(pattern)...)
	}
}

// mail finds what the platform sent to an address lately, to answer "I never
// got it".
func (s *search) mail(address string) {
	if !s.operator {
		return
	}
	s.add("mail", 3, func(rs *sql.Rows, h *SearchHit) error {
		var to, at string
		err := rs.Scan(&h.ID, &h.Title, &h.State, &to, &at)
		h.detail(to, at)
		return err
	}, `SELECT r.id, m.subject, r.status, r.address, substr(m.created_at, 1, 10) FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id WHERE r.address = ?1 ORDER BY r.id DESC`, address)
}

const (
	switchRows     = `SELECT s.id, s.name, f.name, coalesce(s.model,''), s.active FROM switches s JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id WHERE `
	routerRows     = `SELECT r.id, r.name, r.handle, r.peering_ip, v.name FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE `
	switchPortRows = `SELECT sp.id, s.id, s.name || ' ' || sp.name, sp.name, sp.role, coalesce(l.port_id,0), coalesce(m.id,0), coalesce(m.display_name,''), coalesce(l.state,'')
		FROM switch_ports sp JOIN switches s ON s.id = sp.switch_id LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports p ON p.id = l.port_id LEFT JOIN members m ON m.id = p.member_id WHERE `
)

func scanSwitch(rs *sql.Rows, h *SearchHit) error {
	var facility, model string
	var active bool
	err := rs.Scan(&h.ID, &h.Title, &facility, &model, &active)
	if !active {
		h.State = "inactive"
	}
	h.detail(facility, model)
	return err
}

func scanRouter(rs *sql.Rows, h *SearchHit) error {
	var ip, vlan string
	err := rs.Scan(&h.ID, &h.Title, &h.Slug, &ip, &vlan)
	h.detail(h.Slug, ip, vlan)
	return err
}

func (s *search) scanSwitchPort(rs *sql.Rows, h *SearchHit) error {
	var role, member string
	if err := rs.Scan(&h.ID, &h.SwitchID, &h.Title, &h.Slug, &role, &h.PortID, &h.MemberID, &member, &h.State); err != nil {
		return err
	}
	if h.PortID == 0 {
		h.State = "unused"
	}
	h.detail(member)
	return nil
}

// words matches names. Every word must occur, so "sw1 eth12" finds a port.
func (s *search) words(text string) {
	escaped := searchEscape.Replace(text)
	for i, form := range []string{escaped, escaped + "%", "%" + escaped + "%"} {
		where := `m.name LIKE ?1 ESCAPE '\' OR m.display_name LIKE ?1 ESCAPE '\' OR m.short_name LIKE ?1 ESCAPE '\'`
		if s.operator && i == 2 {
			where += ` OR EXISTS (SELECT 1 FROM json_each(m.company) WHERE type = 'text' AND value LIKE ?1 ESCAPE '\')`
		}
		s.members(where, i, form)
	}
	all := func(column string) (string, []any) {
		var parts []string
		args := []any{}
		for i, w := range strings.Fields(escaped) {
			if i == 6 {
				break // more words than any name needs
			}
			parts, args = append(parts, column+` LIKE ?`+strconv.Itoa(i+1)+` ESCAPE '\'`), append(args, "%"+w+"%")
		}
		return `(` + strings.Join(parts, " AND ") + `)`, args
	}
	where, args := all(`(sw.name || ' ' || sp.name || ' ' || coalesce(sp.if_name,''))`)
	named, _ := all(`(coalesce(p.name,'') || ' ' || coalesce(p.description,''))`)
	if !s.operator {
		s.add("port", 2, func(rs *sql.Rows, h *SearchHit) error {
			var place string
			err := rs.Scan(&h.ID, &h.Title, &place, &h.MemberID)
			if place != "" && h.Title != "" {
				h.detail(place)
			}
			if h.Title == "" {
				h.Title = place
			}
			h.PortID = h.ID
			return err
		}, `SELECT p.id, coalesce(p.name,''), `+placeOf+`, p.member_id FROM ports p WHERE (`+named+` OR EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches sw ON sw.id = sp.switch_id WHERE l.port_id = p.id AND `+where+`))`+own+`ORDER BY p.id`, s.scoped(args...)...)
	} else {
		where, args = all(`(s.name || ' ' || sp.name || ' ' || coalesce(sp.if_name,''))`)
		one, _ := all(`s.name`)
		s.add("switch", 2, scanSwitch, switchRows+strings.ReplaceAll(one, "s.name", "(s.name || ' ' || s.hostname || ' ' || coalesce(s.serial,''))")+` ORDER BY s.name`, args...)
		// Naming only the switch would list all its ports, which helps nobody.
		s.add("switch_port", 3, s.scanSwitchPort, switchPortRows+where+` AND NOT (`+one+`) ORDER BY s.name, sp.if_index, sp.id`, args...)
		where, args = all(`(r.name || ' ' || r.handle || ' ' || r.short_name)`)
		s.add("router", 2, scanRouter, routerRows+where+` ORDER BY r.handle`, args...)
		where, args = all(`(v.name || ' ' || v.config_name)`)
		s.vlans(where, 3, args...)
		where, args = all(`(f.name || ' ' || f.short_name || ' ' || coalesce(f.city,''))`)
		s.add("facility", 3, func(rs *sql.Rows, h *SearchHit) error {
			var city string
			err := rs.Scan(&h.ID, &h.Title, &city)
			h.detail(city)
			return err
		}, `SELECT f.id, f.name, coalesce(f.city,'') FROM facilities f WHERE `+where+` ORDER BY f.name`, args...)
		place := func(rs *sql.Rows, h *SearchHit) error {
			var facility string
			err := rs.Scan(&h.ID, &h.Title, &facility)
			h.detail(facility)
			return err
		}
		where, args = all(`(k.name || ' ' || coalesce(k.colo_reference,''))`)
		s.add("rack", 4, place, `SELECT k.id, k.name, f.name FROM racks k JOIN facilities f ON f.id = k.facility_id WHERE `+where+` ORDER BY k.name`, args...)
		where, args = all(`(x.name || ' ' || x.colo_reference)`)
		s.add("panel", 4, place, `SELECT x.id, x.name, f.name FROM patch_panels x JOIN racks k ON k.id = x.rack_id JOIN facilities f ON f.id = k.facility_id WHERE `+where+` ORDER BY x.name`, args...)
	}
	if !strings.Contains(text, "@") {
		s.people(text, false)
	}
	for i, column := range []string{`(p.title_en || ' ' || p.title_zh || ' ' || p.slug)`, `(p.body_en || ' ' || p.body_zh)`} {
		where, args = all(column)
		s.pages(where, 3+2*i, args...)
	}
	if !s.shared {
		return
	}
	where, args = all(`d.name`)
	roles := []any{}
	for _, role := range documentRoles(s.who) {
		roles = append(roles, role)
	}
	numbered := s.scoped(args...)
	marks := strings.Repeat(",?", len(roles))[1:]
	s.add("document", 4, func(rs *sql.Rows, h *SearchHit) error {
		var member string
		err := rs.Scan(&h.ID, &h.Title, &h.MemberID, &member)
		h.detail(member)
		return err
	}, `SELECT d.id, d.name, coalesce(d.member_id,0), coalesce(m.display_name,'') FROM documents d LEFT JOIN members m ON m.id = d.member_id
		WHERE `+where+` AND (d.member_id IS NULL OR ?8 OR d.member_id = ?9) AND d.min_role IN (`+marks+`) ORDER BY d.name, d.id`, append(numbered, roles...)...)
}
