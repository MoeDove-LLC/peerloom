package api

import (
	"cmp"
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
	tmpl "peerloom/internal/texts"
)

// platformNagios serves object files for Nagios. Host names, group names and
// the parent objects are part of the contract: existing base files refer to them.
// The texts are templates, see templates_outputs.go; what they get is made here.
func (a *API) platformNagios(r chi.Router) {
	for path, output := range map[string]string{
		"/nagios/customers/{vlan}/{protocol}":                               "nagios-members",
		"/nagios/customers/{vlan}/{protocol}/{template}":                    "nagios-members",
		"/nagios/switches/{infra}":                                          "nagios-switches",
		"/nagios/switches/{infra}/{template}":                               "nagios-switches",
		"/nagios/birdseye-daemons":                                          "nagios-daemons",
		"/nagios/birdseye-daemons/{template}":                               "nagios-daemons",
		"/nagios/birdseye-daemons/{template}/{vlan}":                        "nagios-daemons",
		"/nagios/birdseye-bgp-sessions/{vlan}/{protocol}/{type}":            "nagios-sessions",
		"/nagios/birdseye-bgp-sessions/{vlan}/{protocol}/{type}/{template}": "nagios-sessions",
	} {
		h := httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			return a.templateAnswer(w, r, output)
		})
		r.Method("GET", path, h)
		r.Method("POST", path, h)
	}
}

// platformSlug keeps lower-case letters, digits and hyphens.
func platformSlug(s string) string {
	return strings.Map(func(r rune) rune {
		if r = unicode.ToLower(r); r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return -1
	}, s)
}

func nagiosMemberHost(name string, asn int64, family int, vlan, attachment int64) string {
	return fmt.Sprintf("%s-as%d-ipv%d-vlanid%d-vliid%d", tmpl.Slug(name), asn, family, vlan, attachment)
}

// nagiosText makes a value safe on one line: ";" starts a comment, a line break
// would end the directive, and "\" at the end would take in the next line.
func nagiosText(s string) string {
	return strings.TrimRight(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ';' {
			return ' '
		}
		return r
	}, s)), ` \`)
}

// nagiosGroup is never empty: Nagios refuses such a group.
type nagiosGroup struct {
	Name, Alias string
	Members     []string // host names
}

type nagiosGroups struct {
	order   []string
	alias   map[string]string
	members map[string][]string
}

func (g *nagiosGroups) add(name, alias, host string) {
	if g.alias == nil {
		g.alias, g.members = map[string]string{}, map[string][]string{}
	}
	if _, ok := g.alias[name]; !ok {
		g.order, g.alias[name] = append(g.order, name), alias
	}
	g.members[name] = append(g.members[name], host)
}

func (g *nagiosGroups) list() []nagiosGroup {
	out := []nagiosGroup{}
	slices.Sort(g.order)
	for _, n := range g.order {
		out = append(out, nagiosGroup{n, nagiosText(g.alias[n]), slices.Compact(slices.Sorted(slices.Values(g.members[n])))})
	}
	return out
}

var nagiosParent = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}(,[A-Za-z0-9_.-]{1,100})*$`)

// nagiosParents reads the names of the base objects, which callers may
// override. They end up in the file, so nothing but a name is accepted.
func nagiosParents(r *http.Request, names map[string]string) (map[string]string, error) {
	c, out := check{}, map[string]string{}
	for field, value := range names {
		if v := strings.TrimSpace(r.FormValue(field)); v != "" {
			if value = v; !nagiosParent.MatchString(v) {
				c[field] = "characters"
			}
		}
		out[field] = value
	}
	return out, c.err()
}

func nagiosNumber(r *http.Request, param string) (int64, error) {
	n, err := strconv.ParseInt(chi.URLParam(r, param), 10, 64)
	if err != nil || n < 1 {
		return 0, httpx.NotFound("Record")
	}
	return n, nil
}

