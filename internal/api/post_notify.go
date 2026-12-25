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
	"time"
	"unicode"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
)

// Messages to staff. Each kind has a switch under "notify" in the settings.
var postTexts = map[string]map[string]string{
	"note": {
		"en": `Note on {{.Member}}: {{.Title}}
{{.Who}} {{if eq .Action "create"}}wrote a note{{else if eq .Action "delete"}}deleted a note{{else}}changed a note{{end}} on {{.Member}}. {{if .Internal}}Only exchange staff can see it.{{else}}The member can see it too.{{end}}

{{.Title}}

{{.Body}}

{{if ne .Action "delete"}}Open the notes: {{.Link}}
{{end}}{{if .Choice}}Choose which notes you get by mail: {{.URL}}/account{{end}}`,
		"zh": `{{.Member}} 的备注：{{.Title}}
{{.Who}} {{if eq .Action "create"}}为 {{.Member}} 添加了备注{{else if eq .Action "delete"}}删除了 {{.Member}} 的备注{{else}}修改了 {{.Member}} 的备注{{end}}。{{if .Internal}}这条备注仅交换中心工作人员可见。{{else}}会员也能看到这条备注。{{end}}

{{.Title}}

{{.Body}}

{{if ne .Action "delete"}}查看备注：{{.Link}}
{{end}}{{if .Choice}}选择接收哪些备注邮件：{{.URL}}/account{{end}}`,
	},
	"shared": {
		"en": `Message from {{.Site}}: {{.Title}}
{{.Site}} has left a message for {{.Member}}.

{{.Title}}

{{.Body}}

Open the messages: {{.Link}}
{{if .Several}}If they are those of another member, choose {{.Member}} in the menu first.
{{end}}You get this mail because you manage {{.Member}}.`,
		"zh": `{{.Site}} 发来消息：{{.Title}}
{{.Site}} 给 {{.Member}} 发来一条消息。

{{.Title}}

{{.Body}}

查看消息：{{.Link}}
{{if .Several}}如果打开的是其他会员的消息，请先在菜单中切换到 {{.Member}}。
{{end}}你是 {{.Member}} 的管理员，所以会收到这封邮件。`,
	},
	"switch": {
		"en": `{{if .Started}}{{if .One}}{{.One}} does not answer{{else}}{{len .Started}} switches do not answer{{end}}{{else if .One}}{{.One}} answers again{{else}}{{len .Over}} switches answer again{{end}}
{{if .Started}}{{.Site}} gets no answer to its SNMP queries from:
{{range .Started}}
{{.Name}}, since {{.Since}}
  {{.Detail}}
{{end}}
Port states and counters stay as they were. You get one more message once it is over.
{{end}}{{if .Over}}{{if .Started}}
{{end}}Answering again:
{{range .Over}}
{{.Name}}, no answer since {{.Since}}{{end}}
{{end}}
Switches: {{.URL}}/network/switches`,
		"zh": `{{if .Started}}{{if .One}}{{.One}} 没有响应{{else}}{{len .Started}} 台交换机没有响应{{end}}{{else if .One}}{{.One}} 已恢复响应{{else}}{{len .Over}} 台交换机已恢复响应{{end}}
{{if .Started}}{{.Site}} 通过 SNMP 查询以下交换机时没有得到响应：
{{range .Started}}
{{.Name}}，开始时间 {{.Since}}
  {{.Detail}}
{{end}}
端口状态和计数暂时保持原样。恢复后会再发一封邮件。
{{end}}{{if .Over}}{{if .Started}}
{{end}}已恢复响应：
{{range .Over}}
{{.Name}}，中断开始于 {{.Since}}{{end}}
{{end}}
交换机列表：{{.URL}}/network/switches`,
	},
	"irr": {
		"en": `{{if .Started}}{{if .One}}IRR refresh failed: {{.One}}{{else}}IRR refresh failed for {{len .Started}} members{{end}}{{else if .One}}IRR refresh works again: {{.One}}{{else}}IRR refresh works again for {{len .Over}} members{{end}}
{{if .Started}}The lists that route servers filter with could not be refreshed. The previous lists stay in use.
{{range .Started}}
{{.Name}}, since {{.Since}}
  {{.Detail}}
{{end}}
You get one more message once it is over.
{{end}}{{if .Over}}{{if .Started}}
{{end}}Refreshed again:
{{range .Over}}
{{.Name}}, failing since {{.Since}}{{end}}
{{end}}
IRR lists: {{.URL}}/route-servers/irr`,
		"zh": `{{if .Started}}{{if .One}}IRR 刷新失败：{{.One}}{{else}}{{len .Started}} 个会员的 IRR 刷新失败{{end}}{{else if .One}}IRR 刷新已恢复：{{.One}}{{else}}{{len .Over}} 个会员的 IRR 刷新已恢复{{end}}
{{if .Started}}路由服务器过滤所用的列表没能刷新，原有列表继续使用。
{{range .Started}}
{{.Name}}，开始时间 {{.Since}}
  {{.Detail}}
{{end}}
恢复后会再发一封邮件。
{{end}}{{if .Over}}{{if .Started}}
{{end}}已恢复刷新：
{{range .Over}}
{{.Name}}，失败开始于 {{.Since}}{{end}}
{{end}}
IRR 列表：{{.URL}}/route-servers/irr`,
	},
	"billing": {
		"en": `Billing details of {{.Member}} changed
{{.Who}} changed the billing details of {{.Member}} on {{.When}}.
{{range .Changes}}
{{.Name}}
  before: {{.Before}}
  now: {{.After}}
{{end}}
Member record: {{.Link}}`,
		"zh": `{{.Member}} 的账单信息有变动
{{.Who}} 于 {{.When}} 修改了 {{.Member}} 的账单信息。
{{range .Changes}}
{{.Name}}
  原来：{{.Before}}
  现在：{{.After}}
{{end}}
会员资料：{{.Link}}`,
	},
	"mac": {
		"en": `MAC address {{if .Added}}added{{else}}removed{{end}} for {{.Member}}
{{.Who}} {{if .Added}}added{{else}}removed{{end}} a MAC address on {{.When}}.

Member: {{.Member}}
VLAN: {{.VLAN}}
MAC address: {{.MAC}}

Open the port: {{.Link}}`,
		"zh": `{{.Member}} {{if .Added}}添加{{else}}删除{{end}}了 MAC 地址
{{.Who}} 于 {{.When}} {{if .Added}}添加{{else}}删除{{end}}了一个 MAC 地址。

会员：{{.Member}}
VLAN：{{.VLAN}}
MAC 地址：{{.MAC}}

查看端口：{{.Link}}`,
	},
}

