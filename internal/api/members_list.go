package api

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
)

// MemberRow is one line of the member list.
type MemberRow struct {
	ID           int64          `json:"id"`
	Name         string         `json:"name"`
	ShortName    string         `json:"shortName"`
	ASN          *int64         `json:"asn"`
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	State        string         `json:"state"`
	JoinedOn     string         `json:"joinedOn"`
	LeftOn       string         `json:"leftOn"`
	IsReseller   bool           `json:"isReseller"`
	ResellerName string         `json:"resellerName"`
	Tags         []MemberTagRef `json:"tags"`
	Ports        int            `json:"ports"`
	CapacityMbps int64          `json:"capacityMbps"`
	Facilities   []string       `json:"facilities"`
	RSClient     bool           `json:"rsClient"`
	peering      [4]string      // policy, peering email, NOC email, AS-SET; for the export
}

const membersRowColumns = `m.id, m.name, m.short_name, m.asn, m.kind, m.status, coalesce(m.joined_on,''), coalesce(m.left_on,''), m.is_reseller,
	coalesce((SELECT display_name FROM members WHERE id = m.reseller_id),''), ` + membersTagList + `, ` + membersPortCount + `, ` + membersCapacity + `, ` + membersRSClient + `,
	(SELECT json_group_array(DISTINCT f.short_name) FROM ports p JOIN port_links l ON l.port_id = p.id JOIN switch_ports sp ON sp.id = l.switch_port_id
		JOIN switches s ON s.id = sp.switch_id JOIN racks r ON r.id = s.rack_id JOIN facilities f ON f.id = r.facility_id WHERE p.member_id = m.id),
	m.peering_policy, coalesce(m.peering_email,''), coalesce(m.noc_email,''), coalesce(m.as_set_v4,''), `

func (m *MemberRow) scan(rs *sql.Rows) error {
	var tags, facilities string
	if err := rs.Scan(&m.ID, &m.Name, &m.ShortName, &m.ASN, &m.Kind, &m.Status, &m.JoinedOn, &m.LeftOn, &m.IsReseller, &m.ResellerName, &tags, &m.Ports, &m.CapacityMbps, &m.RSClient, &facilities,
		&m.peering[0], &m.peering[1], &m.peering[2], &m.peering[3], &m.State); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(tags), &m.Tags); err != nil {
		return err
	}
	return json.Unmarshal([]byte(facilities), &m.Facilities)
}

var membersASNQuery = regexp.MustCompile(`(?i)^(?:as)?\s*([0-9]{1,10})$`)

// membersWhere turns the filters in the URL into a condition. kind, status and
// tag take several values separated by commas. Former members are left out
// unless state asks for them.
func membersWhere(r *http.Request, search string) (string, []any) {
	v := r.URL.Query()
	where := []string{`1 = 1`}
	var args []any
	add := func(cond string, a ...any) { where, args = append(where, cond), append(args, a...) }
	if q := strings.TrimSpace(v.Get("q")); q != "" {
		asn := int64(-1)
		if m := membersASNQuery.FindStringSubmatch(q); m != nil {
			asn, _ = strconv.ParseInt(m[1], 10, 64)
		}
		add(`(m.asn = ? OR m.name LIKE ? ESCAPE '\' OR m.short_name LIKE ? ESCAPE '\' OR m.display_name LIKE ? ESCAPE '\' OR m.as_set_v4 LIKE ? ESCAPE '\' OR m.as_set_v6 LIKE ? ESCAPE '\'
			OR json_extract(m.company, '$.registeredName') LIKE ? ESCAPE '\')`, asn, search, search, search, search, search, search)
	}
	in := func(key, cond string) {
		var marks []string
		var vals []any
		for _, x := range strings.Split(v.Get(key), ",") {
			if x = strings.TrimSpace(x); x != "" {
				marks, vals = append(marks, "?"), append(vals, x)
			}
		}
		if len(marks) > 0 {
			add(strings.Replace(cond, "@", strings.Join(marks, ","), 1), vals...)
		}
	}
	if v.Get("kind") == "external" { // everybody but the exchange itself
		add(`m.kind <> 'internal'`)
	} else {
		in("kind", `m.kind IN (@)`)
	}
	in("status", `m.status IN (@)`)
	in("tag", `EXISTS (SELECT 1 FROM member_tags mt JOIN tags t ON t.id = mt.tag_id WHERE mt.member_id = m.id AND t.slug COLLATE NOCASE IN (@))`)
	// Where a member is in service, as the page of figures counts it.
	for name, column := range map[string]string{"facility": `k.facility_id`, "infrastructure": `s.infrastructure_id`} {
		if id := portsInt(r, name); id > 0 {
			add(`m.kind <> 'internal' AND EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id AND l.state = 'connected' JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id
				JOIN racks k ON k.id = s.rack_id WHERE p.member_id = m.id AND `+column+` = ?)`, id)
		}
	}
	if id, uses := portsInt(r, "vlan"), v.Get("uses"); id > 0 || uses != "" {
		on := func(also string) string {
			return `EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id WHERE p.member_id = m.id AND iif(? = 0, v.private = 0, v.id = ?)
				AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected')` + also + `)`
		}
		add(`m.kind <> 'internal' AND `+on(``), id, id)
		switch uses {
		case "rs", "no_rs":
			add(map[string]string{"no_rs": `NOT `}[uses]+on(` AND pv.rs_client = 1`), id, id)
		case "ipv6", "no_ipv6":
			add(map[string]string{"no_ipv6": `NOT `}[uses]+on(` AND pv.ipv6_enabled = 1`), id, id)
		}
	}
	switch state := v.Get("state"); state {
	case "all":
	case "left", "leaving", "upcoming":
		add(membersState("m")+` = ?`, state)
	default:
		add(membersState("m") + ` <> 'left'`)
	}
	switch kin := v.Get("reseller"); kin {
	case "":
	case "resellers":
		add(`m.is_reseller = 1`)
	case "resold":
		add(`m.reseller_id IS NOT NULL`)
	case "direct":
		add(`m.reseller_id IS NULL AND m.is_reseller = 0`)
	default:
		id, _ := strconv.ParseInt(kin, 10, 64)
		add(`m.reseller_id = ?`, id)
	}
	return strings.Join(where, " AND "), args
}