func (a *API) nagiosVLAN(r *http.Request) (id int64, name string, family int, err error) {
	if id, err = nagiosNumber(r, "vlan"); err != nil {
		return
	}
	switch chi.URLParam(r, "protocol") {
	case "4":
		family = 4
	case "6":
		family = 6
	default:
		return id, "", 0, httpx.NotFound("Protocol")
	}
	if err = a.DB.QueryRowContext(r.Context(), `SELECT name FROM vlans WHERE id = ?`, id).Scan(&name); err == sql.ErrNoRows {
		err = httpx.NotFound("VLAN")
	}
	return
}

// nagiosVLANData is a VLAN as a template sees it.
type nagiosVLANData struct {
	ID         int64
	Name       string
	Tag        int
	ConfigName string
}

func (a *API) nagiosVLANData(r *http.Request, id int64) (v nagiosVLANData, err error) {
	v.ID = id
	err = a.DB.QueryRowContext(r.Context(), `SELECT name, tag, config_name FROM vlans WHERE id = ?`, id).Scan(&v.Name, &v.Tag, &v.ConfigName)
	v.Name, v.ConfigName = nagiosText(v.Name), nagiosText(v.ConfigName)
	return v, err
}

// nagiosConnection is a port VLAN of a member at one switch. A LAG across two
// switches appears twice, the second time with Again.
type nagiosConnection struct {
	ID                             int64 // of the port VLAN
	Member, DisplayName, ShortName string
	MemberID, ASN                  int64
	ASSet                          string // for the protocol
	MemberMaxPrefixes, MaxPrefixes int64
	Host                           string // its name in Nagios
	Address, Hostname              string
	Enabled, Ping, Busy, RouteServer, AS112, MonitorBGP,
	IRRFilter, MoreSpecifics, HasMD5 bool
	SwitchID                             int64
	Switch                               string
	RackID                               int64
	Rack                                 string
	FacilityID                           int64
	Facility, FacilityShort, FacilityTag string
	Usable                               bool // has an address, an AS number and the protocol switched on
	Again                                bool
}

