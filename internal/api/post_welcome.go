package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"peerloom/internal/httpx"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// The welcome mail tells a new member what it needs to bring its connection
// up. MD5 keys stay out of it: mail is read by many eyes on its way.
var postWelcomeTexts = map[string]string{
	"en": `Welcome to {{.Site}}
Dear {{.Member}} team,

Welcome to {{.Site}}. Here is what you need to bring your connection up. Please compare it with your order and tell us if something is not right.
{{range $i, $p := .Ports}}
Connection {{inc $i}}{{if $p.LAG}} (link aggregation with LACP){{end}}
{{range $p.Links}}{{if .Facility}}  Location: {{.Facility}}{{if .Rack}}, rack {{.Rack}}{{end}}
{{end}}{{if .Switch}}  Switch port: {{.Switch}} {{.Name}}
{{end}}{{if .Speed}}  Speed: {{.Speed}}
{{end}}{{end}}  Frames: {{if $p.Tagged}}tagged (802.1Q){{else}}untagged{{end}}{{if $p.MTU}}
  MTU: {{$p.MTU}}{{end}}
{{range $p.VLANs}}
  {{.Name}}{{if $p.Tagged}}, VLAN {{.Tag}}{{end}}
{{range .Addresses}}    {{.Family}}: {{.Address}}{{if .Hostname}} ({{.Hostname}}){{end}}{{if .MD5}}, with an MD5 key{{end}}
{{end}}{{if .Routers}}    Set up a BGP session with each of these:
{{range .Routers}}      {{.Name}} ({{if .Quarantine}}for the test before your port goes into service{{else}}{{index $.Kinds .Kind}}{{end}}): AS{{.ASN}}, {{.Address}}{{if .NoMD5}}, without an MD5 key{{end}}{{if .Paused}}, updates paused at the moment{{else if .NotYet}}, not running yet{{end}}
{{end}}{{end}}{{end}}{{else}}
Your connection is not set up yet. We will send you its details as soon as it is.
{{end}}{{if .MD5}}
We do not send MD5 keys by mail. You find them on the page of your port after signing in.
{{end}}
Your account
{{.URL}}
{{if .Managers}}These people can manage it: {{.Managers}}. They can invite colleagues.{{else}}Nobody has access for {{.Member}} yet. Tell us who should, with a name and a mail address.{{end}}
{{if .Support}}
Help
{{.Support}}
{{end}}
Kind regards
{{.Org}}`,
	"zh": `欢迎加入 {{.Site}}
{{.Member}} 团队：

你好！欢迎加入 {{.Site}}。以下是启用连接所需的信息，请与订单核对，如有不符请告诉我们。
{{range $i, $p := .Ports}}
连接 {{inc $i}}{{if $p.LAG}}（LACP 链路聚合）{{end}}
{{range $p.Links}}{{if .Facility}}  机房：{{.Facility}}{{if .Rack}}，机柜 {{.Rack}}{{end}}
{{end}}{{if .Switch}}  交换机端口：{{.Switch}} {{.Name}}
{{end}}{{if .Speed}}  速率：{{.Speed}}
{{end}}{{end}}  帧格式：{{if $p.Tagged}}带标签（802.1Q）{{else}}不带标签{{end}}{{if $p.MTU}}
  MTU：{{$p.MTU}}{{end}}
{{range $p.VLANs}}
  {{.Name}}{{if $p.Tagged}}，VLAN {{.Tag}}{{end}}
{{range .Addresses}}    {{.Family}}：{{.Address}}{{if .Hostname}}（{{.Hostname}}）{{end}}{{if .MD5}}，已设置 MD5 密钥{{end}}
{{end}}{{if .Routers}}    请与下列路由器各建立一个 BGP 会话：
{{range .Routers}}      {{.Name}}（{{if .Quarantine}}端口投入使用前的测试{{else}}{{index $.Kinds .Kind}}{{end}}）：AS{{.ASN}}，{{.Address}}{{if .NoMD5}}，不使用 MD5 密钥{{end}}{{if .Paused}}，目前暂停更新{{else if .NotYet}}，尚未运行{{end}}
{{end}}{{end}}{{end}}{{else}}
连接尚未配置完成，配置好后我们会把详细信息发给你。
{{end}}{{if .MD5}}
我们不通过邮件发送 MD5 密钥。登录后可以在端口页面查看。
{{end}}
你的账号
{{.URL}}
{{if .Managers}}可以管理账号的人：{{.Managers}}。他们可以邀请同事加入。{{else}}目前还没有人能登录管理 {{.Member}}。请告诉我们由谁负责，并附上姓名和邮箱。{{end}}
{{if .Support}}
联系我们
{{.Support}}
{{end}}
此致
{{.Org}}`,
}

