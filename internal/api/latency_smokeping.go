package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"peerloom/internal/httpx"
	"peerloom/internal/latency"
	tmpl "peerloom/internal/texts"
)

// smokepingAnswer reads the parameters as the older system did: the VLAN by its
// number in the database, 404 for one that is missing.
func (a *API) smokepingAnswer(w http.ResponseWriter, r *http.Request) error {
	vlan, _ := strconv.ParseInt(r.FormValue("vlanid"), 10, 64)
	family := map[string]int{"ipv4": 4, "ipv6": 6}[r.FormValue("protocol")]
	if family == 0 {
		return httpx.NotFound("Protocol")
	}
	o := templateOutputOf("smokeping")
	body, err := a.templateNamed(r.Context(), o.name, cmp.Or(r.FormValue("template"), o.builtIn), o.builtIn)
	if err != nil {
		return err
	}
	d, err := a.smokepingRead(r.Context(), vlan, family, r.FormValue("probe"), r.FormValue("level"))
	if err != nil {
		return err
	}
	return a.templateWrite(w, r, cmp.Or(body, o.standard()), d)
}

var (
	smokepingProbe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	smokepingLevel = regexp.MustCompile(`^\+{1,10}$`)
)

// SmokepingTargets writes the targets of one VLAN, for the address above and for
// the shell.
func (a *API) SmokepingTargets(ctx context.Context, vlan int64, family int, probe, level string) (string, error) {
	d, err := a.smokepingRead(ctx, vlan, family, probe, level)
	if err != nil {
		return "", err
	}
	return tmpl.Render(templateOutputOf("smokeping").standard(), d)
}

// smokepingData is what the file is made of, by the template smokeping.default. Its
// texts are safe on one line. Only lines that begin with "#" change there from one
// time to the next, because scripts compare the rest.
type smokepingData struct {
	VLANID                  int64
	VLAN                    string
	Family                  int
	Generated, Probe, Level string
	Targets                 []smokepingTarget // by the names of the members
}

type smokepingTarget struct {
	Element string // what Smokeping calls it, and its file
	Member  string
	Address string

	id   int64
	name string
}

func (a *API) smokepingRead(ctx context.Context, vlan int64, family int, probe, level string) (*smokepingData, error) {
	d := &smokepingData{VLANID: vlan, Family: family, Generated: platformNow().Format("2006-01-02 15:04:05"), Probe: cmp.Or(probe, map[int]string{4: "FPing", 6: "FPing6"}[family]), Level: cmp.Or(level, "+++")}
	c := check{}
	if !smokepingProbe.MatchString(d.Probe) {
		c["probe"] = "characters"
	}
	if !smokepingLevel.MatchString(d.Level) {
		c["level"] = "characters"
	}
	if err := c.err(); err != nil {
		return nil, err
	}
	if err := a.DB.QueryRowContext(ctx, `SELECT name FROM vlans WHERE id = ?`, vlan).Scan(&d.VLAN); errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("VLAN")
	} else if err != nil {
		return nil, err
	}
	d.VLAN = smokepingText(d.VLAN)
	// A private VLAN is written when somebody asks for it.
	ip := "pv.ipv" + strconv.Itoa(family)
	rs, err := a.DB.QueryContext(ctx, `SELECT pv.id, ip.address, m.name, m.display_name FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN ip_addresses ip ON ip.id = `+ip+`_id
		WHERE pv.vlan_id = ? AND `+ip+`_enabled = 1 AND `+ip+`_ping = 1 AND `+latencyInService, vlan)
	d.Targets, err = collect(rs, err, func(rs *sql.Rows, x *smokepingTarget) error {
		err := rs.Scan(&x.id, &x.Address, &x.name, &x.Member)
		x.Element, x.Member, x.name = latency.Element(x.id, family), smokepingText(x.Member), strings.ToLower(x.name)
		return err
	})
	slices.SortFunc(d.Targets, func(x, y smokepingTarget) int {
		return cmp.Or(strings.Compare(x.name, y.name), cmp.Compare(x.id, y.id))
	})
	return d, err
}

// smokepingText leaves out what begins a comment or goes on in the next line.
func smokepingText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '#' || r == '\\' {
			return -1
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}
