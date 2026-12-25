package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// PeeringTemplate is the wording a request starts from. A line whose
// placeholders are all empty is left out, so templates need no conditions.
type PeeringTemplate struct {
	Language  string `json:"language"`
	Subject   string `json:"subject"`
	Text      string `json:"text"`
	Own       bool   `json:"own"` // the member changed it
	UpdatedAt string `json:"updatedAt"`
	UpdatedBy string `json:"updatedBy"` // empty for members when somebody of the exchange wrote it
	Version   int64  `json:"version"`   // 0 for the built-in text
	byStaff   bool
}

// shownTo leaves out who at the exchange wrote a text for a member.
func (t PeeringTemplate) shownTo(p *identity.Principal) PeeringTemplate {
	if t.byStaff && p.Role != identity.Operator {
		t.UpdatedBy = ""
	}
	return t
}

var peeringLanguages = []string{"en", "zh"}

var peeringPlaces = []string{"partner", "partner_asn", "member", "asn", "exchange", "location", "addresses", "as_set", "max_prefixes", "peeringdb", "website", "noc", "sender"}

var peeringWording = map[string]PeeringTemplate{
	"en": {Subject: "[{exchange}] Peering request from {member} (AS{asn})", Text: `Hello {partner} peering team,

This is {member}, AS{asn}. Like you, we are connected to {exchange}.
Would you set up direct BGP sessions with us at these addresses?

{addresses}

About our network:

  ASN: AS{asn}
  AS-SET: {as_set}
  Maximum prefixes: {max_prefixes}
  PeeringDB: {peeringdb}
  Website: {website}
  Exchange location: {location}
  NOC: {noc}

Please reply once your side is ready, or if something is missing. We will
configure ours as soon as we hear from you.

Best regards,
{sender}
{member}`},
	"zh": {Subject: "[{exchange}] {member}（AS{asn}）的对等互联请求", Text: `{partner} 互联团队，您好：

我们是 {member}，AS{asn}，与贵方同在 {exchange} 接入。
希望能与贵方直接建立 BGP 会话，双方地址如下：

{addresses}

我方网络信息：

  ASN：AS{asn}
  AS-SET：{as_set}
  最大前缀数：{max_prefixes}
  PeeringDB：{peeringdb}
  网站：{website}
  交换中心所在地：{location}
  NOC：{noc}

贵方配置完成后，或需要更多信息时，请直接回复本邮件。
收到回复后，我们会尽快完成我方配置。

此致
{sender}
{member}`},
}

// Fixed parts of the mail that the sender cannot edit away: whoever gets it
// must be able to tell where it came from.
var peeringWords = map[string]map[string]string{
	"en": {"ours": "ours", "theirs": "yours", "idle": " (not connected yet)", "footer": "Sent by %s for %s through the member portal of %s.\nReplies go to %s.", "exchange": "Sent by the exchange for %s through the member portal of %s.\nReplies go to %s."},
	"zh": {"ours": "我方", "theirs": "贵方", "idle": "（尚未连通）", "footer": "本邮件由 %s 代表 %s 通过 %s 的会员系统发送。\n回复将发送至 %s。", "exchange": "本邮件由交换中心代表 %s 通过 %s 的会员系统发送。\n回复将发送至 %s。"},
}

