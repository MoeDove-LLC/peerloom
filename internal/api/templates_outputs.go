package api

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	tmpl "peerloom/internal/texts"
)

// templateOutput is an answer to machines whose shape an exchange can change.
// The built-in one is a template as well, in the directory templates, and gets
// the same data. The name has words in templates.output of the interface.
type templateOutput struct {
	name    string
	address string // below /admin/api/v4
	builtIn string // what the built-in one is called in the address
	// data reads the parameters of the address, and those that a caller adds.
	data func(*API, *http.Request) (any, error)
	// cases are the addresses that have something to answer here.
	cases func(*API, context.Context) ([]templateCase, error)
	// sample stands in for them on a new installation: every list has an entry.
	sample any
}

// templateCase is something to try a template with.
type templateCase struct {
	With  string `json:"with"` // sent back with a preview: parameters of the address, or a number
	Label string `json:"label"`
}

var templateOutputs = []templateOutput{
	{"nagios-members", "/nagios/customers/{vlan}/{protocol}/{template}", "default", (*API).nagiosMembers, templateVLANCases(`EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.vlan_id = v.id AND iif(f.family = 4, pv.ipv4_enabled, pv.ipv6_enabled) = 1)`),
		nagiosMembersData{VLAN: templateVLAN, Family: 4, Generated: templateAt, HostDefinition: "ixp-manager-member-host", ServiceDefinition: "ixp-manager-member-service", PingServiceDefinition: "ixp-manager-member-ping-service",
			PingBusyServiceDefinition: "ixp-manager-member-ping-busy-service", Connections: []nagiosConnection{templateConnection}, Groups: templateGroups}},
	{"nagios-switches", "/nagios/switches/{infra}/{template}", "default", (*API).nagiosSwitches, func(a *API, ctx context.Context) ([]templateCase, error) {
		rs, err := a.DB.QueryContext(ctx, `SELECT id, name FROM infrastructures i WHERE EXISTS (SELECT 1 FROM switches WHERE infrastructure_id = i.id) ORDER BY is_primary DESC, name`)
		return collect(rs, err, func(rs *sql.Rows, c *templateCase) error {
			var id int64
			err := rs.Scan(&id, &c.Label)
			c.With = fmt.Sprintf("infra=%d", id)
			return err
		})
	}, func() any {
		d := nagiosSwitchesData{Generated: templateAt, HostDefinition: "ixp-manager-production-switch", Groups: templateGroups,
			Switches: []nagiosSwitch{{ID: 1, Name: "sw1", Host: "sw1.example.net", Hostname: "sw1.example.net", Address: "192.0.2.11", IPv4: "192.0.2.11", IPv6: "2001:db8::11", Model: "7050", Rack: "R1", Facility: "north", FacilityName: "North House", Vendor: "arista", VendorName: "Arista", Active: true, Usable: true}}}
		d.Infrastructure.ID, d.Infrastructure.Name, d.Infrastructure.ShortName = 1, "Main", "main"
		return d
	}()},
	{"nagios-daemons", "/nagios/birdseye-daemons/{template}/{vlan}", "default", (*API).nagiosDaemons, func(a *API, ctx context.Context) ([]templateCase, error) {
		rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT v.id, v.name FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE coalesce(r.looking_glass_url,'') <> '' AND r.software LIKE 'bird%' ORDER BY v.name, v.id`)
		return collect(rs, err, func(rs *sql.Rows, c *templateCase) error {
			var id int64
			err := rs.Scan(&id, &c.Label)
			c.With = fmt.Sprintf("vlan=%d", id)
			return err
		})
	}, nagiosDaemonsData{VLANID: 1, Generated: templateAt, HostDefinition: "ixp-manager-host-birdseye-daemon", ServiceDefinition: "ixp-manager-service-birdseye-daemon", Routers: []nagiosRouter{templateRouter}, Groups: templateGroups}},
	{"nagios-sessions", "/nagios/birdseye-bgp-sessions/{vlan}/{protocol}/{type}/{template}", "default", (*API).nagiosSessions, func(a *API, ctx context.Context) ([]templateCase, error) {
		rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT v.id, v.name, r.family, CASE r.kind WHEN 'server' THEN 1 WHEN 'collector' THEN 2 ELSE 3 END, CASE r.kind WHEN 'server' THEN 'RS' WHEN 'collector' THEN 'RC' ELSE 'AS112' END FROM routers r JOIN vlans v ON v.id = r.vlan_id
			WHERE coalesce(r.looking_glass_url,'') <> '' AND r.software LIKE 'bird%' AND r.quarantine = 0 AND r.kind <> 'other' ORDER BY v.name, v.id, 4, r.family`)
		return collect(rs, err, func(rs *sql.Rows, c *templateCase) error {
			var id, family, kind int64
			var name, short string
			err := rs.Scan(&id, &name, &family, &kind, &short)
			c.With, c.Label = fmt.Sprintf("vlan=%d&protocol=%d&type=%d", id, family, kind), fmt.Sprintf("%s, IPv%d, %s", name, family, short)
			return err
		})
	}, func() any {
		d := nagiosSessionsData{VLAN: templateVLAN, Family: 4, Generated: templateAt, ServiceDefinition: "ixp-manager-member-bgp-session-service", Routers: []nagiosRouter{templateRouter}, Sessions: []nagiosSession{{templateConnection, templateRouter, "pb_0001_as64500"}}, Groups: templateGroups}
		d.Type.Number, d.Type.Short, d.Type.Name = "1", "rs", "Route server"
		return d
	}()},
	{"dns", "/dns/arpa/{vlan}/{protocol}/{template}", "bind", (*API).dnsArpaZone, templateVLANCases(`EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.vlan_id = v.id AND iif(f.family = 4, pv.ipv4_id, pv.ipv6_id) IS NOT NULL AND coalesce(iif(f.family = 4, pv.ipv4_hostname, pv.ipv6_hostname), '') <> '')`),
		dnsZoneData{VLAN: templateVLAN, Family: 4, Generated: templateAt, Serial: 1767225600, Records: []dnsRecord{{dnsPointer{true, "192.0.2.45", "as64500.ixp.example", "3221226029", "45.2.0.192.in-addr.arpa."}, true}}}},
	{"user-list", "/user/formatted/{priv}/{template}", "default", (*API).accessListTried, func(*API, context.Context) ([]templateCase, error) {
		return []templateCase{{"priv=3", "priv 3"}}, nil
	}, accessListData{Generated: templateAt, Group: "admin", BCrypt: "2y", Priv: "3", Requested: "alice, bob", LeftOut: "bob: has no application password for network devices", Users: []accessListLine{{Username: "alice", Name: "Alice", Email: "alice@example.net", Phone: "+1 555 0100", Hash: accessHidden}}}},
	{"smokeping", "/grapher/config?backend=smokeping&vlanid={vlan}&protocol={protocol}&template={template}", "default", (*API).smokepingTried, templateSmokepingCases,
		&smokepingData{VLANID: 1, VLAN: "Peering LAN", Family: 4, Generated: templateAt, Probe: "FPing", Level: "+++", Targets: []smokepingTarget{{Element: "vlan-interface-1-ipv4", Member: "Example Net", Address: "192.0.2.45"}}}},
}