func postID(n int64) string { return strconv.FormatInt(n, 10) }

func postTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// postLine keeps a name or title from breaking out of its line: the first line
// of a text is its subject.
func postLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// postClip shortens long texts. The rest is behind the link.
func postClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + " …"
	}
	return s
}

func postLang(language string) string {
	if language == "zh" {
		return "zh"
	}
	return "en"
}

// Notes ------------------------------------------------------------------------

// postNote tells staff that a note was written, changed or deleted. Call it
// before the note is gone, while it is still known who watches it.
func (a *API) postNote(ctx context.Context, tx *sql.Tx, action string, n MemberNote) error {
	set, err := a.postSettings(ctx, tx)
	if err != nil || !set.Notes {
		return err
	}
	var to []postReader
	if len(set.NotesTo) > 0 {
		to, err = postStaff(ctx, tx, set.NotesTo)
	} else {
		// The author knows. People may share an address; one copy is enough.
		rs, e := tx.QueryContext(ctx, `SELECT min(u.id), u.email, `+peopleReads("u")+` FROM users u WHERE u.disabled = 0 AND u.email <> '' AND lower(u.email) IS NOT (SELECT lower(email) FROM users WHERE id = ?1)
			AND EXISTS (SELECT 1 FROM memberships WHERE user_id = u.id AND role = 'operator')
			AND CASE coalesce(json_extract(u.prefs, '$.noteMail'), 'all') WHEN 'none' THEN 0 WHEN 'watched' THEN EXISTS (SELECT 1 FROM member_watches WHERE user_id = u.id AND member_id = ?2) OR EXISTS (SELECT 1 FROM note_watches WHERE user_id = u.id AND note_id = ?3) ELSE 1 END
			GROUP BY lower(u.email) ORDER BY 1`, postMe(ctx), n.MemberID, n.ID)
		to, err = collect(rs, e, func(rs *sql.Rows, p *postReader) error { return rs.Scan(&p.id, &p.email, &p.language) })
	}
	if err != nil {
		return err
	}
	var member string
	if err := tx.QueryRowContext(ctx, `SELECT display_name FROM members WHERE id = ?`, n.MemberID).Scan(&member); err != nil {
		return err
	}
	who, err := postActor(ctx, tx)
	if err != nil {
		return err
	}
	for _, p := range to {
		if err := a.peopleTell(ctx, tx, peopleLetter{To: p.email, Language: p.language, Kind: "note", Member: n.MemberID, Data: map[string]any{
			"Member": postLine(member), "Title": postLine(n.Title), "Body": postClip(n.Body, 5000), "Who": who, "Action": action, "Internal": n.Internal,
			"Choice": p.id != 0, "Link": a.BaseURL + "/members/" + postID(n.MemberID) + "/notes"}}); err != nil {
			return err
		}
	}
	return nil
}

