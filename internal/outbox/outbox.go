// Package outbox keeps mail in the database until the mail server has taken
// it. A mail is stored in the transaction of the change it is about, so there
// is never one without the other, and it survives restarts and outages.
//
// Mail to one address leaves in the order it was written. Mail with a one-time
// link may pass ordinary mail that is stuck, because somebody is waiting for
// it, and any mail may pass one that the server keeps putting off.
package outbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/mail"
)

type Queue struct {
	DB     *sql.DB
	Box    *crypt.Box
	Sender mail.Sender
	Now    func() time.Time // time.Now when nil
}

// The kinds of one-time link. Each names the table that says whether the link
// still works.
const (
	Password   = "password"   // password_resets
	Invitation = "invitation" // invitations
	Address    = "address"    // email_changes
)

type Link struct{ Kind, Digest string }

// Mail is one message to one or more people. To and Cc are named in the
// header; each of Alone gets the message as if it were written to them only.
type Mail struct {
	Kind          string
	To, Cc, Alone []string
	ReplyTo       string // the person who wrote it, when that was not the platform
	Subject, Text string
	Files         []mail.Attachment
	Links         []Link        // one-time links in the text, which nobody may read here
	Life          time.Duration // pointless after this long; zero means it is tried for two days
	Member        int64
	PatchMail     int64 // the record that follows the outcome, if any
	Peering       int64 // the same for a peering request
	By            int64
}

const (
	patience = 48 * time.Hour      // how long ordinary mail is tried
	lease    = 10 * time.Minute    // longer than any delivery can take, together with noting how it went
	keepText = 14 * 24 * time.Hour // failed mail can be sent again for this long
)

// pauses grow with the number of attempts. The last one repeats.
var pauses = []time.Duration{2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// shortPause is the longest pause for mail with a one-time link and while the
// mail server is away: it should leave soon after the server is back. Mail that
// is put off for longer than this no longer holds up later mail.
const shortPause = 30 * time.Minute

var ErrNoAddress = errors.New("the account has no mail address")

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now().UTC()
	}
	return time.Now().UTC()
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func place(messageID string) string { return "outbox:" + messageID + ":body" }

func null(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

// Add stores a mail. It returns mail.ErrNotConfigured, and stores nothing,
// while no mail server is set up: old news must not go out on the day one is.
func (q *Queue) Add(ctx context.Context, tx *sql.Tx, m Mail) (int64, error) {
	if err := mail.Ready(ctx, tx, q.Sender); err != nil {
		return 0, err
	}
	now := q.now()
	type mailbox struct {
		address string
		alone   bool
	}
	var boxes []mailbox
	for i, list := range [][]string{m.To, m.Cc, m.Alone} {
		for _, a := range list {
			if a != "" && !slices.ContainsFunc(boxes, func(b mailbox) bool { return strings.EqualFold(b.address, a) }) {
				boxes = append(boxes, mailbox{a, i == 2})
			}
		}
	}
	if len(boxes) == 0 {
		return 0, ErrNoAddress
	}
	list := func(l []string) string { b, _ := json.Marshal(append([]string{}, l...)); return string(b) }
	id := rand.Text()
	var expires any
	giveUp := now.Add(patience)
	if m.Life > 0 {
		giveUp = now.Add(m.Life)
		expires = stamp(giveUp)
	}
	var key int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO outbox_mails (message_id, kind, to_list, cc_list, reply_to, subject, body_enc, secret, member_id, patch_mail_id, peering_id, created_by, author, created_at, expires_at) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,coalesce((SELECT coalesce(nullif(name,''), username) FROM users WHERE id = ?12),''),?13,?14) RETURNING id`,
		id, m.Kind, list(m.To), list(m.Cc), m.ReplyTo, m.Subject, q.Box.Seal(place(id), m.Text), len(m.Links) > 0, null(m.Member), null(m.PatchMail), null(m.Peering), null(m.By), stamp(now), expires).Scan(&key); err != nil {
		return 0, err
	}
	for _, l := range m.Links {
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbox_links (mail_id, kind, digest) VALUES (?,?,?)`, key, l.Kind, l.Digest); err != nil {
			return 0, err
		}
	}
	for i, f := range m.Files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbox_files (mail_id, position, name, type, data) VALUES (?,?,?,?,?)`, key, i, f.Name, f.Type, append([]byte{}, f.Data...)); err != nil {
			return 0, err
		}
	}
	for _, b := range boxes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbox_recipients (mail_id, address, alone, next_attempt_at, give_up_at) VALUES (?,?,?,?,?)`, key, b.address, b.alone, stamp(now), stamp(giveUp)); err != nil {
			return 0, err
		}
	}
	return key, nil
}