// Example values for an exchange that has none of its own yet.
const templateAt = "2026-01-01 00:00:00"

var (
	templateVLAN       = nagiosVLANData{1, "Peering LAN", 10, "peering"}
	templateRouter     = nagiosRouter{"rs1-v4", "Route server 1", "192.0.2.8", "https://rs1.example.net/api"}
	templateGroups     = []nagiosGroup{{"all-ipv4-vlanid-1", "All members on Peering LAN", []string{"example-as64500-ipv4-vlanid1-vliid1"}}}
	templateConnection = nagiosConnection{ID: 1, Member: "Example Net", DisplayName: "Example", ShortName: "example", MemberID: 2, ASN: 64500, ASSet: "AS-EXAMPLE", MemberMaxPrefixes: 100, MaxPrefixes: 50, Host: "example-as64500-ipv4-vlanid1-vliid1",
		Address: "192.0.2.45", Hostname: "as64500.ixp.example", Enabled: true, Ping: true, Busy: true, RouteServer: true, AS112: true, MonitorBGP: true, IRRFilter: true, MoreSpecifics: true, HasMD5: true,
		SwitchID: 1, Switch: "sw1", RackID: 1, Rack: "R1", FacilityID: 1, Facility: "North House", FacilityShort: "north", FacilityTag: "north", Usable: true}
)