// postShared tells the managers of a member that the exchange has left a
// message for them. It names no staff, like everything members read. The link
// opens the member somebody has chosen last, which matters to people with several.
func (a *API) postShared(ctx context.Context, tx *sql.Tx, n MemberNote) error {
	set, err := a.postSettings(ctx, tx)
	if err != nil || !set.Notes {
		return err
	}
	type reader struct {
		email, language, member string
		several                 bool
	}
	// Nobody can sign in any more for a member that has left.
	rs, err := tx.QueryContext(ctx, `SELECT u.email, `+peopleReads("u")+`, m.display_name, (SELECT count(*) FROM memberships WHERE user_id = u.id) > 1 FROM memberships ms JOIN users u ON u.id = ms.user_id JOIN members m ON m.id = ms.member_id
		WHERE m.id = ? AND u.id <> ? AND ms.role = 'manager' AND u.disabled = 0 AND u.email <> '' AND (m.left_on IS NULL OR m.left_on >= `+settings.Today+`) GROUP BY lower(u.email) ORDER BY min(u.id)`, n.MemberID, postMe(ctx))
	to, err := collect(rs, err, func(rs *sql.Rows, r *reader) error { return rs.Scan(&r.email, &r.language, &r.member, &r.several) })
	if err != nil {
		return err
	}
	for _, r := range to {
		if err := a.peopleTell(ctx, tx, peopleLetter{To: r.email, Language: r.language, Kind: "shared", Member: n.MemberID, Data: map[string]any{
			"Member": postLine(r.member), "Title": postLine(n.Title), "Body": postClip(n.Body, 5000), "Several": r.several, "Link": a.BaseURL + "/portal/notes"}}); err != nil {
			return err
		}
	}
	return nil
}