// nagiosConnections lists the ports of current, active members on a VLAN, once
// for every switch their connected links reach.
func (a *API) nagiosConnections(r *http.Request, vlan int64, family int) ([]nagiosConnection, error) {
	f := strconv.Itoa(family)
	v := "pv.ipv" + f
	seen := map[int64]bool{}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT DISTINCT pv.id, m.id, coalesce(m.asn,0), m.name, m.display_name, m.short_name, coalesce(m.as_set_v`+f+`,''), coalesce(m.max_prefixes_v`+f+`,0), coalesce(`+v+`_max_prefixes,0),
			coalesce(ip.address,''), coalesce(`+v+`_hostname,''), `+v+`_enabled, `+v+`_ping, pv.busy_host, pv.rs_client, pv.as112_client, `+v+`_monitor_bgp, pv.irr_filter, pv.allow_more_specifics, coalesce(`+v+`_md5_enc,'') <> '',
			s.id, s.name, k.id, k.name, f.id, f.name, f.short_name, f.tag
		FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN port_links l ON l.port_id = p.id AND l.state = 'connected'
		JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id
		LEFT JOIN ip_addresses ip ON ip.id = `+v+`_id
		WHERE pv.vlan_id = ?1 AND m.kind <> 'associate' AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= `+settings.Today+`) AND (m.left_on IS NULL OR m.left_on >= `+settings.Today+`)
		ORDER BY m.asn, pv.id, s.name`, vlan)
	return collect(rs, err, func(rs *sql.Rows, x *nagiosConnection) error {
		err := rs.Scan(&x.ID, &x.MemberID, &x.ASN, &x.Member, &x.DisplayName, &x.ShortName, &x.ASSet, &x.MemberMaxPrefixes, &x.MaxPrefixes,
			&x.Address, &x.Hostname, &x.Enabled, &x.Ping, &x.Busy, &x.RouteServer, &x.AS112, &x.MonitorBGP, &x.IRRFilter, &x.MoreSpecifics, &x.HasMD5,
			&x.SwitchID, &x.Switch, &x.RackID, &x.Rack, &x.FacilityID, &x.Facility, &x.FacilityShort, &x.FacilityTag)
		x.Host = nagiosMemberHost(x.DisplayName, x.ASN, family, vlan, x.ID)
		x.Usable, x.Again = x.Enabled && x.Address != "" && x.ASN != 0, seen[x.ID]
		seen[x.ID] = true
		// What people have typed must not end a line or start a comment.
		for _, s := range []*string{&x.Member, &x.DisplayName, &x.ShortName, &x.ASSet, &x.Hostname, &x.Switch, &x.Rack, &x.Facility, &x.FacilityShort, &x.FacilityTag} {
			*s = nagiosText(*s)
		}
		return err
	})
}

type nagiosMembersData struct {
	VLAN                                                                                nagiosVLANData
	Family                                                                              int
	Generated                                                                           string
	HostDefinition, ServiceDefinition, PingServiceDefinition, PingBusyServiceDefinition string
	Connections                                                                         []nagiosConnection
	Groups                                                                              []nagiosGroup
}

func (a *API) nagiosMembers(r *http.Request) (any, error) {
	vlan, _, family, err := a.nagiosVLAN(r)
	if err != nil {
		return nil, err
	}
	parent, err := nagiosParents(r, map[string]string{"host_definition": "ixp-manager-member-host", "service_definition": "ixp-manager-member-service",
		"ping_service_definition": "ixp-manager-member-ping-service", "ping_busy_service_definition": "ixp-manager-member-ping-busy-service"})
	if err != nil {
		return nil, err
	}
	d := nagiosMembersData{Family: family, Generated: nagiosNow(), HostDefinition: parent["host_definition"], ServiceDefinition: parent["service_definition"],
		PingServiceDefinition: parent["ping_service_definition"], PingBusyServiceDefinition: parent["ping_busy_service_definition"]}
	if d.VLAN, err = a.nagiosVLANData(r, vlan); err != nil {
		return nil, err
	}
	if d.Connections, err = a.nagiosConnections(r, vlan, family); err != nil {
		return nil, err
	}
	groups, tail := &nagiosGroups{}, fmt.Sprintf("-ipv%d-vlanid-%d", family, vlan)
	for _, x := range d.Connections {
		if !x.Usable {
			continue
		}
		groups.add("all"+tail, "All members on "+d.VLAN.Name, x.Host)
		groups.add("switch"+tail+"-"+tmpl.Slug(x.Switch), "Members on switch "+x.Switch, x.Host)
		groups.add("rack"+tail+"-"+tmpl.Slug(x.Rack), "Members in rack "+x.Rack, x.Host)
		groups.add("facility"+tail+"-"+tmpl.Slug(x.Facility), "Members at "+x.Facility, x.Host)
	}
	d.Groups = groups.list()
	return d, nil
}

type nagiosSwitch struct {
	ID                                                                             int64
	Name, Host, Hostname, Address, IPv4, IPv6, Model, Rack, Facility, FacilityName string
	Vendor, VendorName                                                             string
	Active, Usable                                                                 bool
}

type nagiosSwitchesData struct {
	Infrastructure struct {
		ID        int64
		Name      string
		ShortName string
	}
	Generated, HostDefinition string
	Switches                  []nagiosSwitch
	Groups                    []nagiosGroup
}

func (a *API) nagiosSwitches(r *http.Request) (any, error) {
	id, err := nagiosNumber(r, "infra")
	if err != nil {
		return nil, err
	}
	parent, err := nagiosParents(r, map[string]string{"host_definition": "ixp-manager-production-switch"})
	if err != nil {
		return nil, err
	}
	d := nagiosSwitchesData{Generated: nagiosNow(), HostDefinition: parent["host_definition"]}
	d.Infrastructure.ID = id
	if err := a.DB.QueryRowContext(r.Context(), `SELECT name, short_name FROM infrastructures WHERE id = ?`, id).Scan(&d.Infrastructure.Name, &d.Infrastructure.ShortName); err == sql.ErrNoRows {
		return nil, httpx.NotFound("Infrastructure")
	} else if err != nil {
		return nil, err
	}
	d.Infrastructure.Name, d.Infrastructure.ShortName = nagiosText(d.Infrastructure.Name), nagiosText(d.Infrastructure.ShortName)
	rs, err := a.DB.QueryContext(r.Context(), `SELECT s.id, s.name, s.hostname, coalesce(s.mgmt_ipv4,''), coalesce(s.mgmt_ipv6,''), coalesce(s.model,''), k.name, f.short_name, f.name, v.name, coalesce(nullif(v.short_name,''), v.name), s.active
		FROM switches s JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id JOIN vendors v ON v.id = s.vendor_id WHERE s.infrastructure_id = ? ORDER BY s.name`, id)
	groups, tail := &nagiosGroups{}, fmt.Sprintf("-infraid-%d", id)
	d.Switches, err = collect(rs, err, func(rs *sql.Rows, x *nagiosSwitch) error {
		if err := rs.Scan(&x.ID, &x.Name, &x.Hostname, &x.IPv4, &x.IPv6, &x.Model, &x.Rack, &x.Facility, &x.FacilityName, &x.VendorName, &x.Vendor, &x.Active); err != nil {
			return err
		}
		x.Address = cmp.Or(x.IPv4, x.IPv6)
		x.Usable = x.Active && x.Address != ""
		x.Host = strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("`~!$%^&*\"|'<>?,()=;", r) {
				return '-'
			}
			return r
		}, x.Hostname)
		for _, s := range []*string{&x.Name, &x.Hostname, &x.Model, &x.Rack, &x.Facility, &x.FacilityName, &x.Vendor, &x.VendorName} {
			*s = nagiosText(*s)
		}
		if !x.Usable {
			return nil
		}
		groups.add("ixp-production-switches"+tail, "Switches of "+d.Infrastructure.Name, x.Host)
		groups.add("ixp-switches"+tail+"-"+tmpl.Slug(x.Facility), "Switches at "+x.Facility, x.Host)
		vendor := "ixp-switches" + tail + "-" + tmpl.Slug(x.Vendor)
		groups.add(vendor, x.VendorName+" switches", x.Host)
		if model := platformSlug(x.Model); model != "" {
			groups.add(vendor+"-"+model, x.VendorName+" "+x.Model, x.Host)
		}
		return nil
	})
	d.Groups = groups.list()
	return d, err
}

