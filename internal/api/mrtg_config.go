package api

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/snmp"
	"peerloom/internal/traffic"
)

// An exchange can keep MRTG running beside Peerloom. MRTG finds its files by
// directory and label and begins new ones when either changes, so both stay as
// they were in IXP Manager, with the numbers in them. Everything else follows
// traffic.Layout, so that the two measure the same ports.

// grapherConfigs are the programs whose configuration /grapher/config writes,
// by ?backend=. The others need none.
var grapherConfigs = map[string]func(*API, http.ResponseWriter, *http.Request) error{
	"mrtg": (*API).mrtgFile, "smokeping": (*API).smokepingAnswer,
}

func (a *API) mrtgMachine(r chi.Router) {
	config := func(w http.ResponseWriter, r *http.Request) error {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		write := grapherConfigs[cmp.Or(r.FormValue("backend"), "mrtg")]
		if write == nil {
			return httpx.NotFound("Configuration for this backend")
		}
		return write(a, w, r)
	}
	handle(r, "GET", "/grapher/config", config)
	handle(r, "POST", "/grapher/config", config)
	handle(r, "GET", "/grapher/mrtg-config", a.mrtgFile)
}

// mrtgFile gives a person with a session the file without the communities, as
// the configuration of a router comes without its MD5 keys.
func (a *API) mrtgFile(w http.ResponseWriter, r *http.Request) error {
	p, err := a.mrtgRead(r.Context())
	if err != nil {
		return err
	}
	p.hidden = !identity.SentKey(r)
	return platformPlain(w, p.text(a.BaseURL, platformNow()))
}

// MRTGConfig writes the configuration for MRTG. It holds SNMP communities.
func (a *API) MRTGConfig(ctx context.Context) (string, error) {
	p, err := a.mrtgRead(ctx)
	if err != nil {
		return "", err
	}
	return p.text(a.BaseURL, platformNow()), nil
}

// mrtgCheck says what the configuration holds, without the communities.
func (a *API) mrtgCheck(w http.ResponseWriter, r *http.Request) error {
	p, err := a.mrtgRead(r.Context())
	if err != nil {
		return err
	}
	ports := map[int64]bool{}
	for _, t := range p.targets {
		for _, x := range t.ports {
			ports[x.ID] = true
		}
	}
	return httpx.JSON(w, 200, map[string]any{"address": a.BaseURL + "/admin/api/v4/grapher/mrtg-config", "ports": len(ports), "skipped": p.skipped})
}

var mrtgCategories = []struct{ suffix, unit, in, out string }{
	{"bits", "Bits", "1.3.6.1.2.1.31.1.1.1.6", "1.3.6.1.2.1.31.1.1.1.10"},
	{"pkts", "Packets", "1.3.6.1.2.1.31.1.1.1.7", "1.3.6.1.2.1.31.1.1.1.11"},
	{"errs", "Errors", "1.3.6.1.2.1.2.2.1.14", "1.3.6.1.2.1.2.2.1.20"},
	{"discs", "Discards", "1.3.6.1.2.1.2.2.1.13", "1.3.6.1.2.1.2.2.1.19"},
	{"bcasts", "Broadcasts", "1.3.6.1.2.1.31.1.1.1.9", "1.3.6.1.2.1.31.1.1.1.13"},
}

// Extreme switches count frames lost to congestion there, and none in the usual place.
const mrtgExtremeDrops = "1.3.6.1.4.1.1916.1.4.14.1.1"

// mrtgTarget is one thing to measure, in every category. The unit stands
// between the two parts of the title.
type mrtgTarget struct {
	label, directory string
	title            [2]string
	ports            []traffic.Port
}

// MRTGSkipped is a port, or a switch with all its ports, that MRTG cannot be
// told about. One target it cannot read keeps it from starting.
type MRTGSkipped struct {
	SwitchID int64  `json:"switchId"`
	Switch   string `json:"switch"`
	PortID   int64  `json:"portId"` // 0 for the whole switch
	Port     string `json:"port"`
	Reason   string `json:"reason"`
}

