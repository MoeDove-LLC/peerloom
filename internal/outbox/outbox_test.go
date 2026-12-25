package outbox

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/mail"
)

type fixture struct {
	*Queue
	t     *testing.T
	clock time.Time
	mu    sync.Mutex
	sent  []mail.Message
	tries []string // subjects, in the order of the attempts
	fail  func(mail.Message) error
}

func (f *fixture) Send(_ context.Context, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries = append(f.tries, m.Subject)
	if f.fail != nil {
		if err := f.fail(m); err != nil {
			return err
		}
	}
	f.sent = append(f.sent, m)
	return nil
}

func newFixture(t *testing.T) *fixture {
	t.Parallel()
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{7}, 32))
	f := &fixture{t: t, clock: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	f.Queue = &Queue{DB: d, Box: box, Sender: f, Now: func() time.Time { return f.clock }}
	f.exec(`INSERT INTO users (id, username, email) VALUES (1, 'u', 'u@example.net')`)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.DB.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) scalar(q string, args ...any) string {
	f.t.Helper()
	var v sql.NullString
	if err := f.DB.QueryRow(q, args...).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v.String
}

func (f *fixture) add(m Mail) (id int64) {
	f.t.Helper()
	if m.Kind == "" {
		m.Kind = "test"
	}
	if m.Text == "" {
		m.Text = "text of " + m.Subject
	}
	if err := f.tx(f.t.Context(), func(tx *sql.Tx) (err error) { id, err = f.Add(f.t.Context(), tx, m); return err }); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) run() Summary {
	f.t.Helper()
	s, _ := f.Run(f.t.Context())
	return s
}

func (f *fixture) state(id int64) string {
	f.t.Helper()
	return f.scalar(`SELECT group_concat(status || ':' || reason || CASE WHEN (SELECT body_enc IS NULL FROM outbox_mails WHERE id = mail_id) THEN '' ELSE '+' END, ' ') FROM (SELECT * FROM outbox_recipients WHERE mail_id = ? ORDER BY id)`, id)
}

func (f *fixture) subjects() (out []string) {
	for _, m := range f.sent {
		out = append(out, m.Subject)
	}
	return out
}

var (
	down   = errors.New("connect: no route to host")
	later  = &mail.Refusal{Err: errors.New("451 try again later")}
	never  = &mail.Refusal{Permanent: true, Err: errors.New("550 no such user")}
	refuse = func(err error) func(mail.Message) error { return func(mail.Message) error { return err } }
)

func TestDelivery(t *testing.T) {
	f := newFixture(t)
	id := f.add(Mail{To: []string{"a@example.net", "A@example.net", "b@example.net"}, Cc: []string{"c@example.net"}, Alone: []string{"d@example.net", "b@example.net"}, Subject: "hello", Text: "body one", Files: []mail.Attachment{{Name: "x.pdf", Type: "application/pdf", Data: []byte("pdf")}}})
	if strings.Contains(f.scalar(`SELECT body_enc FROM outbox_mails`), "body one") {
		t.Error("the text is stored in clear")
	}
	if s := f.run(); s.Sent != 4 {
		t.Fatalf("%+v %s", s, f.state(id))
	}
	for i, want := range []string{"a@example.net", "b@example.net", "c@example.net", "d@example.net"} {
		m := f.sent[i]
		if m.Only != want || m.Text != "body one" || len(m.Attachments) != 1 || m.ID != f.sent[0].ID || !m.Date.Equal(f.clock) {
			t.Errorf("message %d: %+v", i, m)
		}
		if alone := len(m.To) == 1 && len(m.Cc) == 0; alone != (want == "d@example.net") {
			t.Errorf("%s sees %v %v", want, m.To, m.Cc)
		}
	}
	if got := f.state(id); got != "sent: sent: sent: sent:" {
		t.Error(got)
	}
	if n := f.scalar(`SELECT count(*) FROM outbox_files`); n != "0" {
		t.Error("files outlived the delivery")
	}
	if s := f.run(); s != (Summary{}) || len(f.sent) != 4 {
		t.Errorf("sent again: %+v", s)
	}
}