// nagiosRouter is a router that has a looking glass.
type nagiosRouter struct{ Handle, Name, Address, URL string }

func (a *API) nagiosRouters(r *http.Request, where string, args ...any) ([]nagiosRouter, error) {
	rs, err := a.DB.QueryContext(r.Context(), `SELECT handle, name, coalesce(mgmt_host,''), looking_glass_url FROM routers WHERE coalesce(looking_glass_url,'') <> '' AND software LIKE 'bird%' AND `+where+` ORDER BY handle`, args...)
	list, err := collect(rs, err, func(rs *sql.Rows, x *nagiosRouter) error {
		err := rs.Scan(&x.Handle, &x.Name, &x.Address, &x.URL)
		x.Name, x.Address, x.URL = nagiosText(x.Name), nagiosText(x.Address), nagiosText(x.URL)
		return err
	})
	if err == nil && len(list) == 0 {
		err = httpx.NotFound("Router with a looking glass")
	}
	return list, err
}

type nagiosDaemonsData struct {
	VLANID                                       int64 // 0 for all of them
	Generated, HostDefinition, ServiceDefinition string
	Routers                                      []nagiosRouter
	Groups                                       []nagiosGroup
}

func (a *API) nagiosDaemons(r *http.Request) (any, error) {
	parent, err := nagiosParents(r, map[string]string{"host_definition": "ixp-manager-host-birdseye-daemon", "service_definition": "ixp-manager-service-birdseye-daemon"})
	if err != nil {
		return nil, err
	}
	d := nagiosDaemonsData{Generated: nagiosNow(), HostDefinition: parent["host_definition"], ServiceDefinition: parent["service_definition"]}
	group, what := "bird-daemons", "BIRD daemons"
	if chi.URLParam(r, "vlan") != "" {
		if d.VLANID, err = nagiosNumber(r, "vlan"); err != nil {
			return nil, err
		}
		group, what = fmt.Sprintf("bird-daemons-vlanid-%d", d.VLANID), fmt.Sprintf("BIRD daemons on VLAN id %d", d.VLANID)
	}
	if d.Routers, err = a.nagiosRouters(r, `(?1 = 0 OR vlan_id = ?1)`, d.VLANID); err != nil {
		return nil, err
	}
	groups := &nagiosGroups{}
	for _, x := range d.Routers {
		if x.Address != "" {
			groups.add(group, what, "bird-"+x.Handle)
		}
	}
	d.Groups = groups.list()
	return d, nil
}