var mrtgReasons = map[string]string{
	"no_community": "it has no SNMP community", "credential": "its SNMP community cannot be read", "community": "its SNMP community holds a character that MRTG cannot read", "host": "its hostname is neither a name nor an address",
	"no_index": "the switch does not report it, so it has no ifIndex", "no_name": "it has no ifName", "name": "its ifName holds a character that MRTG cannot read",
}

type mrtgPlan struct {
	org     string
	set     mrtgSettings
	agents  map[int64]mrtgAgent
	targets []mrtgTarget
	skipped []MRTGSkipped
	hidden  bool // whether the communities are

	head, foot string // lines of the exchange
}

type mrtgSettings struct {
	MRTGWorkDir string `json:"mrtgWorkDir"`
	MRTGFormat  string `json:"mrtgFormat"`
}

// mrtgWorkDir takes the place of an empty field. It is the default there too.
const mrtgWorkDir = "/var/lib/mrtg"

type mrtgAgent struct {
	name, community string
	address         string // what follows the community in a target: host and version of SNMP
	extreme         bool
}

// mrtgRead works out what to measure, in an order that changes only with the
// ports, so that a script can compare two files.
func (a *API) mrtgRead(ctx context.Context) (*mrtgPlan, error) {
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p := &mrtgPlan{agents: map[int64]mrtgAgent{}, skipped: []MRTGSkipped{}}
	who, err := settings.ReadExchange(ctx, tx)
	if err != nil {
		return nil, err
	}
	p.org = mrtgHTML(who.OrgName)
	if err := settings.Read(ctx, tx, "traffic", &p.set); err != nil {
		return nil, err
	}
	if err := a.mrtgSwitches(ctx, tx, p); err != nil {
		return nil, err
	}
	layout, err := traffic.LoadLayout(ctx, tx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(layout.Ports, func(x, y traffic.Port) int {
		return cmp.Or(cmp.Compare(x.MemberID, y.MemberID), cmp.Compare(x.PortID, y.PortID), cmp.Compare(x.Link, y.Link), cmp.Compare(x.ID, y.ID))
	})
	sums := map[traffic.Kind]map[int64][]traffic.Port{}
	for _, port := range layout.Ports {
		agent, ok := p.agents[port.SwitchID]
		subjects := port.Subjects()[1:] // the first is the switch port itself
		if !ok || len(subjects) == 0 {
			continue
		}
		if reason := mrtgUnnamed(port.IfName); reason != "" {
			p.skipped = append(p.skipped, MRTGSkipped{port.SwitchID, agent.name, port.ID, port.Name, reason})
			continue
		}
		for _, s := range subjects {
			if sums[s.Kind] == nil {
				sums[s.Kind] = map[int64][]traffic.Port{}
			}
			sums[s.Kind][s.Ref] = append(sums[s.Kind][s.Ref], port)
		}
	}
	slices.SortFunc(p.skipped, func(x, y MRTGSkipped) int {
		return cmp.Or(strings.Compare(x.Switch, y.Switch), cmp.Compare(x.PortID, y.PortID))
	})
	if err := p.plan(ctx, tx, sums); err != nil {
		return nil, err
	}
	return p, a.mrtgOwn(ctx, p, nil)
}

// mrtgUnnamed says why MRTG, which looks for a port by its ifName, cannot find it.
func mrtgUnnamed(name string) string {
	switch {
	case name == "":
		return "no_name"
	case mrtgUnreadable(name, mrtgName):
		return "name"
	}
	return ""
}

// mrtgSwitches finds how each switch is asked, and the ports that
// traffic.Layout leaves out although they are in use.
func (a *API) mrtgSwitches(ctx context.Context, tx *sql.Tx, p *mrtgPlan) error {
	type row struct {
		id, port               int64
		name, host, sealed, os string
	}
	rs, err := tx.QueryContext(ctx, `SELECT id, snmp_port, name, hostname, coalesce(snmp_community_enc,''), coalesce(os,'') FROM switches WHERE active = 1 AND poll = 1`)
	list, err := collect(rs, err, func(rs *sql.Rows, x *row) error {
		return rs.Scan(&x.id, &x.port, &x.name, &x.host, &x.sealed, &x.os)
	})
	if err != nil {
		return err
	}
	for _, x := range list {
		community, err := a.Box.Open(snmp.CommunityPlace(x.id), x.sealed)
		host, reason := mrtgHost(x.host), ""
		switch {
		case x.sealed == "":
			reason = "no_community"
		case err != nil:
			reason = "credential"
		case mrtgUnreadable(community, mrtgCommunity):
			reason = "community"
		case host == "":
			reason = "host"
		}
		if reason != "" {
			p.skipped = append(p.skipped, MRTGSkipped{SwitchID: x.id, Switch: x.name, Reason: reason})
			continue
		}
		port := ""
		if x.port != 161 {
			port = fmt.Sprint(x.port)
		}
		// After the host come port, time-out, retries, back-off and version of SNMP.
		p.agents[x.id] = mrtgAgent{x.name, mrtgCommunity.Replace(community), "@" + host + ":" + port + "::::2", strings.HasSuffix(strings.ToUpper(x.os), "EXOS")}
	}
	rs, err = tx.QueryContext(ctx, `SELECT s.id, s.name, sp.id, sp.name FROM switch_ports sp JOIN switches s ON s.id = sp.switch_id LEFT JOIN port_links l ON l.switch_port_id = sp.id
		WHERE s.active = 1 AND s.poll = 1 AND sp.if_index IS NULL AND (l.state IN ('connected','quarantine') OR sp.role IN ('core','fanout','reseller') OR EXISTS (SELECT 1 FROM core_links c WHERE l.id IN (c.link_a_id, c.link_b_id)))`)
	byHand, err := collect(rs, err, func(rs *sql.Rows, x *MRTGSkipped) error {
		x.Reason = "no_index"
		return rs.Scan(&x.SwitchID, &x.Switch, &x.PortID, &x.Port)
	})
	for _, x := range byHand {
		if _, ok := p.agents[x.SwitchID]; ok { // otherwise the whole switch is named already
			p.skipped = append(p.skipped, x)
		}
	}
	return err
}

// plan gives every sum that has ports its label, directory and title.
func (p *mrtgPlan) plan(ctx context.Context, tx *sql.Tx, sums map[traffic.Kind]map[int64][]traffic.Port) error {
	names := map[string]map[int64]string{}
	for what, query := range map[string]string{
		"infrastructure": `SELECT id, name FROM infrastructures`, "facility": `SELECT id, name FROM facilities`, "switch": `SELECT id, name FROM switches`,
		"member": `SELECT id, display_name FROM members`, "core": `SELECT id, graph_title FROM core_bundles`,
		// A LAG has files from the day its second link is entered, in whatever state.
		"lag": `SELECT port_id, '' FROM port_links GROUP BY port_id HAVING count(*) > 1`,
	} {
		all := map[int64]string{}
		rs, err := tx.QueryContext(ctx, query)
		if _, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
			var id int64
			var name string
			err := rs.Scan(&id, &name)
			all[id] = mrtgHTML(name)
			return err
		}); err != nil {
			return err
		}
		names[what] = all
	}
	add := func(label, directory, before, after string, ports ...traffic.Port) {
		if len(ports) > 0 { // MRTG refuses a target without any
			p.targets = append(p.targets, mrtgTarget{label, directory, [2]string{before, after}, ports})
		}
	}
	of := func(kind traffic.Kind) []int64 { return slices.Sorted(maps.Keys(sums[kind])) }
	// The uplinks of a switch come after the ports of its members, by number.
	uplink := func(x traffic.Port) int64 {
		if x.Role == "core" || x.Role == "fanout" || x.Role == "reseller" {
			return x.ID
		}
		return 0
	}
	place := func(x traffic.Port) string { return mrtgHTML(x.Name) + " -- " + names["switch"][x.SwitchID] + " -- " }

	for _, id := range of(traffic.Infrastructure) {
		add(fmt.Sprintf("ixp001-infra%03d", id), fmt.Sprintf("infras/%03d", id), p.org+" ", " on "+names["infrastructure"][id], sums[traffic.Infrastructure][id]...)
	}
	add("ixp001", "ixp", p.org+" - ", "", sums[traffic.Exchange][1]...)
	for _, id := range of(traffic.Facility) {
		add(fmt.Sprintf("location-aggregate-%05d", id), fmt.Sprintf("locations/%03d", id), p.org+" - Peering ", " on "+names["facility"][id], sums[traffic.Facility][id]...)
	}
	for _, id := range of(traffic.Switch) {
		slices.SortStableFunc(sums[traffic.Switch][id], func(x, y traffic.Port) int { return cmp.Compare(uplink(x), uplink(y)) })
		add(fmt.Sprintf("switch-aggregate-%05d", id), fmt.Sprintf("switches/%03d", id), p.org+" - Peering ", " on "+names["switch"][id], sums[traffic.Switch][id]...)
	}
	for _, id := range of(traffic.Member) {
		ports, directory, name := sums[traffic.Member][id], fmt.Sprintf("members/%x/%05d", id%16, id), names["member"][id]
		for _, x := range ports {
			add(fmt.Sprintf("pi%05d", x.Link), directory+"/ints", name+" -- "+place(x), "", x)
		}
		for i, x := range ports {
			if _, lag := names["lag"][x.PortID]; lag && (i == 0 || ports[i-1].PortID != x.PortID) {
				add(fmt.Sprintf("vi%05d", x.PortID), directory+"/lags", name+" -- LAG Aggregate ", "", sums[traffic.MemberPort][x.PortID]...)
			}
		}
		add(fmt.Sprintf("aggregate-%05d", id), directory, name+" -- IXP Total Aggregate -- ", "", ports...)
	}
	sides := []struct {
		code, name string
		kind       traffic.Kind
	}{{"a", " -- Side A -- ", traffic.CoreA}, {"b", " -- Side B -- ", traffic.CoreB}}
	for _, id := range slices.Sorted(maps.Keys(names["core"])) {
		directory, name := fmt.Sprintf("corebundles/%05d", id), names["core"][id]
		type end struct {
			side int
			traffic.Port
		}
		var ends []end
		for i, side := range sides {
			for _, x := range sums[side.kind][id] {
				ends = append(ends, end{i, x})
			}
		}
		slices.SortFunc(ends, func(x, y end) int { return cmp.Compare(x.Link, y.Link) })
		for _, x := range ends {
			side := sides[x.side]
			add(fmt.Sprintf("cl%05d-side%s", x.Link, side.code), directory+"/ints", name+side.name+place(x.Port), "", x.Port)
		}
		for _, side := range sides {
			add(fmt.Sprintf("cb-aggregate-%05d-side%s", id, side.code), directory, name+side.name, "", sums[side.kind][id]...)
		}
	}
	return nil
}