func TestNothingWithoutServerOrAddress(t *testing.T) {
	f := newFixture(t)
	for want, q := range map[error]*Queue{mail.ErrNotConfigured: {DB: f.DB, Box: f.Box}, ErrNoAddress: f.Queue} {
		err := f.tx(t.Context(), func(tx *sql.Tx) error {
			_, err := q.Add(t.Context(), tx, Mail{Kind: "x", To: []string{""}, Subject: "s", Text: "t"})
			return err
		})
		if !errors.Is(err, want) {
			t.Errorf("got %v want %v", err, want)
		}
	}
	// A change that is undone takes its mail along.
	_ = f.tx(t.Context(), func(tx *sql.Tx) error {
		if _, err := f.Add(t.Context(), tx, Mail{Kind: "x", To: []string{"a@example.net"}, Subject: "s", Text: "t"}); err != nil {
			t.Error(err)
		}
		return errors.New("no")
	})
	if n := f.scalar(`SELECT count(*) FROM outbox_mails`); n != "0" {
		t.Errorf("%s mails stored", n)
	}
}

func TestRetries(t *testing.T) {
	f := newFixture(t)
	f.fail = refuse(later)
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "slow"})
	start := f.clock
	var gaps []time.Duration
	last := start
	for f.clock.Before(start.Add(4 * 24 * time.Hour)) {
		if n := len(f.tries); f.run() != (Summary{}) && len(f.tries) > n {
			gaps, last = append(gaps, f.clock.Sub(last)), f.clock
		}
		f.clock = f.clock.Add(time.Minute)
	}
	want := []time.Duration{0, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 12 * time.Hour, 12 * time.Hour}
	if !slices.Equal(gaps, want) {
		t.Errorf("pauses: %v", gaps)
	}
	if got := f.state(id); got != "failed:gave_up+" || !strings.Contains(f.scalar(`SELECT error FROM outbox_recipients`), "451") {
		t.Errorf("%s", got)
	}
	// Sent again by hand it starts over, with the text it had.
	f.fail = nil
	row := f.boxOf(id)
	if err := f.tx(t.Context(), func(tx *sql.Tx) error { _, err := f.Retry(t.Context(), tx, row); return err }); err != nil {
		t.Fatal(err)
	}
	if f.run(); f.state(id) != "sent:" || f.sent[0].Text != "text of slow" {
		t.Error(f.state(id))
	}
	if err := f.tx(t.Context(), func(tx *sql.Tx) error { _, err := f.Retry(t.Context(), tx, row); return err }); !errors.Is(err, ErrOver) {
		t.Errorf("sent mail retried: %v", err)
	}
}

func (f *fixture) boxOf(id int64) int64 {
	f.t.Helper()
	b, err := f.Outcome(f.t.Context(), id)
	if err != nil || len(b) == 0 {
		f.t.Fatal(b, err)
	}
	return b[0].ID
}

func TestPermanentFailureTouchesOneMailbox(t *testing.T) {
	f := newFixture(t)
	f.fail = func(m mail.Message) error {
		if m.Only == "gone@example.net" {
			return never
		}
		return nil
	}
	id := f.add(Mail{To: []string{"gone@example.net", "a@example.net"}, Subject: "one"})
	f.add(Mail{To: []string{"gone@example.net"}, Subject: "two"})
	f.run()
	if got := f.state(id); got != "failed:refused+ sent:+" {
		t.Error(got)
	}
	if len(f.tries) != 3 {
		t.Errorf("a refused message must not hold up the next one or be repeated: %v", f.tries)
	}
	f.clock = f.clock.Add(24 * time.Hour)
	if f.run(); len(f.tries) != 3 {
		t.Errorf("tried again: %v", f.tries)
	}
	// Filed away by hand it leaves nothing behind.
	if err := f.tx(t.Context(), func(tx *sql.Tx) error { return f.Cancel(t.Context(), tx, f.boxOf(id)) }); err != nil {
		t.Fatal(err)
	}
	if got := f.state(id); got != "cancelled:by_hand sent:" {
		t.Error(got)
	}
}

