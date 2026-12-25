package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/registry"
	"peerloom/internal/settings"
)

// QueuedMail is one message to one mailbox. The text is never part of a list,
// and of a mail with a one-time link it is not shown at all: whoever reads
// such a link can use it.
type QueuedMail struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Recipient   string `json:"recipient"`
	Copy        bool   `json:"copy"`
	Subject     string `json:"subject"`
	State       string `json:"state"` // waiting, sending, sent, failed or cancelled
	Reason      string `json:"reason"`
	Error       string `json:"error"` // the mail server's own words
	Attempts    int    `json:"attempts"`
	Secret      bool   `json:"secret"`
	MemberID    int64  `json:"memberId"`
	Member      string `json:"member"`
	CreatedBy   string `json:"createdBy"`
	CreatedAt   string `json:"createdAt"`
	NextAttempt string `json:"nextAttemptAt"`
	FinishedAt  string `json:"finishedAt"`
	ExpiresAt   string `json:"expiresAt"`
	CanRetry    bool   `json:"canRetry"`
	CanCancel   bool   `json:"canCancel"`
}

type QueuedMailDetail struct {
	QueuedMail
	To    []string          `json:"to"`
	Cc    []string          `json:"cc"`
	Text  *string           `json:"text"` // null when it is secret or removed
	Files []PatchAttachment `json:"files"`
}

// ?1 is the time.
const postSelect = `SELECT r.id, m.kind, r.address, r.alone, m.subject, r.status, r.reason, r.error, r.attempts, m.secret, coalesce(m.member_id,0), coalesce(c.display_name,''), coalesce(nullif(u.name,''), u.username, m.author), m.created_at,
	CASE r.status WHEN 'waiting' THEN r.next_attempt_at ELSE '' END, coalesce(r.finished_at,''), coalesce(m.expires_at,''), r.status = 'waiting' OR r.status = 'failed' AND m.body_enc IS NOT NULL AND coalesce(m.expires_at > ?1, 1), r.status IN ('waiting','failed')`

const postFrom = ` FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id LEFT JOIN members c ON c.id = m.member_id LEFT JOIN users u ON u.id = m.created_by WHERE ?1 <> '' `

func (m *QueuedMail) scan(row interface{ Scan(...any) error }, more ...any) error {
	return row.Scan(append([]any{&m.ID, &m.Kind, &m.Recipient, &m.Copy, &m.Subject, &m.State, &m.Reason, &m.Error, &m.Attempts, &m.Secret, &m.MemberID, &m.Member, &m.CreatedBy, &m.CreatedAt, &m.NextAttempt, &m.FinishedAt, &m.ExpiresAt, &m.CanRetry, &m.CanCancel}, more...)...)
}

func (a *API) postRoutes(operator chi.Router) {
	handle(operator, "GET", "/mail-queue", a.postList)
	handle(operator, "POST", "/mail-queue/retry", a.postRetryAll)
	handle(operator, "GET", "/mail-queue/{id}", a.postShow)
	handle(operator, "POST", "/mail-queue/{id}/retry", a.postRetry)
	handle(operator, "POST", "/mail-queue/{id}/cancel", a.postCancel)
	handle(operator, "GET", "/members/{id}/welcome-mail", a.postWelcomeDraft)
	handle(operator, "POST", "/members/{id}/welcome-mail/preview", a.postWelcomePreview)
	handle(operator, "POST", "/members/{id}/welcome-mail", a.postWelcomeSend)
	handle(operator, "GET", "/members/{id}/watch", a.postWatching)
	handle(operator, "PUT", "/members/{id}/watch", peopleSelf(a.postWatchMember))
	handle(operator, "PUT", "/member-notes/{id}/watch", peopleSelf(a.postWatchNote))
	handle(operator, "GET", "/account/notices", a.postNotices)
	handle(operator, "PUT", "/account/notices", peopleSelf(a.postSaveNotices))
}

func (a *API) postStates(ctx context.Context) (map[string]int, error) {
	out := map[string]int{"waiting": 0, "sent": 0, "failed": 0, "cancelled": 0}
	rs, err := a.DB.QueryContext(ctx, `SELECT CASE status WHEN 'sending' THEN 'waiting' ELSE status END, count(*) FROM outbox_recipients GROUP BY 1`)
	_, err = collect(rs, err, func(rs *sql.Rows, _ *int) error {
		var state string
		var n int
		err := rs.Scan(&state, &n)
		out[state] = n
		return err
	})
	return out, err
}