// postActor names the person at the keyboard.
func postActor(ctx context.Context, tx *sql.Tx) (name string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(nullif(name,''), username) FROM users WHERE id = ?`, postMe(ctx)).Scan(&name)
	return postLine(name), err
}

// Watching ---------------------------------------------------------------------

func (a *API) postWatching(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, me := r.Context(), identity.From(r.Context()).UserID
	out := struct {
		Member bool    `json:"member"`
		Notes  []int64 `json:"notes"`
	}{}
	err = a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM member_watches WHERE user_id = ? AND member_id = m.id) FROM members m WHERE id = ?`, me, id).Scan(&out.Member)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("Member")
	}
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT w.note_id FROM note_watches w JOIN member_notes n ON n.id = w.note_id WHERE w.user_id = ? AND n.member_id = ? ORDER BY 1`, me, id)
	if out.Notes, err = collect(rs, err, func(rs *sql.Rows, n *int64) error { return rs.Scan(n) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) postWatchMember(w http.ResponseWriter, r *http.Request) error {
	return a.postWatch(w, r, "Member", `SELECT EXISTS (SELECT 1 FROM members WHERE id = ?)`,
		`INSERT OR IGNORE INTO member_watches (user_id, member_id) VALUES (?,?)`, `DELETE FROM member_watches WHERE user_id = ? AND member_id = ?`)
}

func (a *API) postWatchNote(w http.ResponseWriter, r *http.Request) error {
	return a.postWatch(w, r, "Note", `SELECT EXISTS (SELECT 1 FROM member_notes WHERE id = ?)`,
		`INSERT OR IGNORE INTO note_watches (user_id, note_id) VALUES (?,?)`, `DELETE FROM note_watches WHERE user_id = ? AND note_id = ?`)
}

// postWatch is not logged, like marking notes as read: it concerns nobody else.
func (a *API) postWatch(w http.ResponseWriter, r *http.Request, what, known, add, remove string) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct{ Watching *bool }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Watching == nil {
		return httpx.Invalid(map[string]string{"watching": "required"})
	}
	ctx := r.Context()
	return peopleNoContent(w, a.tx(ctx, func(tx *sql.Tx) error {
		var there bool
		if err := tx.QueryRowContext(ctx, known, id).Scan(&there); err != nil {
			return err
		}
		if !there {
			return httpx.NotFound(what)
		}
		q := remove
		if *in.Watching {
			q = add
		}
		_, err := tx.ExecContext(ctx, q, identity.From(ctx).UserID, id)
		return err
	}))
}

// PostNotices is what an operator wants to hear about notes.
type PostNotices struct {
	NoteMail string        `json:"noteMail"` // all, watched or none
	Members  []postWatched `json:"members"`
	Notes    []postWatched `json:"notes"`
	Off      string        `json:"off"` // why nothing is sent anyway: "kind", "addresses", "mail" or nothing
}

type postWatched struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	MemberID int64  `json:"memberId"`
	Member   string `json:"member"`
}

func (a *API) postNoticesOf(ctx context.Context, user int64) (out PostNotices, err error) {
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce(json_extract(prefs, '$.noteMail'), 'all') FROM users WHERE id = ?`, user).Scan(&out.NoteMail); err != nil {
		return out, err
	}
	scan := func(rs *sql.Rows, w *postWatched) error { return rs.Scan(&w.ID, &w.Name, &w.MemberID, &w.Member) }
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.display_name, m.id, m.display_name FROM member_watches w JOIN members m ON m.id = w.member_id WHERE w.user_id = ? ORDER BY m.display_name COLLATE NOCASE`, user)
	if out.Members, err = collect(rs, err, scan); err != nil {
		return out, err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT n.id, n.title, m.id, m.display_name FROM note_watches w JOIN member_notes n ON n.id = w.note_id JOIN members m ON m.id = n.member_id WHERE w.user_id = ? ORDER BY m.display_name COLLATE NOCASE, n.title`, user)
	if out.Notes, err = collect(rs, err, scan); err != nil {
		return out, err
	}
	set, err := a.postSettings(ctx, a.DB)
	if err != nil {
		return out, err
	}
	ready := mail.Ready(ctx, a.DB, a.Mail)
	switch {
	case !set.Notes:
		out.Off = "kind"
	case errors.Is(ready, mail.ErrNotConfigured):
		out.Off = "mail"
	case ready != nil:
		return out, ready
	case len(set.NotesTo) > 0:
		out.Off = "addresses"
	}
	return out, nil
}

func (a *API) postNotices(w http.ResponseWriter, r *http.Request) error {
	out, err := a.postNoticesOf(r.Context(), identity.From(r.Context()).UserID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) postSaveNotices(w http.ResponseWriter, r *http.Request) error {
	var in struct{ NoteMail string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains([]string{"all", "watched", "none"}, in.NoteMail) {
		return httpx.Invalid(map[string]string{"noteMail": "choice"})
	}
	ctx, me := r.Context(), identity.From(r.Context())
	err := a.tx(ctx, func(tx *sql.Tx) error {
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(prefs, '$.noteMail'), 'all') FROM users WHERE id = ?`, me.UserID).Scan(&old); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET prefs = json_set(prefs, '$.noteMail', ?), updated_at = ? WHERE id = ?`, in.NoteMail, peopleStamp(a.peopleNow()), me.UserID); err != nil || old == in.NoteMail {
			return err
		}
		return audit(ctx, tx, "update", "user", me.UserID, 0, me.Username, map[string]string{"noteMail": old}, map[string]string{"noteMail": in.NoteMail})
	})
	if err != nil {
		return err
	}
	return a.postNotices(w, r)
}

// Billing ------------------------------------------------------------------------

