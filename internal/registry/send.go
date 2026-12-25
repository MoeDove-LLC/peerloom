package registry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

type Service struct {
	DB   *sql.DB
	Box  *crypt.Box
	Post *outbox.Queue
	// HTTP is how the RIPE database is reached. Empty means over the network;
	// tests put a server of their own here.
	HTTP http.RoundTripper
	Now  func() time.Time // time.Now when nil
}

// Trouble is a failure with a code for the interface and the words of whoever
// caused it.
type Trouble struct{ Code, Detail string }

func (e *Trouble) Error() string { return strings.TrimSpace(e.Code + ": " + e.Detail) }

// Known is what this program says about each trouble on a command line.
var Known = map[string]string{
	"registry_off":         "the RIPE database is not switched on under Settings, Registry objects",
	"registry_no_key":      "no key for this database is entered under Settings, Registry objects",
	"registry_no_address":  "no mail address of a registry is entered under Settings, Registry objects",
	"registry_by_mail":     "what a registry has cannot be read when it is reached by mail",
	"registry_moved":       "the object has changed or was sent since it was shown",
	"registry_busy":        "the object is being sent right now",
	"registry_unreachable": "the registry could not be reached",
	"registry_unreadable":  "the registry gave an answer that cannot be read",
	"mail_off":             "no mail server is set up",
}

// Settings is the "registry" section of the settings.
type Settings struct {
	Ripe    bool   `json:"ripe"` // whether this server may talk to the RIPE database
	MailTo  string `json:"mailTo"`
	ReplyTo string `json:"replyTo"`
}

// Sent is one attempt to change the registry.
type Sent struct {
	ID           int64  `json:"id"`
	At           string `json:"at"`
	Way          string `json:"way"` // person, job or shell
	By           string `json:"by"`
	Result       string `json:"result"` // accepted, waiting, missing, refused or failed
	Answer       string `json:"answer"`
	Entries      int    `json:"entries"`
	MailID       int64  `json:"mailId"` // while the mail is in the list of outgoing mail
	body, target string
}

// State is an object with everything the page about it needs.
type State struct {
	Object   Object
	Text     Text
	Sends    []Sent // for any target, latest first
	Accepted *Sent  // the last one that the present target took
	Changes  []Line // from there to the text; empty without one
	Changed  bool   // or never accepted at all
	Hold     string // why it does not go out by itself: first, missing, empty or shrunk
	Off      string // why it cannot go out at all, as a code of Known
}