var postWelcomeTemplates = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for lang, text := range postWelcomeTexts {
		out[lang] = template.Must(template.New("welcome").Funcs(template.FuncMap{"inc": func(i int) int { return i + 1 }}).Option("missingkey=error").Parse(text + "\n"))
	}
	return out
}()

type postWelcomeLink struct{ Facility, Rack, Switch, Name, Speed string }

type postWelcomeAddress struct {
	Family, Address, Hostname string
	MD5                       bool
}

type postWelcomeVLAN struct {
	id   int64
	Name string
	Tag  int
	// What the member takes part in, for texts of the exchange.
	RouteServer, AS112 bool
	Addresses          []postWelcomeAddress
	Routers            []postWelcomeRouter
}

type postWelcomeRouter struct {
	PortRouter
	NoMD5  bool // although the address beside it has a key
	NotYet bool
}

var postWelcomeKinds = map[string]map[string]string{
	"en": {"server": "route server", "collector": "route collector", "as112": "AS112 service"},
	"zh": {"server": "路由服务器", "collector": "路由收集器", "as112": "AS112 服务"},
}

type postWelcomePort struct {
	id          int64
	LAG, Tagged bool
	MTU         int
	Links       []postWelcomeLink
	VLANs       []postWelcomeVLAN
}

func postSpeed(mbps int64) string {
	switch {
	case mbps == 0:
		return ""
	case mbps < 1000:
		return strconv.FormatInt(mbps, 10) + " Mbit/s"
	}
	return strconv.FormatFloat(float64(mbps)/1000, 'f', -1, 64) + " Gbit/s"
}

func (a *API) postWelcomePorts(ctx context.Context, member int64) ([]postWelcomePort, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, lag, tagged, coalesce(mtu,0) FROM ports WHERE member_id = ? ORDER BY id`, member)
	ports, err := collect(rs, err, func(rs *sql.Rows, p *postWelcomePort) error { return rs.Scan(&p.id, &p.LAG, &p.Tagged, &p.MTU) })
	if err != nil {
		return nil, err
	}
	routers, err := portRouters(ctx, a.DB, member, 0)
	if err != nil {
		return nil, err
	}
	for i := range ports {
		p := &ports[i]
		rs, err := a.DB.QueryContext(ctx, `SELECT coalesce(f.name,''), coalesce(k.name,''), coalesce(s.name,''), coalesce(sp.name,''), coalesce(l.rate_limit_mbps, l.speed_mbps, sp.speed_mbps, 0) FROM port_links l LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id
			LEFT JOIN switches s ON s.id = sp.switch_id LEFT JOIN racks k ON k.id = s.rack_id LEFT JOIN facilities f ON f.id = k.facility_id WHERE l.port_id = ? ORDER BY l.id`, p.id)
		if p.Links, err = collect(rs, err, func(rs *sql.Rows, l *postWelcomeLink) error {
			var speed int64
			err := rs.Scan(&l.Facility, &l.Rack, &l.Switch, &l.Name, &speed)
			l.Speed = postSpeed(speed)
			return err
		}); err != nil {
			return nil, err
		}
		rs, err = a.DB.QueryContext(ctx, `SELECT pv.id, v.name, v.tag,
				CASE pv.ipv4_enabled WHEN 1 THEN coalesce(a4.address,'') ELSE '' END, coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 4),''), coalesce(pv.ipv4_hostname,''), coalesce(pv.ipv4_md5_enc,'') <> '',
				CASE pv.ipv6_enabled WHEN 1 THEN coalesce(a6.address,'') ELSE '' END, coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 6),''), coalesce(pv.ipv6_hostname,''), coalesce(pv.ipv6_md5_enc,'') <> '', pv.rs_client, pv.as112_client
			FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id WHERE pv.port_id = ? ORDER BY pv.id`, p.id)
		if p.VLANs, err = collect(rs, err, func(rs *sql.Rows, v *postWelcomeVLAN) error {
			var net [2]string
			x := [2]postWelcomeAddress{{Family: "IPv4"}, {Family: "IPv6"}}
			if err := rs.Scan(&v.id, &v.Name, &v.Tag, &x[0].Address, &net[0], &x[0].Hostname, &x[0].MD5, &x[1].Address, &net[1], &x[1].Hostname, &x[1].MD5, &v.RouteServer, &v.AS112); err != nil {
				return err
			}
			for i, a := range x {
				if a.Address == "" {
					continue
				}
				if _, bits, ok := strings.Cut(net[i], "/"); ok {
					a.Address += "/" + bits
				}
				v.Addresses = append(v.Addresses, a)
			}
			for _, r := range portRoutersOf(routers, v.id) {
				v.Routers = append(v.Routers, postWelcomeRouter{r, !r.MD5 && x[r.Family/2-2].MD5, r.planned()})
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return ports, nil
}

// postWelcomeData is what the text is made of, the built-in one and one of the
// exchange alike.
func (a *API) postWelcomeData(ctx context.Context, m postMember, lang string, managers []string) (map[string]any, error) {
	x, err := settings.ReadExchange(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	ports, err := a.postWelcomePorts(ctx, m.id)
	if err != nil {
		return nil, err
	}
	md5 := false
	for _, p := range ports {
		for _, v := range p.VLANs {
			md5 = md5 || slices.ContainsFunc(v.Addresses, func(a postWelcomeAddress) bool { return a.MD5 })
		}
	}
	var asn int64
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce(asn, 0) FROM members WHERE id = ?`, m.id).Scan(&asn); err != nil {
		return nil, err
	}
	glass, err := a.platformGlass(ctx)
	if err != nil {
		return nil, err
	}
	site := cmp.Or(postLine(x.SiteName), "Peerloom")
	return map[string]any{"Site": site, "Org": cmp.Or(postLine(x.OrgName), site), "Member": postLine(m.name), "ASN": asn, "URL": a.BaseURL, "LookingGlass": glass, "Ports": ports, "MD5": md5, "Kinds": postWelcomeKinds[lang],
		"Managers": strings.Join(managers, ", "), "Support": strings.Join(slices.DeleteFunc([]string{x.SupportEmail, x.SupportPhone, x.SupportHours}, func(s string) bool { return s == "" }), "\n")}, nil
}