func templateVLANCases(where string) func(*API, context.Context) ([]templateCase, error) {
	return func(a *API, ctx context.Context) ([]templateCase, error) {
		rs, err := a.DB.QueryContext(ctx, `SELECT v.id, v.name, f.family FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id JOIN (SELECT 4 AS family UNION SELECT 6) f WHERE `+where+` ORDER BY i.is_primary DESC, v.private, v.name, v.id, f.family`)
		return collect(rs, err, func(rs *sql.Rows, c *templateCase) error {
			var id, family int64
			var name string
			err := rs.Scan(&id, &name, &family)
			c.With, c.Label = fmt.Sprintf("vlan=%d&protocol=%d", id, family), fmt.Sprintf("%s, IPv%d", name, family)
			return err
		})
	}
}

//go:embed templates
var templateFiles embed.FS

func templateOutputOf(name string) *templateOutput {
	for i := range templateOutputs {
		if templateOutputs[i].name == name {
			return &templateOutputs[i]
		}
	}
	return nil
}

func (o *templateOutput) standard() string {
	b, err := templateFiles.ReadFile("templates/" + o.name + "." + o.builtIn + ".tmpl")
	if err != nil {
		panic(err) // a test reads all of them
	}
	return string(b)
}

// templateAnswer answers a machine in the shape that its address names: the
// built-in one, or one that the exchange has written.
func (a *API) templateAnswer(w http.ResponseWriter, r *http.Request, output string) error {
	o := templateOutputOf(output)
	body, err := a.templateNamed(r.Context(), output, cmp.Or(chi.URLParam(r, "template"), o.builtIn), o.builtIn)
	if err != nil {
		return err
	}
	if body == "" {
		body = o.standard()
	}
	data, err := o.data(a, r)
	if err != nil {
		return err
	}
	return a.templateWrite(w, r, body, data)
}

// templateNamed reads the exchange's template that an address names. Empty means
// the built-in one; a name that nobody has given is 404. Names are read the way
// the older system did: lower case, and without what a name cannot hold.
func (a *API) templateNamed(ctx context.Context, output, name, builtIn string) (body string, err error) {
	if name = platformSlug(name); name == builtIn {
		return "", nil
	}
	err = a.DB.QueryRowContext(ctx, `SELECT body FROM templates WHERE kind = 'output' AND target = ? AND name = ?`, output, name).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("Template")
	}
	return body, err
}

// templateWrite sends the whole text or an error, never a part.
func (a *API) templateWrite(w http.ResponseWriter, r *http.Request, body string, data any) error {
	text, err := tmpl.Render(body, data)
	if err != nil {
		return &httpx.Error{Status: 500, Code: "template_failed", Message: "This template of the exchange failed, " + err.Error(), Details: err}
	}
	return platformPlain(w, text)
}

// templateRequest is a call of the address with the parameters of a case.
func templateRequest(r *http.Request, with string) (*http.Request, error) {
	params, err := url.ParseQuery(with)
	if err != nil {
		return nil, httpx.Invalid(map[string]string{"with": "invalid"})
	}
	at := chi.NewRouteContext()
	for name := range params {
		at.URLParams.Add(name, params.Get(name))
	}
	return http.NewRequestWithContext(context.WithValue(r.Context(), chi.RouteCtxKey, at), "GET", "/?"+params.Encode(), nil)
}

// templateTries is how long a save tries a template with what is there. An
// exchange has some dozens of cases, which take a moment each.
const templateTries = 30 * time.Second

// tryOutput renders a template with every case that exists, or with the example.
// left counts the cases that it had no time for.
func (a *API) tryOutput(r *http.Request, o *templateOutput, body string, end time.Time, left *int) (at string, err error) {
	if _, err := tmpl.Render(body, o.sample); err != nil {
		return "", err
	}
	cases, err := o.cases(a, r.Context())
	if err != nil {
		return "", err
	}
	for i, c := range cases {
		if time.Now().After(end) {
			*left = len(cases) - i
			break
		}
		to, err := templateRequest(r, c.With)
		if err != nil {
			return "", err
		}
		data, err := o.data(a, to)
		var gone *httpx.Error
		if errors.As(err, &gone) { // since the list was made
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := tmpl.Render(body, data); err != nil {
			return c.Label, err
		}
	}
	return "", nil
}