func peeringLoadTemplates(ctx context.Context, q peeringQuerier, member int64) ([]PeeringTemplate, error) {
	out := []PeeringTemplate{}
	for _, l := range peeringLanguages {
		t := peeringWording[l]
		err := q.QueryRowContext(ctx, `SELECT subject, body, updated_at, updated_by, by_staff, version FROM peering_templates WHERE member_id = ? AND language = ?`, member, l).Scan(&t.Subject, &t.Text, &t.UpdatedAt, &t.UpdatedBy, &t.byStaff, &t.Version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		t.Language, t.Own = l, err == nil
		out = append(out, t)
	}
	return out, nil
}

func (a *API) peeringTemplates(w http.ResponseWriter, r *http.Request) error {
	self, err := a.peeringSelf(r)
	if err != nil {
		return err
	}
	return a.peeringTemplateAnswer(w, r, self)
}

func (a *API) peeringTemplateAnswer(w http.ResponseWriter, r *http.Request, self PeeringSelf) error {
	all, err := peeringLoadTemplates(r.Context(), a.DB, self.ID)
	if err != nil {
		return err
	}
	for i := range all {
		all[i] = all[i].shownTo(identity.From(r.Context()))
	}
	return httpx.JSON(w, 200, map[string]any{"templates": all, "places": peeringPlaces})
}

func peeringLanguage(r *http.Request) (string, error) {
	l := chi.URLParam(r, "language")
	if !slices.Contains(peeringLanguages, l) {
		return "", httpx.NotFound("Template")
	}
	return l, nil
}

func (a *API) peeringSaveTemplate(w http.ResponseWriter, r *http.Request) error {
	self, _, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	language, err := peeringLanguage(r)
	if err != nil {
		return err
	}
	var in struct {
		Subject string `json:"subject"`
		Text    string `json:"text"`
		Version int64  `json:"version"` // of the text the writer started from
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	peeringCheckText(c, &in.Subject, &in.Text)
	for field, text := range map[string]string{"subject": in.Subject, "text": in.Text} {
		for _, m := range patchPlace.FindAllStringSubmatch(text, -1) {
			if c[field] == "" && !slices.Contains(peeringPlaces, m[1]) {
				c[field] = "placeholder"
			}
		}
	}
	if strings.Contains(in.Subject, "{addresses}") {
		c["subject"] = "placeholder"
	}
	if err := c.err(); err != nil {
		return err
	}
	return a.peeringStoreTemplate(w, r, self, language, func(ctx context.Context, tx *sql.Tx, old PeeringTemplate) error {
		if old.Subject == in.Subject && old.Text == in.Text {
			return nil
		}
		if old.Version != in.Version {
			return peeringTemplateConflict(ctx, old)
		}
		by, err := peeringAuthorOf(ctx, tx)
		if err != nil {
			return err
		}
		// Counting from the clock keeps a number from coming back after a reset.
		_, err = tx.ExecContext(ctx, `INSERT INTO peering_templates (member_id, language, subject, body, updated_at, updated_by, by_staff, version) VALUES (?1,?2,?3,?4,?5,?6,?7,unixepoch())
			ON CONFLICT (member_id, language) DO UPDATE SET subject = ?3, body = ?4, updated_at = ?5, updated_by = ?6, by_staff = ?7, version = max(version + 1, unixepoch())`, self.ID, language, in.Subject, in.Text, platformStamp(platformNow()), by.name, by.staff)
		return err
	})
}

// peeringTemplateConflict tells the second of two writers what the first wrote.
func peeringTemplateConflict(ctx context.Context, cur PeeringTemplate) error {
	cur = cur.shownTo(identity.From(ctx))
	return peeringFail(409, "conflict", "Someone else changed this text in the meantime", Conflict{Current: cur, ChangedBy: cur.UpdatedBy, ChangedAt: cur.UpdatedAt})
}

func (a *API) peeringResetTemplate(w http.ResponseWriter, r *http.Request) error {
	self, _, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	language, err := peeringLanguage(r)
	if err != nil {
		return err
	}
	return a.peeringStoreTemplate(w, r, self, language, func(ctx context.Context, tx *sql.Tx, old PeeringTemplate) error {
		// The interface names the text it showed; others may just ask for the built-in one.
		if seen := r.URL.Query().Get("version"); seen != "" && old.Own && seen != strconv.FormatInt(old.Version, 10) {
			return peeringTemplateConflict(ctx, old)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM peering_templates WHERE member_id = ? AND language = ?`, self.ID, language)
		return err
	})
}

func (a *API) peeringStoreTemplate(w http.ResponseWriter, r *http.Request, self PeeringSelf, language string, store func(context.Context, *sql.Tx, PeeringTemplate) error) error {
	ctx, at := r.Context(), slices.Index(peeringLanguages, language)
	err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := peeringLoadTemplates(ctx, tx, self.ID)
		if err != nil {
			return err
		}
		if err := store(ctx, tx, old[at]); err != nil {
			return err
		}
		cur, err := peeringLoadTemplates(ctx, tx, self.ID)
		if err != nil {
			return err
		}
		if old[at].Subject == cur[at].Subject && old[at].Text == cur[at].Text {
			return nil
		}
		text := func(t PeeringTemplate) map[string]string {
			return map[string]string{"subject": t.Subject, "text": t.Text}
		}
		return audit(ctx, tx, "update", "peering_template", self.ID, self.ID, self.Name+" ("+language+")", text(old[at]), text(cur[at]))
	})
	if err != nil {
		return err
	}
	return a.peeringTemplateAnswer(w, r, self)
}

var peeringGap = regexp.MustCompile(`\n(?:[\pZ\p{Cf}\t]*\n){3,}`)

// peeringCheckText also tidies the text: a long gap would push the line that
// names the sender out of sight.
func peeringCheckText(c check, subject, text *string) {
	*subject = strings.ReplaceAll(*subject, "\t", " ")
	c.text("subject", subject, true, 200)
	if strings.ContainsFunc(*subject, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) }) {
		c["subject"] = "one_line" // a mail header takes none of these
	}
	*text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").Replace(*text))
	*text = peeringGap.ReplaceAllString(*text, "\n\n\n")
	c.text("text", text, true, 10_000)
}

// PeeringSender is where answers go and who may get a copy. The recipient is
// always the address the partner registered: this is not a general mailer.
type PeeringSender struct {
	Name    string   `json:"name"` // empty when the exchange writes for the member, whoever it is
	ReplyTo string   `json:"replyTo"`
	Copies  []string `json:"copies"` // the addresses that may be asked for a copy
}

// peeringLoadSender uses the address of the person who writes. When somebody
// of the exchange writes for a member, the answer belongs to the member.
func peeringLoadSender(ctx context.Context, q peeringQuerier, self PeeringSelf) (s PeeringSender, err error) {
	p := identity.From(ctx)
	var name, own, peering, noc string
	if err := q.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, p.UserID).Scan(&name, &own); err != nil {
		return s, err
	}
	if err := q.QueryRowContext(ctx, `SELECT coalesce(peering_email,''), coalesce(noc_email,'') FROM members WHERE id = ?`, self.ID).Scan(&peering, &noc); err != nil {
		return s, err
	}
	// Marks that turn the direction of writing would garble the line that says who sent the mail.
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, name)
	if s.Name = strings.Join(strings.Fields(name), " "); s.Name == "" {
		s.Name = p.Username
	}
	order := []string{own, peering, noc}
	if p.Role == identity.Operator && p.MemberID != self.ID || p.ActorID != 0 {
		// The history says the same, see peeringAuthorOf.
		s.Name, order = "", []string{peering, noc, own}
	}
	s.Copies = []string{}
	for _, v := range order {
		c := check{}
		if c.email("v", &v); v == "" || len(c) > 0 || slices.ContainsFunc(s.Copies, func(o string) bool { return strings.EqualFold(o, v) }) {
			continue
		}
		s.Copies = append(s.Copies, v)
	}
	if len(s.Copies) > 0 {
		s.ReplyTo = s.Copies[0]
	}
	return s, nil
}

// peeringValues fills the placeholders. Sessions that already run are left out
// while others are still missing.
func peeringValues(ctx context.Context, q peeringQuerier, p peeringPair, from PeeringSender, language string) (map[string]string, settings.Exchange, error) {
	x, err := settings.ReadExchange(ctx, q)
	if err != nil {
		return nil, x, err
	}
	var website, asSet4, asSet6, nocEmail, nocPhone, nocPhone24h string
	var max4, max6 *int64
	var listed bool
	err = q.QueryRowContext(ctx, `SELECT coalesce(website,''), coalesce(as_set_v4,''), coalesce(as_set_v6,''), coalesce(noc_email,''), coalesce(noc_phone,''), coalesce(noc_phone_24h,''), max_prefixes_v4, max_prefixes_v6, in_peeringdb FROM members WHERE id = ?`, p.self.ID).
		Scan(&website, &asSet4, &asSet6, &nocEmail, &nocPhone, &nocPhone24h, &max4, &max6, &listed)
	if err != nil {
		return nil, x, err
	}
	d, words := p.detail, peeringWords[language]
	join := func(list ...string) string {
		out := []string{}
		for _, v := range list {
			if v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		return strings.Join(out, ", ")
	}
	missing := map[peeringPlace]bool{}
	for _, n := range d.Networks {
		for family, c := range map[int]*PeeringCell{4: n.IPv4, 6: n.IPv6} {
			if c != nil && !c.Session {
				missing[peeringPlace{n.VLANID, family}] = true
			}
		}
	}
	names := map[int64]string{}
	for _, v := range d.VLANs {
		names[v.ID] = v.Name
	}
	var lines []string
	last, room := int64(0), 6000 // of the 10,000 characters that a text may have
pairs:
	for _, at := range d.Addresses {
		if len(missing) > 0 && !missing[peeringPlace{at.VLANID, at.Family}] {
			continue
		}
		if at.VLANID != last {
			lines, last = append(lines, "  "+names[at.VLANID]), at.VLANID
		}
		for _, ours := range at.offered(at.Ours, words["idle"]) {
			for _, theirs := range at.offered(at.Theirs, words["idle"]) {
				line := fmt.Sprintf("    IPv%d  %s %s  %s %s", at.Family, words["ours"], ours, words["theirs"], theirs)
				if room -= len(line); room < 0 {
					lines = append(lines, "    …")
					break pairs
				}
				lines = append(lines, line)
			}
		}
	}
	limit := func(family string, n *int64) string {
		if n == nil {
			return ""
		}
		return "IPv" + family + " " + strconv.FormatInt(*n, 10)
	}
	v := map[string]string{
		"partner": d.Name, "partner_asn": strconv.FormatInt(d.ASN, 10), "member": p.self.Name, "exchange": x.SiteName, "location": join(x.City, x.Country), "addresses": strings.Join(lines, "\n"),
		"as_set": join(asSet4, asSet6), "max_prefixes": join(limit("4", max4), limit("6", max6)), "website": website, "noc": join(nocEmail, nocPhone, nocPhone24h), "sender": from.Name,
	}
	if p.self.ASN != nil {
		v["asn"] = strconv.FormatInt(*p.self.ASN, 10)
		if listed {
			v["peeringdb"] = "https://www.peeringdb.com/asn/" + v["asn"]
		}
	}
	return v, x, nil
}

func (a *API) peeringDraft(w http.ResponseWriter, r *http.Request) error {
	self, set, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	partner, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	language := r.URL.Query().Get("lang")
	if !slices.Contains(peeringLanguages, language) {
		language = "en"
	}
	ctx := r.Context()
	p, err := peeringLoadPair(ctx, a.DB, set, self, partner)
	if err != nil {
		return err
	}
	if err := a.peeringMailOff(ctx, &p.detail); err != nil {
		return err
	}
	from, err := peeringLoadSender(ctx, a.DB, self)
	if err != nil {
		return err
	}
	values, _, err := peeringValues(ctx, a.DB, p, from, language)
	if err != nil {
		return err
	}
	all, err := peeringLoadTemplates(ctx, a.DB, self.ID)
	if err != nil {
		return err
	}
	t := all[slices.Index(peeringLanguages, language)]
	subject := []rune(strings.Join(strings.Fields(patchFill(t.Subject, values)), " "))
	return httpx.JSON(w, 200, map[string]any{"to": peeringMailbox(p.detail.Contact.PeeringEmail), "from": from, "language": language, "ownTemplate": t.Own,
		"subject": strings.TrimSpace(string(subject[:min(len(subject), 200)])), "text": patchFill(t.Text, values), "refusal": p.detail.Refusal, "nextAt": p.detail.NextAt, "lastRequest": p.detail.LastRequest})
}

// peeringOutgoing is a request as it leaves the server.
type peeringOutgoing struct {
	To      string   `json:"to"`
	ReplyTo string   `json:"replyTo"`
	Copies  []string `json:"copies"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

type peeringInput struct {
	Language string   `json:"language"`
	Subject  string   `json:"subject"`
	Text     string   `json:"text"`
	Copies   []string `json:"copies"`
	Again    bool     `json:"again"` // the sender knows about the recent request
}

func (in *peeringInput) read(w http.ResponseWriter, r *http.Request) error {
	if err := httpx.Decode(w, r, in); err != nil {
		return err
	}
	c := check{}
	peeringCheckText(c, &in.Subject, &in.Text)
	if !slices.Contains(peeringLanguages, in.Language) {
		c["language"] = "choice"
	}
	return c.err()
}

// peeringCompose builds exactly what is sent. The preview shares it, so the
// two cannot differ.
func peeringCompose(ctx context.Context, q peeringQuerier, p peeringPair, in peeringInput) (m peeringOutgoing, err error) {
	from, err := peeringLoadSender(ctx, q, p.self)
	if err != nil {
		return m, err
	}
	if from.ReplyTo == "" {
		return m, peeringFail(409, "no_reply_address", "Neither the sender nor the member has a mail address for replies", nil)
	}
	x, err := settings.ReadExchange(ctx, q)
	if err != nil {
		return m, err
	}
	m = peeringOutgoing{To: peeringMailbox(p.detail.Contact.PeeringEmail), ReplyTo: from.ReplyTo, Copies: []string{}, Subject: in.Subject}
	for _, v := range in.Copies {
		at := slices.IndexFunc(from.Copies, func(o string) bool { return strings.EqualFold(o, strings.TrimSpace(v)) })
		if at < 0 {
			return m, httpx.Invalid(map[string]string{"copies": "not_yours"})
		}
		if !slices.Contains(m.Copies, from.Copies[at]) {
			m.Copies = append(m.Copies, from.Copies[at])
		}
	}
	words, facts := peeringWords[in.Language], []any{p.self.Name, x.SiteName, from.ReplyTo}
	footer := fmt.Sprintf(words["exchange"], facts...)
	if from.Name != "" {
		footer = fmt.Sprintf(words["footer"], append([]any{from.Name}, facts...)...)
	}
	m.Text = in.Text + "\n\n-- \n" + footer
	return m, nil
}

func (a *API) peeringPreview(w http.ResponseWriter, r *http.Request) error {
	self, set, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	partner, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	var in peeringInput
	if err := in.read(w, r); err != nil {
		return err
	}
	p, err := peeringLoadPair(r.Context(), a.DB, set, self, partner)
	if err != nil {
		return err
	}
	if p.detail.Refusal == "no_address" {
		return peeringRefused(p)
	}
	m, err := peeringCompose(r.Context(), a.DB, p, in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, m)
}

const peeringRecent = 30 // days in which a second request needs a confirmation

func peeringRefused(p peeringPair) error {
	d := p.detail
	switch d.Refusal {
	case "too_soon", "daily_limit":
		return peeringFail(429, "request_"+d.Refusal, "Another request has to wait", map[string]any{"until": d.NextAt, "limit": p.set.RequestsPerDay})
	}
	return peeringFail(409, "request_"+d.Refusal, "This partner cannot be sent a request", nil)
}

// peeringSend notes the request and puts it in the outbox in one step. The
// limits are checked in the same transaction, so two clicks at once cannot
// both pass.
func (a *API) peeringSend(w http.ResponseWriter, r *http.Request) error {
	self, set, err := a.peeringActor(r)
	if err != nil {
		return err
	}
	partner, err := peeringPartnerID(r)
	if err != nil {
		return err
	}
	var in peeringInput
	if err := in.read(w, r); err != nil {
		return err
	}
	ctx := r.Context()
	off := func(err error) error {
		if errors.Is(err, mail.ErrNotConfigured) {
			return peeringFail(503, "mail_off", "Mail is not set up on this server", nil)
		}
		return err
	}
	if err := mail.Ready(ctx, a.DB, a.Mail); err != nil {
		return off(err)
	}
	var queued int64
	err = a.tx(ctx, func(tx *sql.Tx) error {
		p, err := peeringLoadPair(ctx, tx, set, self, partner)
		if err != nil {
			return err
		}
		if p.detail.Refusal != "" {
			return peeringRefused(p)
		}
		if last := p.detail.LastRequest; !in.Again && last > platformStamp(platformNow().AddDate(0, 0, -peeringRecent)) {
			return peeringFail(409, "request_recent", "This partner was asked not long ago", map[string]string{"at": last})
		}
		m, err := peeringCompose(ctx, tx, p, in)
		if err != nil {
			return err
		}
		by, err := peeringAuthorOf(ctx, tx)
		if err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO peering_history (member_id, partner_id, kind, at, username, by_staff, requests, outcome, recipient, reply_to, copies, subject, body) VALUES (?,?,'request',?,?,?,1,'sending',?,?,?,?,?) RETURNING id`,
			self.ID, partner, platformStamp(platformNow()), by.name, by.staff, m.To, m.ReplyTo, peeringJSON(m.Copies), m.Subject, m.Text).Scan(&id); err != nil {
			return err
		}
		if queued, err = a.post().Add(ctx, tx, outbox.Mail{Kind: "peering", To: []string{m.To}, Alone: m.Copies, ReplyTo: m.ReplyTo, Subject: m.Subject, Text: m.Text, Member: self.ID, Peering: id, By: postMe(ctx)}); err != nil {
			return err
		}
		return audit(ctx, tx, "mail", "peering", partner, self.ID, p.detail.Name, nil, map[string]any{"to": m.To, "replyTo": m.ReplyTo, "subject": m.Subject})
	})
	if err != nil {
		return off(err)
	}
	boxes, err := a.post().Deliver(ctx, queued, peopleWait)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(boxes, func(b outbox.Box) bool { return !b.Alone && b.Status == "failed" }) {
		return peeringFail(502, "mail_failed", "The mail server refused the mail to this partner", nil)
	}
	return a.peeringAnswer(w, r, self, set)
}