// nagiosSession is one that a member has or should have with one router.
type nagiosSession struct {
	nagiosConnection
	Router       nagiosRouter
	ProtocolName string // in the configuration of the router
}

type nagiosSessionsData struct {
	VLAN   nagiosVLANData
	Family int
	Type   struct {
		Number, Short, Name string
	}
	Generated, ServiceDefinition string
	Routers                      []nagiosRouter
	Sessions                     []nagiosSession
	Groups                       []nagiosGroup
}

func (a *API) nagiosSessions(r *http.Request) (any, error) {
	vlan, _, family, err := a.nagiosVLAN(r)
	if err != nil {
		return nil, err
	}
	// The numbers are the ones deployed scripts already pass.
	kind, ok := map[string]struct{ kind, short, title string }{"1": {"server", "rs", "Route server"}, "2": {"collector", "rc", "Route collector"},
		"3": {"as112", "as112", "AS112"}, "99": {"other", "other", "Other router"}}[chi.URLParam(r, "type")]
	if !ok {
		return nil, httpx.NotFound("Router type")
	}
	parent, err := nagiosParents(r, map[string]string{"service_definition": "ixp-manager-member-bgp-session-service"})
	if err != nil {
		return nil, err
	}
	d := nagiosSessionsData{Family: family, Generated: nagiosNow(), ServiceDefinition: parent["service_definition"], Sessions: []nagiosSession{}}
	d.Type.Number, d.Type.Short, d.Type.Name = chi.URLParam(r, "type"), kind.short, kind.title
	if d.VLAN, err = a.nagiosVLANData(r, vlan); err != nil {
		return nil, err
	}
	if d.Routers, err = a.nagiosRouters(r, `quarantine = 0 AND vlan_id = ? AND family = ? AND kind = ?`, vlan, family, kind.kind); err != nil {
		return nil, err
	}
	list, err := a.nagiosConnections(r, vlan, family)
	if err != nil {
		return nil, err
	}
	groups := &nagiosGroups{}
	prefix, tail := "birdseye-"+kind.short+"-bgp-sessions", fmt.Sprintf("-vlanid-%d-ipv%d", vlan, family)
	for _, x := range list {
		wanted := map[string]bool{"server": x.RouteServer, "collector": x.MonitorBGP, "as112": x.AS112}[kind.kind]
		if x.Again || !wanted || !x.Usable {
			continue
		}
		// These must equal the protocol names in the generated configuration.
		protocol := fmt.Sprintf("pb_as%d_vli%d_ipv%d", x.ASN, x.ID, family)
		if kind.kind == "server" {
			protocol = fmt.Sprintf("pb_%04d_as%d", x.ID, x.ASN)
		}
		for _, router := range d.Routers {
			d.Sessions = append(d.Sessions, nagiosSession{x, router, protocol})
			groups.add(prefix+tail+"-all", kind.title+" sessions on "+d.VLAN.Name, x.Host)
			groups.add(prefix+tail+"-"+router.Handle, "Sessions to "+router.Handle, x.Host)
		}
	}
	d.Groups = groups.list()
	return d, nil
}

func nagiosNow() string { return platformNow().Format("2006-01-02 15:04:05") }
