package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"peerloom/internal/routerconf"
	tmpl "peerloom/internal/texts"
	"peerloom/internal/traffic"
)

// What the templates for users, Smokeping and MRTG are given.

// Users ----------------------------------------------------------------------

type accessListLine struct{ Username, Name, Email, Phone, Hash string }

type accessListData struct {
	Generated, Group, BCrypt, Priv, Requested, LeftOut string
	Users                                              []accessListLine
}

func (a *API) accessListTried(r *http.Request) (any, error) {
	want, err := accessReadWanted(nil, r)
	if err != nil {
		return nil, err
	}
	in, gone, err := a.accessChosen(r.Context(), want)
	if err != nil {
		return nil, err
	}
	d := accessData(r.Context(), want, in, gone)
	for i := range d.Users { // a preview shows nobody's hash
		d.Users[i].Hash = accessHidden
	}
	return d, nil
}

// Smokeping ------------------------------------------------------------------

func (a *API) smokepingTried(r *http.Request) (any, error) {
	return a.smokepingRead(r.Context(), templateNumber(r.FormValue("vlanid")), map[string]int{"ipv4": 4, "ipv6": 6}[r.FormValue("protocol")], "", "")
}

func templateSmokepingCases(a *API, ctx context.Context) ([]templateCase, error) {
	all, err := templateVLANCases(`EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.vlan_id = v.id AND iif(f.family = 4, pv.ipv4_enabled AND pv.ipv4_ping, pv.ipv6_enabled AND pv.ipv6_ping) = 1)`)(a, ctx)
	for i := range all {
		all[i].With = strings.NewReplacer("vlan=", "vlanid=", "protocol=", "protocol=ipv").Replace(all[i].With)
	}
	return all, err
}

func templateNumber(s string) (n int64) {
	_, _ = fmt.Sscan(s, &n)
	return n
}

// MRTG -----------------------------------------------------------------------

var mrtgSecret = regexp.MustCompile(`(?im)^[ \t]*Target\[[^\]]*\][ \t]*:.*:[^:@\s]+@`)

// mrtgKeys refuses a target with the SNMP community of a switch, which would
// stand in the audit log. MRTG reads such targets from a file named by Include.
func mrtgKeys(text string) error {
	if mrtgSecret.MatchString(text) {
		return &tmpl.Error{Code: "password", Detail: "an SNMP community"}
	}
	return nil
}

type mrtgLinePort struct {
	Switch, Name string
	Speed        int64
}

type mrtgLineTarget struct {
	Label, Directory, Title string
	Ports                   []mrtgLinePort
}

// mrtgLineData is what lines of the exchange can use. It has no communities.
type mrtgLineData struct {
	Org, WorkDir string
	Targets      []mrtgLineTarget
}

func (a *API) mrtgOwn(ctx context.Context, p *mrtgPlan, try *routerconf.Lines) (err error) {
	d := mrtgLineData{Org: p.org, WorkDir: p.set.MRTGWorkDir, Targets: []mrtgLineTarget{}}
	for _, t := range p.targets {
		x := mrtgLineTarget{Label: t.label, Directory: t.directory, Title: strings.TrimSpace(t.title[0] + t.title[1])}
		for _, port := range t.ports {
			x.Ports = append(x.Ports, mrtgPortOf(p, port))
		}
		d.Targets = append(d.Targets, x)
	}
	if p.head, err = a.templateLines(ctx, "mrtg-head", d, try); err == nil {
		p.foot, err = a.templateLines(ctx, "mrtg-foot", d, try)
	}
	return err
}

func mrtgPortOf(p *mrtgPlan, x traffic.Port) mrtgLinePort {
	return mrtgLinePort{p.agents[x.SwitchID].name, x.Name, x.SpeedMbps}
}

func (a *API) mrtgTried(ctx context.Context, try *routerconf.Lines) (string, error) {
	p, err := a.mrtgRead(ctx)
	if err != nil {
		return "", err
	}
	if err := a.mrtgOwn(ctx, p, try); err != nil {
		return "", err
	}
	p.hidden = true
	return p.text(a.BaseURL, platformNow()), nil
}