func (a *API) postList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := parseList(r, map[string]string{"newest": "-julianday(m.created_at)", "created": "m.created_at", "recipient": "r.address"}, "newest")
	args := []any{peopleStamp(a.peopleNow()), r.URL.Query().Get("state"), q.Search}
	const where = postFrom + `AND CASE ?2 WHEN '' THEN 1 WHEN 'waiting' THEN r.status IN ('waiting','sending') ELSE r.status = ?2 END
		AND (r.address LIKE ?3 ESCAPE '\' OR m.subject LIKE ?3 ESCAPE '\' OR c.display_name LIKE ?3 ESCAPE '\')`
	out := struct {
		Page[QueuedMail]
		States     map[string]int `json:"states"`
		Configured bool           `json:"configured"`
	}{Configured: mail.Ready(ctx, a.DB, a.Mail) == nil}
	var err error
	if out.States, err = a.postStates(ctx); err != nil {
		return err
	}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, args...).Scan(&out.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, postSelect+where+` ORDER BY `+q.Order+`, r.id DESC LIMIT ?4 OFFSET ?5`, append(args, q.Limit, q.Offset)...)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, m *QueuedMail) error { return m.scan(rs) }); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) postGet(ctx context.Context, id int64) (out QueuedMailDetail, err error) {
	var mailID int64
	var messageID, to, cc string
	var sealed sql.NullString
	err = out.scan(a.DB.QueryRowContext(ctx, postSelect+`, m.id, m.message_id, m.to_list, m.cc_list, m.body_enc`+postFrom+`AND r.id = ?2`, peopleStamp(a.peopleNow()), id), &mailID, &messageID, &to, &cc, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return out, httpx.NotFound("Mail")
	}
	if err != nil {
		return out, err
	}
	if err := errors.Join(json.Unmarshal([]byte(to), &out.To), json.Unmarshal([]byte(cc), &out.Cc)); err != nil {
		return out, err
	}
	if !out.Secret && sealed.Valid {
		if text, err := a.post().Text(messageID, sealed.String); err == nil {
			if out.Kind == "registry" {
				text = registry.HidePassword(text)
			}
			out.Text = &text
		}
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT name, type, length(data) FROM outbox_files WHERE mail_id = ? ORDER BY position`, mailID)
	out.Files, err = collect(rs, err, func(rs *sql.Rows, f *PatchAttachment) error { return rs.Scan(&f.Name, &f.Type, &f.Size) })
	return out, err
}

func (a *API) postShow(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	out, err := a.postGet(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func postError(err error) error {
	switch {
	case errors.Is(err, outbox.ErrUnknown):
		return httpx.NotFound("Mail")
	case errors.Is(err, outbox.ErrBusy):
		return &httpx.Error{Status: 409, Code: "mail_sending", Message: "The mail is being sent right now"}
	case errors.Is(err, outbox.ErrOver):
		return &httpx.Error{Status: 409, Code: "mail_over", Message: "The mail was sent or cancelled already"}
	case errors.Is(err, outbox.ErrGone):
		return &httpx.Error{Status: 409, Code: "mail_gone", Message: "The text is no longer stored, or its link has ended"}
	}
	return err
}

// postAudit logs an action on one mail. The address is on the page anyway.
func postAudit(ctx context.Context, tx *sql.Tx, action string, id int64) error {
	var member int64
	var summary string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(m.member_id,0), m.subject || ' → ' || r.address FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id WHERE r.id = ?`, id).Scan(&member, &summary); err != nil {
		return err
	}
	return audit(ctx, tx, action, "mail", id, member, summary, nil, nil)
}

func (a *API) postRetry(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if err := mail.Ready(ctx, a.DB, a.Mail); err != nil {
		return peopleMailError(err)
	}
	var mailID int64
	if err := a.tx(ctx, func(tx *sql.Tx) (err error) {
		if mailID, err = a.post().Retry(ctx, tx, id); err != nil {
			return postError(err)
		}
		return postAudit(ctx, tx, "retry", id)
	}); err != nil {
		return err
	}
	if _, err := a.post().Deliver(ctx, mailID, peopleWait); err != nil {
		return err
	}
	return a.postShow(w, r)
}

func (a *API) postCancel(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := a.post().Cancel(ctx, tx, id); err != nil {
			return postError(err)
		}
		return postAudit(ctx, tx, "cancel", id)
	}); err != nil {
		return err
	}
	return a.postShow(w, r)
}