var postBillingNames = map[string][]string{
	"en": {"Contact", "Address, line 1", "Address, line 2", "Address, line 3", "City", "Postcode", "Country", "Email", "Phone", "Invoice addresses"},
	"zh": {"联系人", "地址第 1 行", "地址第 2 行", "地址第 3 行", "城市", "邮编", "国家或地区", "邮箱", "电话", "发票收件邮箱"},
}

func (b MemberBillingContact) list() []string {
	return []string{b.ContactName, b.Address1, b.Address2, b.Address3, b.City, b.Postcode, b.Country, b.Email, b.Phone, b.InvoiceEmail}
}

type postChange struct{ Name, Before, After string }

// postBilling tells whoever writes the invoices what a member changed. The
// exchange's own edits are no news to it.
func (a *API) postBilling(ctx context.Context, tx *sql.Tx, before, after Member) error {
	was, is := before.Billing.MemberBillingContact, after.Billing.MemberBillingContact
	if was == is || after.BilledByReseller || identity.From(ctx).Role == identity.Operator {
		return nil
	}
	set, err := a.postSettings(ctx, tx)
	if err != nil || !set.Billing {
		return err
	}
	to := set.BillingTo
	if len(to) == 0 {
		x, err := settings.ReadExchange(ctx, tx)
		if err != nil {
			return err
		}
		if x.BillingEmail == "" {
			return nil // the change is in the activity log
		}
		to = []string{x.BillingEmail}
	}
	who, err := postActor(ctx, tx)
	if err != nil {
		return err
	}
	readers, err := postStaff(ctx, tx, to)
	if err != nil {
		return err
	}
	for _, p := range readers {
		names, none := postBillingNames[postLang(p.language)], map[string]string{"en": "(empty)", "zh": "（空）"}[postLang(p.language)]
		changes := []postChange{}
		new := is.list()
		for i, old := range was.list() {
			if old != new[i] {
				changes = append(changes, postChange{names[i], cmp.Or(postLine(old), none), cmp.Or(postLine(new[i]), none)})
			}
		}
		if err := a.peopleTell(ctx, tx, peopleLetter{To: p.email, Language: p.language, Kind: "billing", Member: after.ID, Data: map[string]any{
			"Member": postLine(after.DisplayName), "Who": who, "When": a.peopleWhen(), "Changes": changes, "Link": a.BaseURL + "/members/" + postID(after.ID) + "/company"}}); err != nil {
			return err
		}
	}
	return nil
}

// Incidents ----------------------------------------------------------------------

// postTrouble is the state of one switch or member after a job has run.
type postTrouble struct {
	id         int64
	name, code string // code is empty when all is well
	detail     string
	at         string // of the last attempt
	good       string // of the last success
	sure       bool   // trying again would change nothing, so say it at once
}

// postIrrCodes explains the outcome codes of package irr.
var postIrrCodes = map[string][2]string{
	"tool_missing": {"bgpq4 is not installed on the server", "服务器上没有安装 bgpq4"},
	"timeout":      {"The registry server did not answer in time", "注册库服务器没有及时响应"},
	"failed":       {"The query failed", "查询失败"},
	"bad_answer":   {"The answer could not be read", "回答无法识别"},
	"too_large":    {"The answer is too large. The AS-SET probably includes far too many networks", "回答过大，AS-SET 可能包含了太多网络"},
	"empty":        {"The registry knows nothing about this AS-SET or AS number", "注册库里没有这个 AS-SET 或 AS 号的内容"},
	"shrunk":       {"The list became much shorter and waits for approval", "列表大幅变短，等待确认"},
	"no_source":    {"No IRR source is chosen", "没有选择 IRR 数据源"},
	"bad_object":   {"The AS-SET is not valid", "AS-SET 写法有误"},
	"bad_source":   {"The IRR source is not valid", "IRR 数据源设置有误"},
}

func (a *API) postSwitchStates(ctx context.Context, tx *sql.Tx) ([]postTrouble, error) {
	rs, err := tx.QueryContext(ctx, `SELECT id, name, coalesce(last_poll_error,''), coalesce(last_attempt_at,''), coalesce(last_polled_at,'') FROM switches WHERE active = 1 AND poll = 1`)
	return collect(rs, err, func(rs *sql.Rows, t *postTrouble) error {
		err := rs.Scan(&t.id, &t.name, &t.detail, &t.at, &t.good)
		if t.detail != "" {
			t.code = "silent"
		}
		return err
	})
}