var membersSort = map[string]string{
	"name": "m.name COLLATE NOCASE", "asn": "m.asn", "kind": "m.kind", "status": "m.status", "joinedOn": "m.joined_on", "leftOn": "m.left_on", "ports": membersPortCount, "capacity": membersCapacity,
}

func (a *API) membersList(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, membersSort, "name")
	where, args := membersWhere(r, q.Search)
	page := Page[MemberRow]{}
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM members m WHERE `+where, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersRowColumns+membersState("m")+` FROM members m WHERE `+where+` ORDER BY `+q.Order+`, m.id LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, m *MemberRow) error { return m.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

func (a *API) membersCSV(w http.ResponseWriter, r *http.Request) error {
	q := parseList(r, membersSort, "name")
	where, args := membersWhere(r, q.Search)
	rs, err := a.DB.QueryContext(r.Context(), `SELECT `+membersRowColumns+membersState("m")+` FROM members m WHERE `+where+` ORDER BY `+q.Order+`, m.id`, args...)
	rows, err := collect(rs, err, func(rs *sql.Rows, m *MemberRow) error { return m.scan(rs) })
	if err != nil {
		return err
	}
	out := [][]string{{"id", "name", "short_name", "asn", "kind", "status", "state", "joined_on", "left_on", "ports", "capacity_mbps", "facilities", "route_server", "peering_policy", "peering_email", "noc_email", "as_set", "reseller", "tags"}}
	for _, m := range rows {
		asn := ""
		if m.ASN != nil {
			asn = strconv.FormatInt(*m.ASN, 10)
		}
		var tags []string
		for _, t := range m.Tags {
			tags = append(tags, t.Label)
		}
		out = append(out, []string{strconv.FormatInt(m.ID, 10), m.Name, m.ShortName, asn, m.Kind, m.Status, m.State, m.JoinedOn, m.LeftOn, strconv.Itoa(m.Ports), strconv.FormatInt(m.CapacityMbps, 10),
			strings.Join(m.Facilities, " "), strconv.FormatBool(m.RSClient), m.peering[0], m.peering[1], m.peering[2], m.peering[3], m.ResellerName, strings.Join(tags, ", ")})
	}
	return membersSendCSV(w, "members.csv", out)
}

// membersSendCSV marks the file as UTF-8, because spreadsheets otherwise
// garble Chinese names, and defuses cells they would run as a formula.
func membersSendCSV(w http.ResponseWriter, name string, rows [][]string) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte("\ufeff")); err != nil {
		return err
	}
	c := csv.NewWriter(w)
	for _, row := range rows {
		for i, v := range row {
			if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				row[i] = "'" + v
			}
		}
		if err := c.Write(row); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}

