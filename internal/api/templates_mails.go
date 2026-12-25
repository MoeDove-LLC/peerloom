package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
	tmpl "peerloom/internal/texts"
)

// templateMail is a mail whose wording an exchange can change. What it gets is
// what the built-in text gets; a test compares the example with what the tests
// send. The name is the kind of the letter and has words in templates.mail of the
// interface. once marks letters with a link that works once: without it they are
// good for nothing, so no text without it is accepted.
type templateMail struct {
	name, group string // members, accounts or staff
	once        bool
	sample      map[string]any
}

var templateMails = []templateMail{
	{"welcome", "members", false, map[string]any{"Org": "Test IX Ltd", "Member": "Example Net", "ASN": int64(64500), "Kinds": postWelcomeKinds["en"], "MD5": true, "Managers": "alice, bob", "Support": "noc@example.net\n+1 555 0100", "LookingGlass": "https://ixp.example.net/looking-glass",
		"Ports": []postWelcomePort{{LAG: true, Tagged: true, MTU: 9000, Links: []postWelcomeLink{{"North House", "R1", "sw1", "Ethernet1", "10 Gbit/s"}},
			VLANs: []postWelcomeVLAN{{Name: "Peering LAN", Tag: 10, RouteServer: true, AS112: true, Addresses: []postWelcomeAddress{{"IPv4", "192.0.2.45/24", "as64500.ixp.example", true}, {"IPv6", "2001:db8::45/64", "", false}},
				Routers: []postWelcomeRouter{{PortRouter: PortRouter{VLANID: 1, VLAN: "Peering LAN", Name: "Route server 1", Kind: "server", ASN: 65500, Family: 4, Address: "192.0.2.8", MD5: true}},
					{PortRouter: PortRouter{VLANID: 1, VLAN: "Peering LAN", Name: "Test", Kind: "collector", ASN: 65500, Family: 4, Address: "192.0.2.9", Quarantine: true, Paused: true}, NoMD5: true, NotYet: true}}}}}}}},
	{"shared", "members", false, map[string]any{"Member": "Example Net", "Title": "Work on Tuesday", "Body": "Your port will be down from 02:00 to 02:30.", "Several": true, "Link": "/portal/notes"}},

	{"access", "accounts", true, map[string]any{"Username": "alice", "HasPassword": false, "Member": "Example Net", "By": "Bob", "Link": "/password/reset#example", "Days": 3}},
	{"renew", "accounts", true, map[string]any{"Username": "alice", "HasPassword": true, "Member": "Example Net", "By": "Bob", "Link": "/password/reset#example", "Days": 3}},
	{"invite", "accounts", true, map[string]any{"Member": "Example Net", "Inviter": "Bob", "Link": "/invitation#example", "Days": 7}},
	{"added", "accounts", false, map[string]any{"Username": "alice", "Member": "Example Net"}},
	{"reset", "accounts", true, map[string]any{"Accounts": []map[string]string{{"Username": "alice", "Link": "/password/reset#example"}}, "Hours": 2}},
	{"weak", "accounts", true, map[string]any{"Username": "alice", "Link": "/password/reset#example", "Hours": 2}},
	{"password", "accounts", false, map[string]any{"Username": "alice", "When": "2026-01-01 00:00 UTC", "IP": "192.0.2.77"}},
	{"confirm", "accounts", true, map[string]any{"Username": "alice", "Link": "/email/confirm#example", "Hours": 24}},
	{"moving", "accounts", false, map[string]any{"Username": "alice", "HasPassword": true, "Hours": 24}},
	{"moved", "accounts", false, map[string]any{"Username": "alice"}},
	{"totp-on", "accounts", false, map[string]any{"Username": "alice"}},
	{"totp-off", "accounts", false, map[string]any{"Username": "alice"}},
	{"peeringdb-on", "accounts", false, map[string]any{"Username": "alice"}},
	{"recovery", "accounts", false, map[string]any{"Username": "alice", "When": "2026-01-01 00:00 UTC", "IP": "192.0.2.77", "Left": 7}},
	{"blocked", "accounts", false, map[string]any{"Username": "alice"}},
	{"locked", "accounts", false, map[string]any{"Username": "alice", "Helpers": "Bob"}},
	{"keys", "accounts", false, map[string]any{"Username": "alice", "Keys": []map[string]string{{"Description": "Monitoring", "Member": "Example Net", "LastDay": "2026-01-31"}}}},
	{"app-passwords", "accounts", false, map[string]any{"Username": "alice", "Passwords": []map[string]any{{"Description": "RADIUS", "LastDay": "2026-01-31", "Devices": true}}}},

	{"note", "staff", false, map[string]any{"Member": "Example Net", "Title": "Call at noon", "Body": "They want a second port.", "Who": "Bob", "Action": "create", "Internal": true, "Choice": true, "Link": "/members/2/notes"}},
	{"billing", "staff", false, map[string]any{"Member": "Example Net", "Who": "Alice", "When": "2026-01-01 00:00 UTC", "Changes": []postChange{{"City", "Dublin", "Cork"}}, "Link": "/members/2/company"}},
	{"mac", "staff", false, map[string]any{"Member": "Example Net", "Who": "Alice", "When": "2026-01-01 00:00 UTC", "Added": true, "VLAN": "Peering LAN", "MAC": "00:11:22:33:44:55", "Link": "/ports/1"}},
	{"switch", "staff", false, templateNews},
	{"irr", "staff", false, templateNews},
	{"report-full", "staff", false, templateReport(map[string]any{"Name": "sw1 Ethernet1", "Place": "Example Net", "Link": "/ports/1", "Use": "91.2%", "Capacity": "10 Gbit/s", "Rate": "9.12 Gbit/s", "In": true, "Alone": "Ethernet2", "AloneUse": "97%"})},
	{"report-errors", "staff", false, templateReport(map[string]any{"Name": "sw1 Ethernet1", "Place": "Example Net", "Link": "/ports/1", "Errors": true, "ErrorsIn": "1,204", "ErrorsOut": "0", "Discards": true, "DiscardsIn": "0", "DiscardsOut": "77", "Before": "12"})},
	{"report-changes", "staff", false, templateReport(map[string]any{"Name": "Example Net (AS64500)", "Link": "/members/2/traffic?period=month", "Ways": []map[string]any{{"In": true, "Now": "1.2 Gbit/s", "Usual": "400 Mbit/s", "Change": "+200%"}}})},
}

