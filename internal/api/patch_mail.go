package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
)

// PatchDraft is a mail an operator reads and edits before it goes out. People
// in copy get their own message, so the others do not see their addresses.
type PatchDraft struct {
	To           []string `json:"to"`
	Copy         []string `json:"copy"`
	Subject      string   `json:"subject"`
	Text         string   `json:"text"`
	AttachLetter bool     `json:"attachLetter"`
	Files        []int64  `json:"files"` // shared files to attach
}

type PatchAttachment struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int    `json:"size"`
}

type PatchMail struct {
	ID          int64    `json:"id"`
	Kind        string   `json:"kind"`
	To          []string `json:"to"`
	Copy        []string `json:"copy"`
	Subject     string   `json:"subject"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments"`
	Outcome     string   `json:"outcome"`
	SentBy      string   `json:"sentBy"`
	SentAt      string   `json:"sentAt"`
}

const (
	patchMailLimit = 20 << 20 // attachments together; most mail servers refuse more
	patchMailWait  = 30 * time.Second
)

func patchMailsOf(ctx context.Context, q patchQuerier, where string, arg any) ([]PatchMail, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, kind, recipients, copies, subject, body, attachments, outcome, sent_by, sent_at FROM patch_mails WHERE `+where+` ORDER BY id DESC`, arg)
	return collect(rs, err, func(rs *sql.Rows, m *PatchMail) error {
		var to, cc, files string
		if err := rs.Scan(&m.ID, &m.Kind, &to, &cc, &m.Subject, &m.Text, &files, &m.Outcome, &m.SentBy, &m.SentAt); err != nil {
			return err
		}
		for raw, v := range map[string]*[]string{to: &m.To, cc: &m.Copy, files: &m.Attachments} {
			if err := json.Unmarshal([]byte(raw), v); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *API) patchMailRoutes(r chi.Router) {
	handle(r, "GET", "/patch/ports/{id}/mail/{kind}", a.draftPatchMail)
	handle(r, "POST", "/patch/ports/{id}/mail/{kind}/preview", func(w http.ResponseWriter, r *http.Request) error {
		m, err := a.readPatchMail(w, r)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"to": m.draft.To, "copy": m.draft.Copy, "subject": m.draft.Subject, "text": m.draft.Text, "attachments": m.list()})
	})
	handle(r, "POST", "/patch/ports/{id}/mail/{kind}", a.sendPatchMail)
}

// patchMailPort loads a port that mail can be about.
func (a *API) patchMailPort(r *http.Request) (p PatchPort, kind string, err error) {
	id, err := idParam(r)
	if err != nil {
		return p, "", err
	}
	if kind = chi.URLParam(r, "kind"); !slices.Contains(patchMailKinds, kind) {
		return p, "", httpx.NotFound("Mail")
	}
	if p, err = getPatchPort(r.Context(), a.DB, id); err != nil {
		return p, "", err
	}
	if p.MemberID == nil || !patchInUse(p.State) {
		return p, "", patchConflict("no_member", "This port has no member to write to", nil)
	}
	return p, kind, nil
}

func (a *API) draftPatchMail(w http.ResponseWriter, r *http.Request) error {
	p, kind, err := a.patchMailPort(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	set, err := loadPatchSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	language := r.URL.Query().Get("lang")
	if language != "zh" {
		language = "en"
	}
	shared, err := patchFilesOf(ctx, a.DB, `f.patch_port_id = ? AND f.private = 0`, p.ID)
	if err != nil {
		return err
	}
	attached := shared
	if kind == "connect" || kind == "letter" {
		attached = nil
	}
	t, own := set.Templates[kind+"."+language]
	if !own {
		t = patchTemplates[kind+"."+language]
	}
	values := a.patchValues(p, set, language, attached)
	d := PatchDraft{To: []string{}, Copy: []string{}, Subject: strings.Join(strings.Fields(patchFill(t.Subject, values)), " "), Text: patchFill(t.Text, values), AttachLetter: p.Letter != nil && !p.Letter.Expired && (kind == "connect" || kind == "letter"), Files: []int64{}}
	var noc string
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce(noc_email,'') FROM members WHERE id = ?`, *p.MemberID).Scan(&noc); err != nil {
		return err
	}
	if noc != "" {
		d.To = append(d.To, noc)
	}
	if set.SupportEmail != "" {
		d.Copy = append(d.Copy, set.SupportEmail)
	}
	for _, f := range attached {
		d.Files = append(d.Files, f.ID)
	}
	// Whether mail works at all is said before anybody writes one.
	return httpx.JSON(w, 200, map[string]any{"draft": d, "shared": shared, "letter": p.Letter, "configured": mail.Ready(ctx, a.DB, a.Mail) == nil})
}

type patchOutgoing struct {
	port  PatchPort
	kind  string
	draft PatchDraft
	files []mail.Attachment
}

func (m patchOutgoing) list() []PatchAttachment {
	out := []PatchAttachment{}
	for _, f := range m.files {
		out = append(out, PatchAttachment{f.Name, f.Type, len(f.Data)})
	}
	return out
}

// patchAddresses trims, drops repeats and reports the first bad address.
func patchAddresses(c check, field string, in []string) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, v) }) {
			continue
		}
		if a, err := netmail.ParseAddress(v); err != nil || a.Address != v || len(v) > 254 || strings.ContainsAny(v, "\r\n") {
			c[field] = "email"
		}
		out = append(out, v)
	}
	if len(out) > 20 {
		c[field] = "too_many"
	}
	return out
}