type membersOption struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

// membersOptions fills the choices in the member form.
func (a *API) membersOptions(w http.ResponseWriter, r *http.Request) error {
	out := struct {
		Resellers       []membersOption `json:"resellers"`
		IRRSources      []membersOption `json:"irrSources"`
		Facilities      []membersOption `json:"facilities"`
		Infrastructures []membersOption `json:"infrastructures"`
		VLANs           []membersOption `json:"vlans"`
		Jurisdictions   []string        `json:"jurisdictions"`
		PeeringDB       bool            `json:"peeringdb"`       // whether it may be asked
		SignIn          bool            `json:"peeringdbSignIn"` // whether people can sign in with it
	}{}
	ctx := r.Context()
	address, err := membersPeeringDBAddress(ctx, a.DB)
	if err != nil {
		return err
	}
	out.PeeringDB = address != ""
	if _, out.SignIn, err = a.pdbSettings(ctx, a.DB); err != nil {
		return err
	}
	for q, into := range map[string]*[]membersOption{
		`SELECT id, name FROM infrastructures ORDER BY is_primary DESC, name COLLATE NOCASE`:                                                        &out.Infrastructures,
		`SELECT id, name FROM facilities ORDER BY name COLLATE NOCASE`:                                                                              &out.Facilities,
		`SELECT id, name || ' (VLAN ' || tag || ')' FROM vlans WHERE private = 0 ORDER BY name COLLATE NOCASE`:                                      &out.VLANs,
		`SELECT id, display_name FROM members m WHERE is_reseller = 1 AND ` + membersState("m") + ` <> 'left' ORDER BY display_name COLLATE NOCASE`: &out.Resellers,
		`SELECT id, sources || ' (' || host || ')' FROM irr_sources ORDER BY sources, id`:                                                           &out.IRRSources,
	} {
		rs, err := a.DB.QueryContext(ctx, q)
		if *into, err = collect(rs, err, func(rs *sql.Rows, o *membersOption) error { return rs.Scan(&o.ID, &o.Label) }); err != nil {
			return err
		}
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT json_extract(company, '$.jurisdiction') AS j FROM members WHERE j <> '' ORDER BY j`)
	if out.Jurisdictions, err = collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// MemberChecks answers questions about a value while it is being typed. A
// warning does not stop anyone from saving: split memberships share an ASN.
type MemberChecks struct {
	Errors   map[string]string `json:"errors"`
	Warnings []MemberWarning   `json:"warnings"`
}
type MemberWarning struct {
	Field   string      `json:"field"`
	Code    string      `json:"code"`
	Members []MemberRef `json:"members,omitempty"`
}

func (a *API) membersChecks(w http.ResponseWriter, r *http.Request) error {
	v, ctx := r.URL.Query(), r.Context()
	except, _ := strconv.ParseInt(v.Get("except"), 10, 64)
	out := MemberChecks{Errors: map[string]string{}, Warnings: []MemberWarning{}}
	if name := strings.TrimSpace(v.Get("shortName")); name != "" {
		var used bool
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE short_name = ? AND id <> ?)`, name, except).Scan(&used); err != nil {
			return err
		}
		switch {
		case !membersShortName.MatchString(name):
			out.Errors["shortName"] = "short_name"
		case used:
			out.Errors["shortName"] = "taken"
		}
	}
	if asn, err := strconv.ParseInt(v.Get("asn"), 10, 64); err == nil && asn > 0 {
		rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name, asn, `+membersState("m")+` FROM members m WHERE asn = ? AND id <> ? ORDER BY display_name COLLATE NOCASE LIMIT 5`, asn, except)
		same, err := collect(rs, err, func(rs *sql.Rows, m *MemberRef) error { return rs.Scan(&m.ID, &m.Name, &m.ASN, &m.State) })
		if err != nil {
			return err
		}
		if len(same) > 0 {
			out.Warnings = append(out.Warnings, MemberWarning{Field: "asn", Code: "asn_shared", Members: same})
		}
		switch {
		case asn >= 64512 && asn <= 65534, asn >= 4200000000 && asn <= 4294967294:
			out.Warnings = append(out.Warnings, MemberWarning{Field: "asn", Code: "asn_private"})
		case asn >= 64496 && asn <= 64511, asn >= 65536 && asn <= 65551:
			out.Warnings = append(out.Warnings, MemberWarning{Field: "asn", Code: "asn_documentation"})
		}
	}
	return httpx.JSON(w, 200, out)
}