// templateReport is what the mail of a report gets, with one entry in its list.
// The days are those of the one about unusual changes.
func templateReport(item map[string]any) map[string]any {
	d := map[string]any{"Found": 12, "More": 2, "Span": "24 hours", "Percent": 80, "Page": "https://ixp.example.net/traffic/reports", "Items": []map[string]any{item}}
	if item["Ways"] != nil {
		d["Day"], d["First"] = "2026-01-07", "2026-01-01"
	}
	return d
}

var templateNews = map[string]any{"One": "", "Started": []map[string]string{{"Name": "sw1", "Detail": "request timeout", "Since": "2026-01-01 00:00 UTC"}}, "Over": []map[string]string{{"Name": "sw2", "Detail": "", "Since": "2025-12-31 23:00 UTC"}}}

func templateMailOf(name string) *templateMail {
	for i := range templateMails {
		if templateMails[i].name == name {
			return &templateMails[i]
		}
	}
	return nil
}

// templateSite are the two values that every mail gets.
var templateSite = map[string]any{"Site": "Test IX", "URL": "https://ixp.example.net"}

// example adds them to the values of a mail. Links in it begin at the root.
func (m *templateMail) example(site map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m.sample {
		if s, ok := v.(string); ok && k == "Link" {
			v = fmt.Sprint(site["URL"]) + s
		}
		out[k] = v
	}
	for k, v := range site {
		out[k] = v
	}
	return out
}

// templateMailStandard is the built-in text as a template of its own: what is
// put below every letter belongs to it.
func templateMailStandard(name, language string) (subject, body string) {
	if name == "welcome" {
		subject, body, _ = strings.Cut(postWelcomeTexts[postLang(language)], "\n")
		return subject, body + "\n"
	}
	for _, set := range peopleSets {
		if text := set[name][postLang(language)]; text != "" {
			subject, body, _ = strings.Cut(text, "\n")
		}
	}
	return subject, body + peopleClosing
}

var errTemplateLink = &tmpl.Error{Code: "link_missing", Name: "Link", Detail: "the link is not in the text"}

// templateWriteMail renders both parts.
func templateWriteMail(m *templateMail, subject, body string, data map[string]any) (s, b string, err error) {
	if s, err = tmpl.Subject(subject, data); err != nil {
		return "", "", err
	}
	if b, err = tmpl.Render(body, data); err != nil {
		return "", "", err
	}
	if s == "" {
		return s, b, &tmpl.Error{Code: "subject_empty", Detail: "the subject is empty"}
	}
	if m.once {
		for _, l := range templateLinks(tmpl.Plain(data)) {
			if !strings.Contains(b, l) {
				return s, b, errTemplateLink
			}
		}
	}
	return s, b, nil
}