// An unreachable server says nothing about a message, so one attempt per run
// is enough and the others keep their place.
func TestServerDown(t *testing.T) {
	f := newFixture(t)
	f.fail = refuse(down)
	for _, s := range []string{"1", "2", "3"} {
		f.add(Mail{To: []string{s + "@example.net"}, Subject: s})
	}
	if _, err := f.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "no route") || len(f.tries) != 1 {
		t.Errorf("%v %v", f.tries, err)
	}
	f.fail = nil
	f.clock = f.clock.Add(3 * time.Minute)
	if f.run(); len(f.sent) != 3 {
		t.Errorf("sent %v", f.subjects())
	}
}

func TestOrder(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO password_resets (digest, user_id, created_at, expires_at) VALUES ('d1', 1, '2026-03-01T12:00:00Z', '2026-03-09T12:00:00Z'), ('d2', 1, '2026-03-01T12:00:00Z', '2026-03-09T12:00:00Z')`)
	link := func(d string) []Link { return []Link{{Password, d}} }
	f.fail = refuse(later)
	f.add(Mail{To: []string{"a@example.net"}, Subject: "first"})
	f.run()
	f.add(Mail{To: []string{"A@example.net"}, Subject: "second"})
	f.add(Mail{To: []string{"b@example.net"}, Subject: "other"})
	if f.run(); !slices.Equal(f.tries, []string{"first", "other"}) {
		t.Errorf("second must wait for first: %v", f.tries)
	}
	f.fail = nil
	f.add(Mail{To: []string{"a@example.net"}, Subject: "link one", Links: link("d1"), Life: 3 * time.Hour})
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "link two", Links: link("d2"), Life: 3 * time.Hour})
	if err := f.push(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := f.subjects(); !slices.Equal(got, []string{"link one", "link two"}) {
		t.Errorf("somebody waits for a link: %v", got)
	}
	// Newer mail takes older mail along instead of overtaking it.
	id = f.add(Mail{To: []string{"a@example.net"}, Subject: "third"})
	if err := f.push(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := f.subjects(); !slices.Equal(got[2:], []string{"first", "second", "third"}) {
		t.Errorf("order: %v", got)
	}
}

func TestLinksEndInTheQueue(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO password_resets (digest, user_id, created_at, expires_at) VALUES ('live', 1, '2026-03-01T12:00:00Z', '2026-03-09T12:00:00Z')`)
	f.fail = refuse(down)
	late := f.add(Mail{To: []string{"a@example.net"}, Subject: "late", Links: []Link{{Password, "live"}}, Life: 3 * time.Hour})
	stale := f.add(Mail{To: []string{"c@example.net"}, Subject: "stale", Life: time.Hour})
	f.run()
	f.clock = f.clock.Add(2 * time.Hour)
	f.run()
	f.clock = f.clock.Add(2 * time.Hour)
	f.fail = nil
	if f.run(); len(f.sent) != 0 || f.state(late) != "failed:expired" || f.state(stale) != "cancelled:expired" {
		t.Errorf("late %s, stale %s, sent %v", f.state(late), f.state(stale), f.subjects())
	}
	if err := f.tx(t.Context(), func(tx *sql.Tx) error { _, err := f.Retry(t.Context(), tx, f.boxOf(late)); return err }); !errors.Is(err, ErrGone) {
		t.Errorf("an old link was sent again: %v", err)
	}
	// Replaced or used in the meantime.
	void := f.add(Mail{To: []string{"b@example.net"}, Subject: "void", Links: []Link{{Password, "live"}, {Invitation, "gone"}}, Life: 3 * time.Hour})
	f.exec(`DELETE FROM password_resets`)
	if f.run(); len(f.sent) != 0 || f.state(void) != "cancelled:void" {
		t.Errorf("void %s", f.state(void))
	}
}