// claimed is one mailbox a worker has taken on.
type claimed struct {
	id, mail        int64
	address, giveUp string
	alone, secret   bool
	attempts        int
	expires         sql.NullString
}

// claim takes the next mail that may leave now, or returns nil. address limits
// it to one mailbox and last to mail up to that row; force ignores the pause
// after a failed attempt, except for older mail that holds up nothing.
//
// Times further ahead than any lease or pause can reach come from a clock that
// ran ahead and has been set right since. They count as over.
func (q *Queue) claim(ctx context.Context, address string, last int64, force bool) (*claimed, error) {
	now := q.now()
	c := &claimed{}
	err := q.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT r.id, r.mail_id, r.address, r.alone, r.attempts + 1, r.give_up_at, m.secret, m.expires_at FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id
			WHERE r.status IN ('waiting','sending') AND CASE r.status WHEN 'sending' THEN r.lease_until NOT BETWEEN ?1 AND ?6 ELSE r.next_attempt_at <= ?1 OR r.next_attempt_at > ?7 OR ?2 AND (r.id = ?4 OR r.next_attempt_at <= ?5) END
			AND (?3 = '' OR r.address = ?3) AND (?4 = 0 OR r.id <= ?4)
			AND NOT EXISTS (SELECT 1 FROM outbox_recipients e JOIN outbox_mails em ON em.id = e.mail_id WHERE e.address = r.address AND e.id < r.id AND (e.status = 'sending' OR e.status = 'waiting' AND e.next_attempt_at <= ?5) AND em.secret >= m.secret)
			ORDER BY m.secret DESC, r.id LIMIT 1`, stamp(now), force, address, last, stamp(now.Add(shortPause)), stamp(now.Add(2*lease)), stamp(now.Add(pauses[len(pauses)-1]+time.Hour))).
			Scan(&c.id, &c.mail, &c.address, &c.alone, &c.attempts, &c.giveUp, &c.secret, &c.expires); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET status = 'sending', attempts = ?, lease_until = ? WHERE id = ?`, c.attempts, stamp(now.Add(lease)), c.id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

type result int

const (
	over    result = iota // sent, failed or pointless
	putOff                // this message has to wait
	trouble               // the mail server cannot be used at all
)

// deliver makes one attempt and records how it went.
func (q *Queue) deliver(ctx context.Context, c *claimed) (result, error) {
	m, status, reason, err := q.load(ctx, c)
	if status != "" {
		return over, q.finish(ctx, c, status, reason, "", time.Time{})
	}
	if err == nil {
		err = q.Sender.Send(ctx, m)
	} else {
		err = &mail.Refusal{Err: err} // one mail that cannot be read must not stop the rest
	}
	now := q.now()
	var no *mail.Refusal
	switch {
	case err == nil:
		return over, q.finish(ctx, c, "sent", "", "", time.Time{})
	case ctx.Err() != nil:
		// The server is shutting down. Whether the message got through is
		// unknown; the next attempt carries the same Message-ID.
		return trouble, q.finish(ctx, c, "waiting", "", "", now)
	case errors.As(err, &no) && no.Permanent:
		return over, q.finish(ctx, c, "failed", "refused", answer(err, m), time.Time{})
	}
	out := trouble
	if no != nil {
		out = putOff
	}
	pause := pauses[min(c.attempts, len(pauses))-1]
	if c.secret || out == trouble && !errors.Is(err, mail.ErrUnsure) { // each further attempt may be one more copy
		pause = min(pause, shortPause)
	}
	next := now.Add(pause)
	if !c.expires.Valid && stamp(next) > c.giveUp {
		return out, q.finish(ctx, c, "failed", "gave_up", answer(err, m), time.Time{})
	}
	return out, q.finish(ctx, c, "waiting", "", answer(err, m), next)
}

var tokenLike = regexp.MustCompile(`[A-Za-z0-9_-]{12,}`)

// answer is what the mail server said. Some servers quote what they object to,
// so one-time links in the text are taken out, and the password in front of an
// object for a routing registry: the answer is shown and logged.
func answer(err error, m mail.Message) string {
	tokens, said := "", err.Error()
	if first, _, _ := strings.Cut(m.Text, "\n"); strings.HasPrefix(first, "password:") {
		if password := strings.TrimSpace(first[len("password:"):]); password != "" {
			said = strings.ReplaceAll(said, password, "…")
		}
	}
	for _, word := range strings.Fields(m.Text) {
		if _, token, ok := strings.Cut(word, "#"); ok && strings.Contains(word, "://") {
			tokens += strings.ToLower(token) + " "
		}
	}
	return tokenLike.ReplaceAllStringFunc(said, func(s string) string {
		if strings.Contains(tokens, strings.ToLower(s)) {
			return "…"
		}
		return s
	})
}

// load reads the message, or says why it must not be sent any more.
func (q *Queue) load(ctx context.Context, c *claimed) (m mail.Message, status, reason string, err error) {
	now := stamp(q.now())
	if c.expires.Valid && c.expires.String <= now {
		if c.secret {
			return m, "failed", "expired", nil // somebody still waits for it
		}
		return m, "cancelled", "expired", nil
	}
	var to, cc, created string
	var sealed sql.NullString
	var alive bool
	if err := q.DB.QueryRowContext(ctx, `SELECT message_id, to_list, cc_list, reply_to, subject, body_enc, created_at, kind = 'registry', CASE WHEN kind = 'peering' THEN peering_id IS NOT NULL ELSE secret = 0 OR EXISTS (SELECT 1 FROM outbox_links l WHERE l.mail_id = m.id AND CASE l.kind
			WHEN 'password' THEN EXISTS (SELECT 1 FROM password_resets WHERE digest = l.digest AND expires_at > ?2)
			WHEN 'invitation' THEN EXISTS (SELECT 1 FROM invitations WHERE digest = l.digest AND expires_at > ?2)
			ELSE EXISTS (SELECT 1 FROM email_changes WHERE digest = l.digest AND expires_at > ?2) END) END FROM outbox_mails m WHERE id = ?1`, c.mail, now).
		Scan(&m.ID, &to, &cc, &m.ReplyTo, &m.Subject, &sealed, &created, &m.Plain, &alive); err != nil {
		return m, "", "", err
	}
	if !alive || !sealed.Valid {
		return m, "cancelled", "void", nil
	}
	if m.Text, err = q.Box.Open(place(m.ID), sealed.String); err != nil {
		return m, "failed", "unreadable", nil // the secret key was changed
	}
	if err := errors.Join(json.Unmarshal([]byte(to), &m.To), json.Unmarshal([]byte(cc), &m.Cc)); err != nil {
		return m, "", "", err
	}
	if m.Date, err = time.Parse(time.RFC3339, created); err != nil {
		return m, "", "", err
	}
	if m.Only = c.address; c.alone {
		m.To, m.Cc = []string{c.address}, nil
	}
	rs, err := q.DB.QueryContext(ctx, `SELECT name, type, data FROM outbox_files WHERE mail_id = ? ORDER BY position`, c.mail)
	if err != nil {
		return m, "", "", err
	}
	defer rs.Close()
	for rs.Next() {
		var f mail.Attachment
		if err := rs.Scan(&f.Name, &f.Type, &f.Data); err != nil {
			return m, "", "", err
		}
		m.Attachments = append(m.Attachments, f)
	}
	return m, "", "", rs.Err()
}

// finish stores the outcome, also when the caller has been told to stop. A
// zero next means there is no further attempt. It waits out a busy database for
// as long as nobody else can take the mail over: a mail that left and is not
// known to have left would leave again.
func (q *Queue) finish(ctx context.Context, c *claimed, status, reason, text string, next time.Time) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	for {
		err := q.note(ctx, c, status, reason, text, next)
		if busy := (interface{ Busy() bool })(nil); !errors.As(err, &busy) || !busy.Busy() || ctx.Err() != nil {
			return err
		}
	}
}