// text writes the file. What differs between two runs stands on lines that
// begin with # and on the one about the last generation: the scripts of
// exchanges leave out exactly these when they compare.
func (p *mrtgPlan) text(base string, now time.Time) string {
	b, at := &strings.Builder{}, now.Format("2006-01-02 15:04:05")+" UTC"
	fmt.Fprintf(b, "# Configuration for MRTG, written by Peerloom for %s\n# Generated: %s\n# Changes made here are lost with the next file\n", p.org, at)
	if p.hidden {
		b.WriteString("# SNMP communities are hidden, because this page was opened with a browser session.\n# Requests with an API key get them.\n")
	}
	for _, x := range p.skipped {
		what := x.Switch
		if x.PortID != 0 {
			what += fmt.Sprintf(" port %d (%s)", x.PortID, mrtgLine(x.Port))
		}
		fmt.Fprintf(b, "# skipped: %s: %s\n", mrtgLine(what), mrtgReasons[x.Reason])
	}
	if len(p.targets) == 0 {
		b.WriteString("# There is no connected port to measure yet\n")
	}
	fmt.Fprintf(b, "\nWorkDir: %s\nRunAsDaemon:Yes\nInterval:5\nIconDir: /images/\n", mrtgLine(cmp.Or(p.set.MRTGWorkDir, mrtgWorkDir)))
	if p.set.MRTGFormat == "rrd" {
		b.WriteString("\nLogFormat: rrdtool\n")
	}
	fmt.Fprintf(b, `
Options[_]: growright, bits
WithPeak[_]: ym
PageTop[_]: <h1>%s Traffic Analysis</h1>
PageFoot[_]:  <table width="100%%" border="0">
   <tr>
   <td>
     Based on configuration last generated by <a href="%s">Peerloom</a> at %s   </td>
   </tr>
   </table>
`, p.org, base, at)
	if p.head != "" {
		b.WriteString("\n" + p.head)
	}
	for _, t := range p.targets {
		p.write(b, t)
	}
	if p.foot != "" {
		b.WriteString("\n" + p.foot)
	}
	return b.String()
}

