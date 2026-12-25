package outbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/mail"
)

// A server without a clock of its own starts in the wrong year now and then.
// Mail that was written then must not wait for that year to come.
func TestClockRanAhead(t *testing.T) {
	f := newFixture(t)
	right := f.clock
	f.clock = right.AddDate(1, 0, 0)
	early := f.add(Mail{To: []string{"a@example.net"}, Subject: "early"})
	f.fail = refuse(later)
	refused := f.add(Mail{To: []string{"b@example.net"}, Subject: "refused"})
	f.exec(`UPDATE outbox_recipients SET status = 'sending', attempts = 1, lease_until = ? WHERE mail_id = ?`, stamp(f.clock.Add(lease)), early)
	f.run()
	f.clock, f.fail = right, nil
	f.add(Mail{To: []string{"a@example.net"}, Subject: "next"})
	if f.run(); !slices.Equal(f.subjects(), []string{"early", "refused", "next"}) {
		t.Errorf("sent %v; early %s, refused %s", f.subjects(), f.state(early), f.state(refused))
	}
}

// When the server was away, everything leaves soon after it is back, however
// long that took.
func TestSoonAfterAnOutage(t *testing.T) {
	f := newFixture(t)
	f.fail = refuse(down)
	f.add(Mail{To: []string{"a@example.net"}, Subject: "one"})
	f.add(Mail{To: []string{"b@example.net"}, Subject: "two"})
	for end := f.clock.Add(11 * time.Hour); f.clock.Before(end); f.clock = f.clock.Add(2 * time.Minute) {
		f.run()
	}
	f.fail = nil
	back := f.clock
	for len(f.sent) < 2 && f.clock.Before(back.Add(24*time.Hour)) {
		f.run()
		f.clock = f.clock.Add(2 * time.Minute)
	}
	if took := f.clock.Sub(back); took > time.Hour {
		t.Errorf("the mail server was back for %s before all mail had left", took)
	}
}

// One message that the server keeps putting off must not keep all later mail
// from the same mailbox for two days.
func TestStuckMailLetsOthersPass(t *testing.T) {
	f := newFixture(t)
	f.fail = func(m mail.Message) error {
		if m.Subject == "huge" {
			return later
		}
		return nil
	}
	huge := f.add(Mail{To: []string{"noc@example.net"}, Subject: "huge"})
	f.run()
	f.add(Mail{To: []string{"noc@example.net"}, Subject: "alert"})
	if f.run(); len(f.sent) != 0 {
		t.Error("a short wait keeps the order")
	}
	start := f.clock
	for len(f.sent) == 0 && f.clock.Before(start.Add(72*time.Hour)) {
		f.clock = f.clock.Add(2 * time.Minute)
		f.run()
	}
	if took := f.clock.Sub(start); took > 2*time.Hour {
		t.Errorf("the next mail waited %s", took)
	}
	if got := f.state(huge); got != "waiting:+" {
		t.Errorf("the other one is still tried: %s", got)
	}
}

// After a change of the secret key old texts are lost for good. That is no
// reason to hold back new mail, and trying again changes nothing.
func TestTextOfAnotherKey(t *testing.T) {
	f := newFixture(t)
	old := f.add(Mail{To: []string{"a@example.net"}, Subject: "old"})
	other, _ := crypt.NewBox(bytes.Repeat([]byte{8}, 32))
	f.Box = other
	f.add(Mail{To: []string{"a@example.net"}, Subject: "new"})
	if f.run(); !slices.Equal(f.subjects(), []string{"new"}) || f.state(old) != "failed:unreadable+" {
		t.Errorf("sent %v; old %s", f.subjects(), f.state(old))
	}
}