// postIrrStates sums up each member's lists. Codes that only mean "again
// later" are no trouble.
func (a *API) postIrrStates(ctx context.Context, tx *sql.Tx) ([]postTrouble, error) {
	rs, err := tx.QueryContext(ctx, `SELECT m.id, m.display_name, coalesce(max(CASE WHEN r.error NOT IN ('','changed','busy','interrupted','not_current') THEN r.error END), ''), max(r.attempted_at)
		FROM irr_runs r JOIN members m ON m.id = r.member_id WHERE `+queueCurrent+` GROUP BY m.id`)
	return collect(rs, err, func(rs *sql.Rows, t *postTrouble) error {
		err := rs.Scan(&t.id, &t.name, &t.code, &t.at)
		t.good, t.sure = t.at, slices.Contains([]string{"empty", "shrunk", "bad_object", "no_source", "bad_source", "too_large"}, t.code)
		return err
	})
}

// postRun is how an IRR run went as a whole.
type postRun struct {
	err    error
	worked bool // at least one member was refreshed completely
}

type postNews struct{ name, code, detail, since string }

// postIncidents compares the state after a job with the incidents on record.
// Staff hear of each once when it starts and once when it is over. A single
// lost answer is no incident yet: that takes two failures in a row, unless the
// cause is certain. run matters for "irr" only.
func (a *API) postIncidents(ctx context.Context, kind string, run postRun) error {
	told := false
	err := a.tx(ctx, func(tx *sql.Tx) error {
		set, err := a.postSettings(ctx, tx)
		if err != nil {
			return err
		}
		var states []postTrouble
		var unclear bool
		on := set.Switches
		if kind == "switch" {
			states, err = a.postSwitchStates(ctx, tx)
		} else if states, err = a.postIrrStates(ctx, tx); err == nil {
			on = set.Irr
			whole := postTrouble{at: peopleStamp(a.peopleNow())}
			if whole.good = whole.at; run.err != nil {
				whole.detail = postLine(run.err.Error())
				whole.code, _, _ = strings.Cut(whole.detail, " ")
				whole.sure = whole.code == "tool_missing"
			}
			// A run with nothing to do proves neither.
			unclear = run.err == nil && !run.worked && len(states) > 0
			if !unclear {
				states = append(states, whole)
			}
		}
		if err != nil {
			return err
		}
		if err := mail.Ready(ctx, tx, a.Mail); errors.Is(err, mail.ErrNotConfigured) {
			on = false // whoever sets up mail later still hears of what is wrong then
		} else if err != nil {
			return err
		}

		type open struct {
			id                 int64
			opened, last, told string
			failures           int
		}
		rs, err := tx.QueryContext(ctx, `SELECT subject_id, opened_at, last_attempt, coalesce(told_at,''), failures FROM incidents WHERE kind = ?`, kind)
		list, err := collect(rs, err, func(rs *sql.Rows, o *open) error { return rs.Scan(&o.id, &o.opened, &o.last, &o.told, &o.failures) })
		if err != nil {
			return err
		}
		known := map[int64]open{}
		for _, o := range list {
			known[o.id] = o
		}
		_, quiet := known[0] // the run as a whole is known to fail
		if unclear {
			delete(known, 0) // so it stays on record as it is
		} else {
			quiet = false
		}
		var started, over []postNews
		now := peopleStamp(a.peopleNow())
		drop := func(id int64) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM incidents WHERE kind = ? AND subject_id = ?`, kind, id)
			return err
		}
		slices.SortFunc(states, func(a, b postTrouble) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), cmp.Compare(a.id, b.id))
		})
		for _, t := range states {
			o, was := known[t.id]
			delete(known, t.id)
			if t.code == "" {
				if !was || t.good < o.opened { // a changed address clears the error, but proves nothing
					continue
				}
				if o.told != "" && on {
					over = append(over, postNews{name: t.name, since: o.opened})
				}
				if err := drop(t.id); err != nil {
					return err
				}
				continue
			}
			if !was {
				o = open{id: t.id, opened: t.at, failures: 0}
			}
			if o.last != t.at {
				o.failures++
			}
			if kind == "irr" && t.id == 0 {
				quiet = true // it explains why members fail, and comes first
			}
			if o.told == "" && on && (t.sure || o.failures > 1 && (t.id == 0 || !quiet)) {
				o.told = now
				started = append(started, postNews{t.name, t.code, t.detail, o.opened})
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO incidents (kind, subject_id, opened_at, last_attempt, failures, detail, told_at) VALUES (?1,?2,?3,?4,?5,?6,nullif(?7,''))
				ON CONFLICT (kind, subject_id) DO UPDATE SET last_attempt = ?4, failures = ?5, detail = ?6, told_at = nullif(?7,'')`, kind, t.id, o.opened, t.at, o.failures, cmp.Or(t.detail, t.code), o.told); err != nil {
				return err
			}
		}
		// Switched off, deleted or no longer refreshed: over, but no good news.
		for id := range known {
			if err := drop(id); err != nil {
				return err
			}
		}
		if len(started)+len(over) == 0 {
			return nil
		}
		told = true
		return a.postTell(ctx, tx, kind, set.AlertsTo, started, over)
	})
	if err == nil && told {
		a.post().Soon()
	}
	return err
}