func (q *Queue) note(ctx context.Context, c *claimed, status, reason, text string, next time.Time) error {
	now := stamp(q.now())
	due, finished := any(now), any(now)
	if !next.IsZero() {
		due, finished = stamp(next), nil
	}
	return q.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET status = ?, reason = ?, error = ?, next_attempt_at = ?, finished_at = ?, lease_until = NULL WHERE id = ? AND status = 'sending' AND attempts = ?`,
			status, reason, clip(text), due, finished, c.id, c.attempts)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("mail %d was taken over by another worker", c.id)
		}
		return settle(ctx, tx, c.mail)
	})
}

func clip(s string) string {
	s = strings.ToValidUTF8(s, "?")
	if r := []rune(s); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return s
}

// settle removes the text once nobody can need it any more, and carries the
// outcome over to the record of a cross-connect mail or a peering request.
func settle(ctx context.Context, tx *sql.Tx, id int64) error {
	const done = `NOT EXISTS (SELECT 1 FROM outbox_recipients WHERE mail_id = ?1 AND (status IN ('waiting','sending') OR status = 'failed' AND reason <> 'expired'))`
	const outcome = `(SELECT CASE WHEN sum(status IN ('waiting','sending')) > 0 THEN 'sending' WHEN sum(alone = 0 AND status <> 'sent') > 0 THEN 'failed' WHEN sum(status <> 'sent') > 0 THEN 'copy_failed' ELSE 'sent' END FROM outbox_recipients WHERE mail_id = ?1)`
	for _, s := range []string{
		`UPDATE outbox_mails SET body_enc = NULL WHERE id = ?1 AND ` + done,
		`DELETE FROM outbox_files WHERE mail_id = ?1 AND ` + done,
		`UPDATE patch_mails SET outcome = ` + outcome + ` WHERE id = (SELECT patch_mail_id FROM outbox_mails WHERE id = ?1)`,
		`UPDATE peering_history SET outcome = ` + outcome + ` WHERE id = (SELECT peering_id FROM outbox_mails WHERE id = ?1)`,
		`UPDATE registry_sends SET result = CASE ` + outcome + ` WHEN 'sent' THEN 'accepted' WHEN 'sending' THEN 'waiting' ELSE 'failed' END, answer = (SELECT error FROM outbox_recipients WHERE mail_id = ?1 ORDER BY id LIMIT 1) WHERE mail_id = ?1`,
	} {
		if _, err := tx.ExecContext(ctx, s, id); err != nil {
			return err
		}
	}
	return nil
}

func (q *Queue) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := q.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Resume takes back what the last run of the program was sending when it
// ended. Call it once at the start, before anything is sent: a mail with a
// link should not wait for the lease of a worker that is gone.
func (q *Queue) Resume(ctx context.Context) error {
	return q.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET lease_until = ? WHERE status = 'sending'`, stamp(q.now().Add(-time.Second)))
		return err
	})
}