// Some filters quote what they object to.
func TestRefusalQuotesTheLink(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO password_resets (digest, user_id, created_at, expires_at) VALUES ('d', 1, '2026-03-01T12:00:00Z', '2026-03-09T12:00:00Z')`)
	const link = "https://ix.example.net/password/reset#Zm9vYmFyYmF6cXV4Zm9vYmFyYmF6cXV4Zm9vYmFyYmF"
	for _, quoted := range []string{link, "Zm9vYmFyYmF6cXV4Zm9vYmFyYmF6cXV4Zm9vYmFyYmF", strings.ToLower(link)} {
		f.fail = refuse(&mail.Refusal{Permanent: true, Err: errors.New("554 5.7.1 blocked: contains <" + quoted + "> which is listed")})
		id := f.add(Mail{To: []string{"a@example.net"}, Subject: "link", Text: "Open this:\n" + link + "\nbye", Links: []Link{{Password, "d"}}, Life: time.Hour})
		_, err := f.Run(t.Context())
		got := f.scalar(`SELECT error FROM outbox_recipients WHERE mail_id = ?`, id)
		if strings.Contains(strings.ToLower(got), "zm9vymfy") || !strings.Contains(got, "554 5.7.1 blocked") || !strings.Contains(got, "which is listed") {
			t.Errorf("stored: %q %v", got, err)
		}
	}
}

// A restart in the middle of a delivery: the next start goes on at once.
func TestResume(t *testing.T) {
	f := newFixture(t)
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "cut off"})
	if c, err := f.claim(t.Context(), "", 0, false); err != nil || c == nil {
		t.Fatal(c, err)
	}
	if err := f.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.run(); f.state(id) != "sent:" {
		t.Error(f.state(id))
	}
}

// What is cut off after the message left would leave again. So a run that is
// about to end begins nothing new.
func TestRunEndsInTime(t *testing.T) {
	f := newFixture(t)
	f.add(Mail{To: []string{"a@example.net"}, Subject: "s"})
	ctx, cancel := context.WithTimeout(t.Context(), lease-time.Minute)
	defer cancel()
	if s, err := f.Run(ctx); err != nil || s.Sent != 0 {
		t.Errorf("%+v %v", s, err)
	}
}

// The mail has left; a database that is busy for a while must not make it
// leave once more.
func TestBusyDatabaseAfterSending(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	f.fail = func(mail.Message) error {
		tx, err := f.DB.BeginTx(context.Background(), nil)
		if err != nil {
			t.Error(err)
			return nil
		}
		go func() { <-release; tx.Rollback() }()
		time.AfterFunc(12*time.Second, func() { close(release) })
		return nil
	}
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "once"})
	_, err := f.Run(t.Context())
	f.fail = nil
	<-release
	f.clock = f.clock.Add(lease + time.Minute)
	f.run()
	if len(f.sent) != 1 || f.state(id) != "sent:" {
		t.Errorf("sent %d times, state %s, %v", len(f.sent), f.state(id), err)
	}
}

// Another worker may already be sending the mail somebody waits for. The
// answer is still what became of it, not "queued".
func TestDeliverWaitsForAnotherWorker(t *testing.T) {
	f := newFixture(t)
	began, once := make(chan struct{}), sync.Once{}
	f.fail = func(mail.Message) error {
		once.Do(func() { close(began) })
		time.Sleep(700 * time.Millisecond)
		return nil
	}
	id := f.add(Mail{To: []string{"a@example.net"}, Subject: "s"})
	go f.Run(context.Background())
	<-began
	boxes, err := f.Deliver(t.Context(), id, 10*time.Second)
	if err != nil || len(boxes) != 1 || boxes[0].Status != "sent" {
		t.Errorf("%+v %v", boxes, err)
	}
	// But nobody waits longer than they said.
	f.exec(`UPDATE outbox_recipients SET status = 'sending', lease_until = ?`, stamp(f.clock.Add(lease)))
	start := time.Now()
	if boxes, _ := f.Deliver(t.Context(), id, 300*time.Millisecond); boxes[0].Status != "sending" || time.Since(start) > 3*time.Second {
		t.Errorf("%+v after %s", boxes, time.Since(start))
	} // Also when it is their own attempt that takes long.
	f.fail = func(mail.Message) error { time.Sleep(4 * time.Second); return nil }
	id = f.add(Mail{To: []string{"b@example.net"}, Subject: "slow"})
	start = time.Now()
	if boxes, _ := f.Deliver(t.Context(), id, 300*time.Millisecond); boxes[0].Status != "sending" || time.Since(start) > 3*time.Second {
		t.Errorf("%+v after %s", boxes, time.Since(start))
	}
	for f.state(id) != "sent:" && time.Since(start) < 20*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
}

// A mail server that takes messages without ever confirming them may deliver
// each attempt. Nobody should find a hundred copies.
func TestFewCopiesWhenUnconfirmed(t *testing.T) {
	f := newFixture(t)
	tries := 0
	f.fail = func(mail.Message) error { tries++; return fmt.Errorf("%w: silence", mail.ErrUnsure) }
	f.add(Mail{To: []string{"a@example.net"}, Subject: "s"})
	for end := f.clock.Add(50 * time.Hour); f.clock.Before(end); f.clock = f.clock.Add(2 * time.Minute) {
		f.run()
	}
	if tries < 5 || tries > 12 {
		t.Errorf("%d attempts in two days", tries)
	}
}