func (p *mrtgPlan) write(b *strings.Builder, t mrtgTarget) {
	bytes := int64(0)
	for _, x := range t.ports {
		bytes += mrtgMbps(x) * 125_000
	}
	for _, c := range mrtgCategories {
		label := t.label + "-" + c.suffix
		line := func(directive, value string) {
			fmt.Fprintf(b, "%s[%s]:%s%s\n", directive, label, strings.Repeat(" ", 10-len(directive)), value)
		}
		b.WriteByte('\n')
		var ports []string
		for _, x := range t.ports {
			agent, name, out := p.agents[x.SwitchID], mrtgName.Replace(x.IfName), c.out
			if agent.extreme && c.suffix == "discs" {
				out = mrtgExtremeDrops
			}
			if p.hidden {
				agent.community = "HIDDEN"
			}
			ports = append(ports, c.in+"#"+name+"&"+out+"#"+name+":"+agent.community+agent.address)
		}
		const next = "\n          "
		if len(ports) > 1 {
			ports[0] = next + ports[0]
		}
		line("Target", strings.Join(ports, " + "+next))
		line("Title", t.title[0]+c.unit+" / second"+t.title[1])
		// MRTG counts bytes. Only "bits" may be multiplied by eight.
		options, most := "growright , pngdate", (bytes+32)/64
		if c.suffix == "bits" {
			options, most = "growright,bits , pngdate", bytes
		}
		line("Options", options)
		line("YLegend", c.unit+" / Second")
		line("MaxBytes", fmt.Sprint(most))
		line("Directory", t.directory)
	}
}