// Summary counts what a run did.
type Summary struct{ Sent, Failed, Waiting int }

// ServerDown says that the mail server cannot be used at all, in its own words
// or those of the network.
type ServerDown string

func (e ServerDown) Error() string { return string(e) }

// Run delivers everything that is due. It stops at the first sign that the
// mail server itself is the problem and returns the server's words.
func (q *Queue) Run(ctx context.Context) (s Summary, err error) {
	for ctx.Err() == nil {
		if end, ok := ctx.Deadline(); ok && time.Until(end) < lease {
			return s, nil // a delivery that is cut off might be repeated; the next run goes on
		}
		c, err := q.claim(ctx, "", 0, false)
		if err != nil || c == nil {
			return s, err
		}
		how, err := q.deliver(ctx, c)
		if err != nil {
			return s, err
		}
		var status, text string
		if err := q.DB.QueryRowContext(ctx, `SELECT status, error FROM outbox_recipients WHERE id = ?`, c.id).Scan(&status, &text); err != nil {
			return s, err
		}
		switch status {
		case "sent":
			s.Sent++
		case "failed":
			s.Failed++
		case "waiting":
			s.Waiting++
		}
		if how == trouble {
			return s, ServerDown(text)
		}
	}
	return s, ctx.Err()
}

// slots keeps a burst of requests from opening hundreds of connections to the
// mail server.
var slots = make(chan struct{}, 4)