// Hash names what somebody has seen: the object, its text and the last attempt.
// Nobody sends anything else, and a page from before it was sent sends nothing.
func (v State) Hash() string {
	last := int64(0)
	if len(v.Sends) > 0 {
		last = v.Sends[0].ID
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%d %d\n%s", v.Object.Version, last, v.Text))
	return hex.EncodeToString(sum[:12])
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// target is where an object goes. What another registry took says nothing about
// this one, and neither does the same text under another name.
func (o Object) target() string { return o.Channel + " " + o.Source + " " + o.Type + " " + o.Name }

const kept = 20 // attempts for each object, besides the last one that was accepted

// Look reads one consistent state of an object.
func (s *Service) Look(ctx context.Context, id int64) (State, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return State{}, err
	}
	defer tx.Rollback()
	o, err := Get(ctx, tx, id)
	if err != nil {
		return State{}, err
	}
	return s.look(ctx, tx, o)
}

func (s *Service) look(ctx context.Context, q Querier, o Object) (v State, err error) {
	v.Object, v.Sends = o, []Sent{}
	if v.Text, err = Build(ctx, q, o); err != nil {
		return v, err
	}
	rs, err := q.QueryContext(ctx, `SELECT r.id, r.at, r.way, coalesce(nullif(u.name,''), u.username, r.user_name), r.result, r.answer, r.entries, coalesce(r.mail_id,0), r.body, r.target
		FROM registry_sends r LEFT JOIN users u ON u.id = r.user_id WHERE r.object_id = ? ORDER BY r.id DESC`, o.ID)
	if err != nil {
		return v, err
	}
	defer rs.Close()
	var last *Sent
	for rs.Next() {
		var x Sent
		if err := rs.Scan(&x.ID, &x.At, &x.Way, &x.By, &x.Result, &x.Answer, &x.Entries, &x.MailID, &x.body, &x.target); err != nil {
			return v, err
		}
		v.Sends = append(v.Sends, x)
		if x.target != o.target() {
			continue
		}
		if last == nil {
			last = &x
		}
		if v.Accepted == nil && x.Result == "accepted" {
			v.Accepted = &x
		}
	}
	if err := rs.Err(); err != nil {
		return v, err
	}
	if v.Changed = v.Accepted == nil; !v.Changed {
		v.Changes = Diff(split(v.Accepted.body), v.Text.Lines)
		v.Changed = Changed(v.Changes) || last.Result == "missing" ||
			last.Result == "failed" && last.body != v.Accepted.body // nobody knows which of the two the registry has
	}
	switch before := v.Accepted; {
	case last != nil && last.Result == "missing":
		v.Hold = "missing"
	case o.Members != "none" && v.Text.Entries == 0:
		v.Hold = "empty"
	case before == nil:
		v.Hold = "first" // somebody has to have looked at it once
	case shrunk(before.Entries, v.Text.Entries):
		v.Hold = "shrunk"
	}
	v.Off, err = s.off(ctx, q, o)
	return v, err
}

// shrunk says that more members are gone since the last time than leave an
// exchange in a day: two or more, and over a quarter. Something is wrong with
// the records then, or somebody should at least look.
func shrunk(before, now int) bool { return before-now >= 2 && (before-now)*4 > before }

// off says what has to be set up before the object can go out.
func (s *Service) off(ctx context.Context, q settings.Queryer, o Object) (string, error) {
	var set Settings
	if err := settings.Read(ctx, q, "registry", &set); err != nil {
		return "", err
	}
	if o.Channel == "mail" {
		if set.MailTo == "" {
			return "registry_no_address", nil
		}
		if s.Post == nil {
			return "", nil // of a command that only looks
		}
		err := mail.Ready(ctx, q, s.Post.Sender)
		if errors.Is(err, mail.ErrNotConfigured) {
			return "mail_off", nil
		}
		return "", err
	}
	if !set.Ripe {
		return "registry_off", nil
	}
	key, err := settings.OpenSecret(ctx, q, s.Box, ripeKeys[o.Channel])
	if err == nil && key == "" {
		return "registry_no_key", nil
	}
	return "", err
}

var ripeKeys = map[string]string{"ripe": "registry.ripeKey", "ripe-test": "registry.ripeTestKey"}

// Compare asks the RIPE database what it has now, and says what the text would
// change there.
func (s *Service) Compare(ctx context.Context, v State) (Theirs, []Line, error) {
	if err := readable(v.Object, v.Off); err != nil {
		return Theirs{}, nil, err
	}
	t, err := s.Fetch(ctx, v.Object)
	if err != nil {
		return t, nil, err
	}
	return t, t.against(v.Text), nil
}

// Existing asks the RIPE database for an object that has no record here yet.
func (s *Service) Existing(ctx context.Context, o Object) (Theirs, error) {
	off, err := s.off(ctx, s.DB, o)
	if err != nil {
		return Theirs{}, err
	}
	if err := readable(o, off); err != nil {
		return Theirs{}, err
	}
	return s.Fetch(ctx, o)
}

func readable(o Object, off string) error {
	if o.Channel == "mail" {
		return &Trouble{Code: "registry_by_mail"}
	}
	if off == "registry_off" {
		return &Trouble{Code: off}
	}
	return nil
}

// Order is what somebody wants to be sent.
type Order struct {
	Way    string
	User   int64
	Create bool   // the registry does not have the object yet
	Seen   string // the Hash of what somebody has looked at
	// Log runs in the transaction that stores the attempt. Its context outlives
	// the page that asked.
	Log func(context.Context, *sql.Tx, Sent) error
	// Wait is how long to wait for the mail server.
	Wait time.Duration
}

// turn is longer than the registry or the mail server is waited for.
const turn = 2 * time.Minute

// claim keeps an object from being on its way twice, whether two people send it
// or a person, the job and a command. After a crash the claim runs out.
func (s *Service) claim(ctx context.Context, id int64) (done func(), err error) {
	now, end := s.now().Format(time.RFC3339), s.now().Add(turn).Format(time.RFC3339)
	res, err := s.DB.ExecContext(ctx, `UPDATE registry_objects SET busy_until = ?3 WHERE id = ?1 AND (busy_until IS NULL OR busy_until NOT BETWEEN ?2 AND ?3)`, id, now, end)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if _, gone := Get(ctx, s.DB, id); gone != nil {
			return nil, gone
		}
		return nil, cmp.Or(err, error(&Trouble{Code: "registry_busy"}))
	}
	return func() {
		s.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE registry_objects SET busy_until = NULL WHERE id = ?`, id)
	}, nil
}

// Send lets the text go out as it is now. What came of it is in the result and
// not an error; an error means that nothing was tried.
func (s *Service) Send(ctx context.Context, id int64, by Order) (Sent, error) {
	done, err := s.claim(ctx, id)
	if err != nil {
		return Sent{}, err
	}
	defer done()
	v, err := s.Look(ctx, id)
	if err != nil {
		return Sent{}, err
	}
	if v.Off != "" {
		return Sent{}, &Trouble{Code: v.Off}
	}
	if by.Seen != "" && by.Seen != v.Hash() {
		return Sent{}, &Trouble{Code: "registry_moved"}
	}
	return s.send(ctx, v, by)
}

// send needs a claim on the object.
func (s *Service) send(ctx context.Context, v State, by Order) (Sent, error) {
	if v.Object.Channel == "mail" {
		return s.sendMail(ctx, v, by)
	}
	out := Sent{Way: by.Way, Entries: v.Text.Entries, At: s.now().Format(time.RFC3339), body: v.Text.String()}
	key, err := settings.OpenSecret(ctx, s.DB, s.Box, ripeKeys[v.Object.Channel])
	if err != nil {
		return out, err
	}
	var body ripeBody
	object := ripeObject{}
	object.Source.ID, object.Attributes.Attribute = v.Object.Source, attributes(v.Text.Lines)
	body.Objects.Object = []ripeObject{object}
	method := http.MethodPut
	if by.Create {
		method = http.MethodPost
	}
	// From here on the registry may have taken it, so what comes of it has to be on
	// record even if the page that asked is closed.
	ctx = context.WithoutCancel(ctx)
	status, raw, err := s.ripe(ctx, method, v.Object, key, body)
	if err != nil {
		out.Result, out.Answer = "failed", err.Error()
	} else if out.Result, out.Answer = verdict(status, raw); by.Create && out.Result == "missing" {
		out.Result = "refused"
	}
	out.Answer = strings.ReplaceAll(out.Answer, basic(key), "…") // should anybody on the way quote it
	return out, s.tx(ctx, func(tx *sql.Tx) error { return s.store(ctx, tx, v.Object, &out, by, nil) })
}

func (s *Service) sendMail(ctx context.Context, v State, by Order) (Sent, error) {
	out := Sent{Way: by.Way, Entries: v.Text.Entries, At: s.now().Format(time.RFC3339), Result: "waiting", body: v.Text.String()}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var set Settings
		if err := settings.Read(ctx, tx, "registry", &set); err != nil {
			return err
		}
		password, err := settings.OpenSecret(ctx, tx, s.Box, "registry.password")
		if err != nil {
			return err
		}
		text := out.body
		if err := s.withdraw(ctx, tx, v.Object.ID); err != nil {
			return err
		}
		if password != "" { // directly in front of the object, or it is taken for another one
			text = attributeLine("password", password) + "\n" + text
		}
		m := outbox.Mail{Kind: "registry", To: []string{set.MailTo}, ReplyTo: set.ReplyTo, Subject: "Changes to " + v.Object.Name + " via Peerloom", Text: text, By: by.User}
		if out.MailID, err = s.Post.Add(ctx, tx, m); err != nil {
			return err
		}
		return s.store(ctx, tx, v.Object, &out, by, out.MailID)
	})
	if err != nil {
		return out, err
	}
	if _, err := s.Post.Deliver(ctx, out.MailID, by.Wait); err != nil {
		return out, err
	}
	// The outbox has noted how it went, see settle there.
	return out, s.DB.QueryRowContext(context.WithoutCancel(ctx), `SELECT result, answer FROM registry_sends WHERE id = ?`, out.ID).Scan(&out.Result, &out.Answer)
}

// withdraw takes back mail about an object that has not left yet or that failed.
// Tried again later, it would put an older text in the place of a newer one.
func (s *Service) withdraw(ctx context.Context, tx *sql.Tx, id int64) error {
	mails, err := numbers(ctx, tx, `SELECT mail_id FROM registry_sends WHERE object_id = ? AND mail_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	for _, m := range mails {
		if err := s.Post.Void(ctx, tx, m); errors.Is(err, outbox.ErrBusy) {
			return &Trouble{Code: "registry_busy"}
		} else if err != nil {
			return err
		}
	}
	return nil
}

// Forget deletes an object here, with mail about it that has not left yet. In the
// registry it stays.
func (s *Service) Forget(ctx context.Context, tx *sql.Tx, id int64) error {
	if err := s.withdraw(ctx, tx, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM registry_objects WHERE id = ? AND (busy_until IS NULL OR busy_until <= ?)`, id, s.now().Format(time.RFC3339))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &Trouble{Code: "registry_busy"}
	}
	return nil
}

func (s *Service) store(ctx context.Context, tx *sql.Tx, o Object, x *Sent, by Order, mailID any) error {
	var user any
	if by.User != 0 {
		user = by.User
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO registry_sends (object_id, target, at, way, user_id, result, answer, body, entries, mail_id) VALUES (?,?,?,?,?,?,?,?,?,?) RETURNING id`,
		o.ID, o.target(), x.At, x.Way, user, x.Result, x.Answer, x.body, x.Entries, mailID).Scan(&x.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM registry_sends WHERE object_id = ?1 AND id NOT IN (SELECT id FROM registry_sends WHERE object_id = ?1 ORDER BY id DESC LIMIT ?2)
		AND id NOT IN (SELECT max(id) FROM registry_sends WHERE object_id = ?1 AND result = 'accepted' GROUP BY target)`, o.ID, kept); err != nil {
		return err
	}
	if by.Log == nil {
		return nil
	}
	return by.Log(ctx, tx, *x)
}

func (s *Service) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// HidePassword is for the list of outgoing mail, which operators read.
func HidePassword(text string) string {
	if first, rest, ok := strings.Cut(text, "\n"); ok && strings.HasPrefix(first, "password:") {
		return attributeLine("password", "•••") + "\n" + rest
	}
	return text
}

// Daily is what a run of the job did.
type Daily struct {
	Sent, Unchanged int
	Off             int      // changed, but the way to the registry is not set up
	Held, Failed    []string // names of objects
}

// RunDaily sends the objects that go out by themselves and have changed.
func (s *Service) RunDaily(ctx context.Context) (d Daily, err error) {
	ids, err := numbers(ctx, s.DB, `SELECT id FROM registry_objects WHERE automatic = 1 ORDER BY id`)
	if err != nil {
		return d, err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return d, err
		}
		err := s.daily(ctx, id, &d)
		if t := (*Trouble)(nil); errors.As(err, &t) || errors.Is(err, sql.ErrNoRows) {
			continue // somebody sends or deletes it right now
		}
		if err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Service) daily(ctx context.Context, id int64, d *Daily) error {
	done, err := s.claim(ctx, id)
	if err != nil {
		return err
	}
	defer done()
	v, err := s.Look(ctx, id)
	if err != nil {
		return err
	}
	waiting := len(v.Sends) > 0 && v.Sends[0].Result == "waiting" // the mail goes out as soon as it can
	switch {
	case waiting || !v.Changed:
		d.Unchanged++
		return nil
	case v.Off != "":
		d.Off++
		return nil
	case v.Hold != "":
		d.Held = append(d.Held, v.Object.Name)
		return nil
	}
	x, err := s.send(ctx, v, Order{Way: "job", Wait: time.Minute})
	if err != nil {
		return fmt.Errorf("%s: %w", v.Object.Name, err)
	}
	if x.Result == "accepted" || x.Result == "waiting" {
		d.Sent++
	} else {
		d.Failed = append(d.Failed, v.Object.Name)
	}
	return nil
}