// After a crash the row is still marked as being sent. It is taken up again
// with the same Message-ID and date, so that a repeat can be recognised.
func TestCrash(t *testing.T) {
	f := newFixture(t)
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "once"})
	c, err := f.claim(t.Context(), "", 0, false)
	if err != nil || c == nil {
		t.Fatal(c, err)
	}
	m, _, _, err := f.load(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if f.run(); len(f.tries) != 0 {
		t.Fatal("another worker took a mail that is being sent")
	}
	if err := f.tx(t.Context(), func(tx *sql.Tx) error { return f.Cancel(t.Context(), tx, f.boxOf(id)) }); !errors.Is(err, ErrBusy) {
		t.Errorf("cancelled while being sent: %v", err)
	}
	f.clock = f.clock.Add(lease + time.Minute)
	if f.run(); len(f.sent) != 1 || f.sent[0].ID != m.ID || !f.sent[0].Date.Equal(m.Date) {
		t.Fatalf("after the crash: %+v", f.sent)
	}
	// The first worker comes back to life and must not undo that.
	if err := f.finish(t.Context(), c, "waiting", "", "", f.clock); err == nil || f.state(id) != "sent:" {
		t.Errorf("%v %s", err, f.state(id))
	}
}

func TestParallelWorkersSendOnce(t *testing.T) {
	f := newFixture(t)
	for range 20 {
		f.add(Mail{To: []string{"a@example.net", "b@example.net"}, Subject: "s"})
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { f.Run(t.Context()) })
	}
	wg.Wait()
	f.run()
	if len(f.sent) != 40 || f.scalar(`SELECT count(*) FROM outbox_recipients WHERE status <> 'sent'`) != "0" {
		t.Errorf("sent %d", len(f.sent))
	}
}

func TestStopWhileSending(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.fail = func(mail.Message) error { cancel(); return errors.New("interrupted") }
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "s"})
	f.Run(ctx)
	f.fail = nil
	if got := f.state(id); got != "waiting:+" {
		t.Fatal(got)
	}
	if f.run(); f.state(id) != "sent:" {
		t.Error("not tried again right away")
	}
}

func TestUnreadableMailDoesNotBlock(t *testing.T) {
	f := newFixture(t)
	bad := f.add(Mail{To: []string{"a@example.net"}, Subject: "bad"})
	f.exec(`UPDATE outbox_mails SET body_enc = 'v1:nonsense'`)
	f.add(Mail{To: []string{"b@example.net"}, Subject: "good"})
	if f.run(); !slices.Equal(f.subjects(), []string{"good"}) || f.state(bad) != "failed:unreadable+" {
		t.Errorf("%v %s", f.subjects(), f.state(bad))
	}
}

func TestPrune(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO password_resets (digest, user_id, created_at, expires_at) VALUES ('d', 1, '2026-03-01T12:00:00Z', '2026-06-09T12:00:00Z')`)
	f.fail = refuse(never)
	failed := f.add(Mail{To: []string{"a@example.net"}, Subject: "failed", Files: []mail.Attachment{{Name: "x", Data: []byte("x")}}})
	link := f.add(Mail{To: []string{"b@example.net"}, Subject: "link", Links: []Link{{Password, "d"}}, Life: time.Hour})
	f.run()
	prune := func(age time.Duration) {
		if _, err := f.Prune(t.Context(), f.clock.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if prune(90 * 24 * time.Hour); f.state(failed) != "failed:refused+" || f.state(link) != "failed:refused+" {
		t.Errorf("too early: %s %s", f.state(failed), f.state(link))
	}
	f.clock = f.clock.Add(2 * time.Hour)
	if prune(90 * 24 * time.Hour); f.state(failed) != "failed:refused+" || f.state(link) != "failed:refused" {
		t.Errorf("a link that ended must go: %s %s", f.state(failed), f.state(link))
	}
	f.clock = f.clock.Add(15 * 24 * time.Hour)
	if prune(90 * 24 * time.Hour); f.state(failed) != "failed:refused" || f.scalar(`SELECT count(*) FROM outbox_files`) != "0" {
		t.Errorf("text kept too long: %s", f.state(failed))
	}
	waiting := f.add(Mail{To: []string{"c@example.net"}, Subject: "waiting"})
	f.clock = f.clock.Add(100 * 24 * time.Hour)
	if prune(90 * 24 * time.Hour); f.scalar(`SELECT count(*) FROM outbox_mails`) != "1" || f.state(waiting) != "waiting:+" {
		t.Error("only finished mail may be forgotten")
	}
}