func inBackground(fn func(context.Context) error) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 2*lease)
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return // the scheduled run takes over
		}
		if err := fn(ctx); err != nil {
			slog.Warn("mail waits for another attempt", "err", err)
		}
	}()
	return done
}

// Soon delivers what is due without making anybody wait. Call it after the
// transaction that added mail.
func (q *Queue) Soon() {
	inBackground(func(ctx context.Context) error {
		_, err := q.Run(ctx)
		return err
	})
}

// push tries one mail now, together with older mail to the same people that
// has to leave first.
func (q *Queue) push(ctx context.Context, id int64) error {
	boxes, err := q.Outcome(ctx, id)
	if err != nil {
		return err
	}
	for _, b := range boxes {
		how := over
		for how == over {
			c, err := q.claim(ctx, b.Address, b.ID, true)
			if err != nil {
				return err
			}
			if c == nil {
				break
			}
			if how, err = q.deliver(ctx, c); err != nil {
				return err
			}
			if c.id == b.ID {
				break
			}
		}
		if how == trouble {
			return nil // recorded with the mail; the other mailboxes would fare no better
		}
	}
	// Mail that was added behind ours found the line busy.
	_, err = q.Run(ctx)
	return err
}

// Box is the state of a mail for one mailbox.
type Box struct {
	ID      int64
	Address string
	Alone   bool
	Status  string
	Reason  string
	Error   string
}

func (q *Queue) Outcome(ctx context.Context, id int64) ([]Box, error) {
	rs, err := q.DB.QueryContext(ctx, `SELECT id, address, alone, status, reason, error FROM outbox_recipients WHERE mail_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Box
	for rs.Next() {
		var b Box
		if err := rs.Scan(&b.ID, &b.Address, &b.Alone, &b.Status, &b.Reason, &b.Error); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rs.Err()
}

// Deliver tries a mail at once and waits for the outcome, but no longer than
// wait. An attempt that takes longer goes on by itself.
func (q *Queue) Deliver(ctx context.Context, id int64, wait time.Duration) ([]Box, error) {
	done := inBackground(func(ctx context.Context) error { return q.push(ctx, id) })
	end := time.Now().Add(wait)
	select {
	case <-done:
	case <-time.After(wait):
	case <-ctx.Done():
	}
	for {
		boxes, err := q.Outcome(context.WithoutCancel(ctx), id)
		if err != nil || ctx.Err() != nil || time.Now().After(end) || !slices.ContainsFunc(boxes, func(b Box) bool { return b.Status == "sending" }) {
			return boxes, err
		}
		time.Sleep(100 * time.Millisecond) // another worker was faster
	}
}

// Errors of the actions below.
var (
	ErrUnknown = errors.New("no such mail")
	ErrBusy    = errors.New("the mail is being sent right now")
	ErrOver    = errors.New("the mail was sent or cancelled already")
	ErrGone    = errors.New("the text is no longer stored")
)

func recipient(ctx context.Context, tx *sql.Tx, id int64) (mailID int64, status string, usable bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT r.mail_id, r.status, m.body_enc IS NOT NULL FROM outbox_recipients r JOIN outbox_mails m ON m.id = r.mail_id WHERE r.id = ?`, id).Scan(&mailID, &status, &usable)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return mailID, status, usable, err
}