// mrtgMbps is the speed of a port. MRTG drops every value above the sum of
// them, so a port in use whose speed nobody knows gets plenty. A free uplink
// has nothing to add.
func mrtgMbps(x traffic.Port) int64 {
	switch {
	case x.SpeedMbps > 0:
		return x.SpeedMbps
	case x.Link == 0:
		return 1
	}
	return 100_000
}

// What would end a name or a community in a target gets a backslash.
var (
	mrtgName      = strings.NewReplacer(":", `\:`, "&", `\&`, "@", `\@`, " ", `\ `)
	mrtgCommunity = strings.NewReplacer("@", `\@`, " ", `\ `)
	mrtgHostName  = regexp.MustCompile(`^[\w.-]+$`)
)

// mrtgUnreadable finds what no backslash helps: line breaks, blanks other than
// the space, and a backslash that would undo the one written after it. MRTG
// calculates with a target, so what follows a broken name would be run.
func mrtgUnreadable(s string, escape *strings.Replacer) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) && r != ' ' }) || strings.Contains(escape.Replace(s+" "), `\\`)
}

// mrtgHost is how a target names a switch, or nothing if it cannot. An imported
// switch without a hostname has its name there, which may hold blanks.
func mrtgHost(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() && ip.Zone() == "" {
		return "[" + host + "]"
	}
	if !mrtgHostName.MatchString(host) {
		return ""
	}
	return host
}

// mrtgLine keeps a name on its line: a line break would begin a new directive.
func mrtgLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// mrtgHTML is a name for a title, which MRTG prints into its pages as it is.
func mrtgHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(mrtgLine(s))
}