// postRetryAll is for the time after an outage. It does not wait: there may be
// a lot to send.
func (a *API) postRetryAll(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := mail.Ready(ctx, a.DB, a.Mail); err != nil {
		return peopleMailError(err)
	}
	retried := 0
	err := a.tx(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id FROM outbox_recipients WHERE status = 'failed' ORDER BY id`)
		ids, err := collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := a.post().Retry(ctx, tx, id); errors.Is(err, outbox.ErrGone) {
				continue
			} else if err != nil {
				return err
			}
			retried++
		}
		if retried == 0 {
			return nil
		}
		return audit(ctx, tx, "retry", "mail", 0, 0, fmt.Sprintf("%d failed", retried), nil, nil)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, map[string]int{"retried": retried})
}

// PostResume goes on with what a restart cut off. Call it before anything else
// runs.
func (a *API) PostResume(ctx context.Context) error {
	err := a.post().Resume(ctx)
	if err == nil {
		a.post().Soon()
	}
	return err
}

// PostJobs keeps the outbox moving. New mail does not wait for it; this is for
// further attempts and for what a crash left behind.
func (a *API) PostJobs() []jobs.Job {
	return []jobs.Job{{Name: "mail-queue", When: jobs.Every(2 * time.Minute), Timeout: 20 * time.Minute, Run: func(ctx context.Context) (string, error) {
		var keep struct{ MailDays int }
		if err := settings.Read(ctx, a.DB, "retention", &keep); err != nil {
			return "", err
		}
		if _, err := a.post().Prune(ctx, a.peopleNow().AddDate(0, 0, -keep.MailDays)); err != nil {
			return "", err
		}
		if err := mail.Ready(ctx, a.DB, a.Mail); errors.Is(err, mail.ErrNotConfigured) {
			return jobs.Say("mail_off"), nil
		}
		s, err := a.post().Run(ctx)
		if down := outbox.ServerDown(""); errors.As(err, &down) {
			err = jobs.Fail("mail_server_down", err, string(down))
		}
		return jobs.Say("mail_sent", "sent", s.Sent, "failed", s.Failed, "waiting", s.Waiting), err
	}}}
}

// postLanguage is what most operators read, for mail to shared addresses.
func postLanguage(ctx context.Context, q peopleQuerier) (lang string, err error) {
	err = q.QueryRowContext(ctx, `SELECT CASE WHEN 2 * coalesce(sum(json_extract(u.prefs, '$.language') = 'zh'), 0) > count(*) THEN 'zh' ELSE 'en' END FROM users u WHERE u.disabled = 0
		AND EXISTS (SELECT 1 FROM memberships WHERE user_id = u.id AND role = 'operator')`).Scan(&lang)
	return lang, err
}

// postSettings are the kinds of message that can be switched off, and who gets
// them. An empty list means every operator.
type postSettings struct {
	Welcome, Notes, Switches, Irr, Billing, Macs      bool
	WelcomeCopy, NotesTo, AlertsTo, BillingTo, MacsTo []string
}

func (a *API) postSettings(ctx context.Context, q settings.Queryer) (s postSettings, err error) {
	return s, settings.Read(ctx, q, "notify", &s)
}

type postReader struct {
	id              int64 // 0 for an address from the settings
	email, language string
}

// postStaff lists who gets a message for staff: the given addresses, or else
// all operators.
func postStaff(ctx context.Context, tx *sql.Tx, to []string) ([]postReader, error) {
	if len(to) > 0 {
		lang, err := postLanguage(ctx, tx)
		out := []postReader{}
		for _, a := range to {
			out = append(out, postReader{0, a, lang})
		}
		return out, err
	}
	// People may share an address. One copy is enough.
	rs, err := tx.QueryContext(ctx, `SELECT min(u.id), u.email, `+peopleReads("u")+` FROM users u WHERE u.disabled = 0 AND u.email <> ''
		AND EXISTS (SELECT 1 FROM memberships WHERE user_id = u.id AND role = 'operator') GROUP BY lower(u.email) ORDER BY 1`)
	return collect(rs, err, func(rs *sql.Rows, p *postReader) error { return rs.Scan(&p.id, &p.email, &p.language) })
}

// postMe is the person at the keyboard, also when they act as somebody else.
func postMe(ctx context.Context) int64 {
	p := identity.From(ctx)
	if p == nil {
		return 0
	}
	if p.ActorID != 0 {
		return p.ActorID
	}
	return p.UserID
}