// Retry puts a failed mail back in line and returns the id of the mail. One
// that still waits only needs Deliver.
func (q *Queue) Retry(ctx context.Context, tx *sql.Tx, id int64) (int64, error) {
	mailID, status, usable, err := recipient(ctx, tx, id)
	switch {
	case err != nil:
		return 0, err
	case status == "waiting" || status == "sending":
		return mailID, nil
	case status != "failed":
		return 0, ErrOver
	}
	now := q.now()
	res, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET status = 'waiting', reason = '', attempts = 0, next_attempt_at = ?1, give_up_at = ?2, finished_at = NULL
		WHERE id = ?3 AND ?4 AND NOT EXISTS (SELECT 1 FROM outbox_mails m WHERE m.id = mail_id AND m.expires_at <= ?1)`, stamp(now), stamp(now.Add(patience)), id, usable)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrGone
	}
	return mailID, settle(ctx, tx, mailID)
}

// Cancel gives up a waiting mail, or files away a failed one.
func (q *Queue) Cancel(ctx context.Context, tx *sql.Tx, id int64) error {
	mailID, status, _, err := recipient(ctx, tx, id)
	switch {
	case err != nil:
		return err
	case status == "sending":
		return ErrBusy
	case status != "waiting" && status != "failed":
		return ErrOver
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET status = 'cancelled', reason = 'by_hand', finished_at = ? WHERE id = ?`, stamp(q.now()), id); err != nil {
		return err
	}
	return settle(ctx, tx, mailID)
}

// Void gives up what is left of a mail because a newer one takes its place.
func (q *Queue) Void(ctx context.Context, tx *sql.Tx, mailID int64) error {
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM outbox_recipients WHERE mail_id = ? AND status = 'sending')`, mailID).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrBusy
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbox_recipients SET status = 'cancelled', reason = 'void', finished_at = ? WHERE mail_id = ? AND status IN ('waiting','failed')`, stamp(q.now()), mailID); err != nil {
		return err
	}
	return settle(ctx, tx, mailID)
}

// Prune removes the text of mail that failed long ago or whose link has ended,
// and the record of mail that was finished before the given time.
func (q *Queue) Prune(ctx context.Context, before time.Time) (int64, error) {
	now := q.now()
	const idle = `NOT EXISTS (SELECT 1 FROM outbox_recipients r WHERE r.mail_id = outbox_mails.id AND r.status IN ('waiting','sending'))`
	var removed int64
	return removed, q.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE outbox_mails SET body_enc = NULL WHERE body_enc IS NOT NULL AND `+idle+` AND (expires_at <= ?1 OR NOT EXISTS (SELECT 1 FROM outbox_recipients r WHERE r.mail_id = outbox_mails.id AND r.finished_at > ?2))`,
			stamp(now), stamp(now.Add(-keepText))); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbox_files WHERE mail_id IN (SELECT id FROM outbox_mails WHERE body_enc IS NULL)`); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM outbox_mails WHERE created_at < ? AND `+idle, stamp(before))
		if err != nil {
			return err
		}
		removed, err = res.RowsAffected()
		return err
	})
}

// Text opens a stored text for people who may read it. Mail with links is not
// for anybody's eyes, so ask for that before.
func (q *Queue) Text(messageID, sealed string) (string, error) {
	return q.Box.Open(place(messageID), sealed)
}