// readPatchMail builds exactly what would be sent. Preview and sending share
// it, so the preview cannot differ from the mail.
func (a *API) readPatchMail(w http.ResponseWriter, r *http.Request) (m patchOutgoing, err error) {
	if m.port, m.kind, err = a.patchMailPort(r); err != nil {
		return m, err
	}
	if err := httpx.Decode(w, r, &m.draft); err != nil {
		return m, err
	}
	d, c := &m.draft, check{}
	d.To, d.Copy = patchAddresses(c, "to", d.To), patchAddresses(c, "copy", d.Copy)
	if len(d.To) == 0 {
		c["to"] = "required"
	}
	d.Copy = slices.DeleteFunc(d.Copy, func(v string) bool {
		return slices.ContainsFunc(d.To, func(o string) bool { return strings.EqualFold(o, v) })
	})
	c.text("subject", &d.Subject, true, 255)
	if strings.ContainsAny(d.Subject, "\r\n") {
		c["subject"] = "one_line"
	}
	d.Text = strings.ReplaceAll(d.Text, "\r\n", "\n")
	c.text("text", &d.Text, true, 65535)
	if err := c.err(); err != nil {
		return m, err
	}
	ctx := r.Context()
	if d.AttachLetter {
		if m.port.Letter == nil {
			return m, errPatchNoLetter
		}
		if m.port.Letter.Expired {
			return m, errPatchLetterExpired
		}
		pdf, name, err := a.renderPatchLetter(ctx, m.port)
		if err != nil {
			return m, err
		}
		m.files = append(m.files, mail.Attachment{Name: name, Type: "application/pdf", Data: pdf})
	}
	total := 0
	for i, id := range d.Files {
		if slices.Contains(d.Files[:i], id) {
			continue
		}
		f, err := getPatchFile(ctx, a.DB, id)
		if err != nil || f.port == nil || *f.port != m.port.ID {
			return m, httpx.Invalid(map[string]string{"files": "gone"})
		}
		if f.Private { // mail to the member would reveal it
			return m, httpx.Invalid(map[string]string{"files": "private"})
		}
		if total += int(f.Size); total > patchMailLimit {
			return m, httpx.Invalid(map[string]string{"files": "too_large"})
		}
		data, err := a.readPatchFile(f)
		if err != nil {
			return m, err
		}
		m.files = append(m.files, mail.Attachment{Name: f.Name, Type: f.Type, Data: data})
	}
	return m, nil
}

func (a *API) readPatchFile(f PatchFile) ([]byte, error) {
	file, err := a.openPatchFile(f)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, PatchFileLimit))
}

// sendPatchMail records the mail and puts it in the outbox in one step, tries
// to send it at once and says how far it got.
func (a *API) sendPatchMail(w http.ResponseWriter, r *http.Request) error {
	m, err := a.readPatchMail(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	names := []string{}
	for _, f := range m.files {
		names = append(names, f.Name)
	}
	enc := func(v any) string { b, _ := json.Marshal(v); return string(b) } // lists of strings always encode
	me := identity.From(ctx)
	var id, queued int64
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO patch_mails (patch_port_id, kind, recipients, copies, subject, body, attachments, outcome, sent_by, sent_at) VALUES (?,?,?,?,?,?,?,'sending',?,?) RETURNING id`,
			m.port.ID, m.kind, enc(m.draft.To), enc(m.draft.Copy), m.draft.Subject, m.draft.Text, enc(names), me.Username, patchStamp()).Scan(&id); err != nil {
			return err
		}
		var err error
		if queued, err = a.post().Add(ctx, tx, outbox.Mail{Kind: "patch", To: m.draft.To, Alone: m.draft.Copy, Subject: m.draft.Subject, Text: m.draft.Text, Files: m.files, Member: *m.port.MemberID, PatchMail: id, By: postMe(ctx)}); err != nil {
			return err
		}
		return audit(ctx, tx, "mail", "patch_port", m.port.ID, *m.port.MemberID, patchLabel(m.port), nil, map[string]any{"mail": m.kind, "to": m.draft.To})
	})
	if errors.Is(err, mail.ErrNotConfigured) {
		return &httpx.Error{Status: 503, Code: "mail_off", Message: "Mail is not set up on this server"}
	}
	if err != nil {
		return err
	}
	boxes, err := a.post().Deliver(ctx, queued, patchMailWait)
	if err != nil {
		return err
	}
	out := struct {
		ID      int64    `json:"id"`
		Outcome string   `json:"outcome"`
		Refused []string `json:"refused"`
	}{ID: id, Refused: []string{}}
	arrived, reason := false, ""
	for _, b := range boxes {
		if b.Status == "failed" {
			out.Refused = append(out.Refused, b.Address)
			reason = cmp.Or(reason, b.Error)
		} else if !b.Alone {
			arrived = true // or still on its way
		}
	}
	if !arrived {
		return &httpx.Error{Status: 502, Code: "mail_failed", Message: "The mail could not be sent", Details: reason}
	}
	if err := a.DB.QueryRowContext(ctx, `SELECT outcome FROM patch_mails WHERE id = ?`, id).Scan(&out.Outcome); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}