func templateLinks(data any) (out []string) {
	switch v := data.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "Link" && s != "" {
				out = append(out, s)
			}
			out = append(out, templateLinks(x)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, templateLinks(x)...)
		}
	}
	return out
}

// templateSeen is for the tests, which compare what mails get with what the
// interface says they get.
var templateSeen = func(kind string, data map[string]any) {}

// templateMail writes a mail in the exchange's own words. ok is false where it has
// none, and where they fail: the people who wait for a link must get one.
func (a *API) templateMail(ctx context.Context, q peopleQuerier, kind, language string, data map[string]any) (subject, body string, ok bool, err error) {
	templateSeen(kind, data)
	m := templateMailOf(kind)
	if m == nil {
		return "", "", false, nil
	}
	err = q.QueryRowContext(ctx, `SELECT subject, body FROM templates WHERE kind = 'mail' AND target = ? AND language = ?`, kind, postLang(language)).Scan(&subject, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	subject, body, err = templateWriteMail(m, subject, body, data)
	if err != nil {
		slog.ErrorContext(ctx, "the exchange's own text of a mail failed, so the built-in one was sent", "mail", kind, "language", postLang(language), "err", err)
		return "", "", false, nil
	}
	return subject, body, true, nil
}

// templateMembers are those whose welcome mail a text can be tried with.
func (a *API) templateMembers(ctx context.Context) ([]templateCase, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name FROM members m WHERE kind <> 'internal' AND (left_on IS NULL OR left_on >= `+settings.Today+`) ORDER BY EXISTS (SELECT 1 FROM ports WHERE member_id = m.id) DESC, display_name COLLATE NOCASE LIMIT 2000`)
	return collect(rs, err, func(rs *sql.Rows, c *templateCase) error { return rs.Scan(&c.With, &c.Label) })
}

func (a *API) templateMailSite(ctx context.Context) (map[string]any, error) {
	site, err := a.peopleSite(ctx, a.DB)
	return map[string]any{"Site": site, "URL": a.BaseURL}, err
}

// tryMail writes the mail with the example values, and the welcome mail for the
// members there are.
func (a *API) tryMail(ctx context.Context, x ownTemplate, left *int) (*templateProblem, error) {
	m := templateMailOf(x.Target)
	site, err := a.templateMailSite(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := templateWriteMail(m, x.Subject, x.Body, m.example(site)); err != nil {
		return templateProblemOf(err, ""), nil
	}
	if m.name != "welcome" {
		return nil, nil
	}
	cases, err := a.templateMembers(ctx)
	if err != nil {
		return nil, err
	}
	end := time.Now().Add(templateTries / 3)
	for i, c := range cases {
		if time.Now().After(end) {
			*left = len(cases) - i
			break
		}
		data, err := a.templateWelcome(ctx, c.With, x.Language)
		if gone := (*httpx.Error)(nil); errors.As(err, &gone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, _, err := templateWriteMail(m, x.Subject, x.Body, data); err != nil {
			return templateProblemOf(err, c.Label), nil
		}
	}
	return nil, nil
}

func (a *API) previewMail(ctx context.Context, x ownTemplate, out *templatePreviewed) error {
	m := templateMailOf(x.Target)
	site, err := a.templateMailSite(ctx)
	if err != nil {
		return err
	}
	data := m.example(site)
	if m.name == "welcome" {
		if out.Cases, err = a.templateMembers(ctx); err != nil {
			return err
		}
		if with := out.pick(); with != "" {
			if data, err = a.templateWelcome(ctx, with, x.Language); err != nil {
				return err
			}
		}
	}
	out.Fields = tmpl.Fields(data)
	out.Subject, out.Text, err = templateWriteMail(m, x.Subject, x.Body, data)
	out.Problem = templateProblemOf(err, "")
	return nil
}

// templateWelcome is what the welcome mail of a member gets.
func (a *API) templateWelcome(ctx context.Context, member, language string) (map[string]any, error) {
	m := postMember{}
	m.id, _ = strconv.ParseInt(member, 10, 64)
	err := a.DB.QueryRowContext(ctx, `SELECT display_name FROM members WHERE id = ?`, m.id).Scan(&m.name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, httpx.NotFound("Member")
	}
	if err != nil {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT u.username FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE ms.member_id = ? AND u.disabled = 0 AND ms.role = 'manager' ORDER BY u.username`, m.id)
	managers, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	if err != nil {
		return nil, err
	}
	return a.postWelcomeData(ctx, m, postLang(language), managers)
}