func (a *API) postTell(ctx context.Context, tx *sql.Tx, kind string, to []string, started, over []postNews) error {
	readers, err := postStaff(ctx, tx, to)
	if err != nil {
		return err
	}
	type line struct{ Name, Detail, Since string }
	for _, p := range readers {
		zh := postLang(p.language) == "zh"
		lines := func(news []postNews) []line {
			out := []line{}
			for _, n := range news {
				l := line{Name: postLine(n.name), Detail: postClip(postLine(n.detail), 300), Since: n.since}
				if at, err := time.Parse(time.RFC3339, n.since); err == nil {
					l.Since = postTime(at)
				}
				if text, ok := postIrrCodes[n.code]; ok {
					if l.Detail = text[0]; zh {
						l.Detail = text[1]
					}
				}
				if l.Name == "" { // the IRR run as a whole
					if l.Name = "All members"; zh {
						l.Name = "全部会员"
					}
				}
				out = append(out, l)
			}
			return out
		}
		data := map[string]any{"Started": lines(started), "Over": lines(over), "One": ""}
		subject := lines(started)
		if len(subject) == 0 {
			subject = lines(over)
		}
		if len(subject) == 1 {
			data["One"] = subject[0].Name
		}
		if err := a.peopleTell(ctx, tx, peopleLetter{To: p.email, Language: p.language, Kind: kind, Life: 24 * time.Hour, Data: data}); err != nil {
			return err
		}
	}
	return nil
}

// MAC addresses ------------------------------------------------------------------

// postMACs tells staff which MAC address a member added to its port or took
// away. The exchange's own edits are no news to it.
func (a *API) postMACs(ctx context.Context, tx *sql.Tx, before, after Port) error {
	if identity.From(ctx).Role == identity.Operator {
		return nil
	}
	set, err := a.postSettings(ctx, tx)
	if err != nil || !set.Macs {
		return err
	}
	type change struct {
		added     bool
		vlan, mac string
	}
	var changes []change
	missing := func(from, in Port, added bool) {
		for _, v := range from.VLANs {
			for _, m := range v.MACs {
				if !slices.ContainsFunc(in.VLANs, func(o PortVLAN) bool {
					return o.ID == v.ID && slices.ContainsFunc(o.MACs, func(n PortMAC) bool { return n.MAC == m.MAC })
				}) {
					changes = append(changes, change{added, v.VLAN, portsColons(m.MAC)})
				}
			}
		}
	}
	missing(after, before, true)
	missing(before, after, false)
	who, err := postActor(ctx, tx)
	if err != nil {
		return err
	}
	readers, err := postStaff(ctx, tx, set.MacsTo)
	if err != nil {
		return err
	}
	for _, c := range changes {
		for _, p := range readers {
			if err := a.peopleTell(ctx, tx, peopleLetter{To: p.email, Language: p.language, Kind: "mac", Member: after.MemberID, Data: map[string]any{
				"Member": postLine(after.Member), "Who": who, "When": postTime(a.peopleNow()), "Added": c.added, "VLAN": postLine(c.vlan), "MAC": c.mac, "Link": a.BaseURL + "/ports/" + postID(after.ID)}}); err != nil {
				return err
			}
		}
	}
	return nil
}