// WelcomeDraft is the mail as the operator edits it. The addresses in copy get
// their own message; the others do not see them.
type WelcomeDraft struct {
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Copy    []string `json:"copy"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

type postMember struct {
	id        int64
	name, noc string
}

func (a *API) postWelcomeMember(r *http.Request) (m postMember, set postSettings, err error) {
	if m.id, err = idParam(r); err != nil {
		return m, set, err
	}
	ctx := r.Context()
	var left bool
	err = a.DB.QueryRowContext(ctx, `SELECT display_name, coalesce(noc_email,''), coalesce(left_on < `+settings.Today+`, 0) FROM members WHERE id = ?`, m.id).Scan(&m.name, &m.noc, &left)
	if errors.Is(err, sql.ErrNoRows) {
		return m, set, httpx.NotFound("Member")
	}
	if err != nil {
		return m, set, err
	}
	if left {
		return m, set, &httpx.Error{Status: 409, Code: "member_left", Message: "The member has left the exchange"}
	}
	if set, err = a.postSettings(ctx, a.DB); err != nil {
		return m, set, err
	}
	if !set.Welcome {
		return m, set, &httpx.Error{Status: 409, Code: "welcome_off", Message: "Welcome mail is switched off in the settings"}
	}
	return m, set, nil
}

func (a *API) postWelcomeDraft(w http.ResponseWriter, r *http.Request) error {
	m, set, err := a.postWelcomeMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	type person struct {
		username, email, language string
		manager                   bool
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT u.username, u.email, `+peopleReads("u")+`, ms.role = 'manager' FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ? AND u.disabled = 0 AND ms.role <> 'operator' ORDER BY u.username`, m.id)
	people, err := collect(rs, err, func(rs *sql.Rows, p *person) error { return rs.Scan(&p.username, &p.email, &p.language, &p.manager) })
	if err != nil {
		return err
	}
	d := WelcomeDraft{To: []string{}, Cc: []string{}, Copy: append([]string{}, set.WelcomeCopy...)}
	if m.noc != "" {
		d.To = append(d.To, m.noc)
	}
	managers, chinese := []string{}, 0
	for _, p := range people {
		if p.email != "" && !slices.ContainsFunc(append(d.To, d.Cc...), func(o string) bool { return strings.EqualFold(o, p.email) }) {
			d.Cc = append(d.Cc, p.email)
		}
		if p.manager {
			managers = append(managers, p.username)
		}
		if p.language == "zh" {
			chinese++
		}
	}
	if len(d.To) == 0 && len(d.Cc) > 0 {
		d.To, d.Cc = d.Cc[:1], d.Cc[1:]
	}
	lang := r.URL.Query().Get("lang")
	if lang != "en" && lang != "zh" {
		if lang = "en"; chinese > 0 && chinese*2 >= len(people) { // what most of them read
			lang = "zh"
		}
	}
	data, err := a.postWelcomeData(ctx, m, lang, managers)
	if err != nil {
		return err
	}
	var own bool
	if d.Subject, d.Text, own, err = a.templateMail(ctx, a.DB, "welcome", lang, data); err != nil {
		return err
	}
	failed := false // the exchange has a text that cannot be used
	if !own {
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM templates WHERE kind = 'mail' AND target = 'welcome' AND language = ?)`, lang).Scan(&failed); err != nil {
			return err
		}
		var b strings.Builder
		if err := postWelcomeTemplates[lang].Execute(&b, data); err != nil {
			return err
		}
		d.Subject, d.Text, _ = strings.Cut(b.String(), "\n")
	}
	out := struct {
		Draft      WelcomeDraft `json:"draft"`
		Language   string       `json:"language"`
		Configured bool         `json:"configured"`
		SentAt     string       `json:"sentAt"` // the last one, or empty
		SentBy     string       `json:"sentBy"`
		OwnFailed  bool         `json:"ownFailed"`
	}{Draft: d, Language: lang, OwnFailed: failed, Configured: mail.Ready(ctx, a.DB, a.Mail) == nil}
	err = a.DB.QueryRowContext(ctx, `SELECT l.at, `+auditActor+` FROM audit_log l LEFT JOIN users u ON u.id = l.actor_id WHERE l.action = 'welcome' AND l.entity = 'member' AND l.entity_id = ? ORDER BY l.id DESC LIMIT 1`, m.id).Scan(&out.SentAt, &out.SentBy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// readWelcome checks what would be sent. Preview and sending share it, so the
// preview shows the mail as it is.
func (a *API) readWelcome(w http.ResponseWriter, r *http.Request) (m postMember, d WelcomeDraft, err error) {
	if m, _, err = a.postWelcomeMember(r); err != nil {
		return m, d, err
	}
	if err := httpx.Decode(w, r, &d); err != nil {
		return m, d, err
	}
	c := check{}
	d.To, d.Cc, d.Copy = patchAddresses(c, "to", d.To), patchAddresses(c, "cc", d.Cc), patchAddresses(c, "copy", d.Copy)
	if len(d.To) == 0 {
		c["to"] = "required"
	}
	// One person, one message, at the most prominent place.
	without := func(l []string, seen []string) []string {
		return slices.DeleteFunc(l, func(v string) bool {
			return slices.ContainsFunc(seen, func(o string) bool { return strings.EqualFold(o, v) })
		})
	}
	d.Cc = without(d.Cc, d.To)
	d.Copy = without(d.Copy, append(slices.Clone(d.To), d.Cc...))
	c.line("subject", &d.Subject, true, 255)
	d.Text = strings.ReplaceAll(d.Text, "\r\n", "\n")
	c.text("text", &d.Text, true, 65535)
	return m, d, c.err()
}

func (a *API) postWelcomePreview(w http.ResponseWriter, r *http.Request) error {
	_, d, err := a.readWelcome(w, r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, d)
}

func (a *API) postWelcomeSend(w http.ResponseWriter, r *http.Request) error {
	m, d, err := a.readWelcome(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var id int64
	err = a.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if id, err = a.post().Add(ctx, tx, outbox.Mail{Kind: "welcome", To: d.To, Cc: d.Cc, Alone: d.Copy, Subject: d.Subject, Text: d.Text, Member: m.id, By: postMe(ctx)}); err != nil {
			return err
		}
		return audit(ctx, tx, "welcome", "member", m.id, m.id, m.name, nil, map[string]any{"to": d.To, "cc": d.Cc, "copy": d.Copy})
	})
	if errors.Is(err, mail.ErrNotConfigured) {
		return peopleMailError(err)
	}
	if err != nil {
		return err
	}
	boxes, err := a.post().Deliver(ctx, id, patchMailWait)
	if err != nil {
		return err
	}
	out := struct {
		Outcome string   `json:"outcome"` // sent, queued, partly or failed
		Refused []string `json:"refused"`
		Error   string   `json:"error"`
	}{Outcome: "sent", Refused: []string{}}
	waiting := false
	for _, b := range boxes {
		if b.Status == "failed" {
			out.Refused, out.Error = append(out.Refused, b.Address), cmp.Or(out.Error, b.Error)
		}
		waiting = waiting || b.Status == "waiting" || b.Status == "sending"
	}
	switch {
	case len(out.Refused) == len(boxes):
		out.Outcome = "failed"
	case len(out.Refused) > 0:
		out.Outcome = "partly"
	case waiting:
		out.Outcome = "queued"
	}
	return httpx.JSON(w, 200, out)
}
