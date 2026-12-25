package identity

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/httpx"
	"peerloom/internal/totp"
)

type fixture struct {
	*Service
	clock time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	h, _ := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.MinCost)
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'IX','ix','IX','internal'),(2,'Net','net','Net','full'),(3,'Else','else','Else','full');
		INSERT INTO users (id,username,email,password_hash,default_member_id) VALUES (1,'Ada','a@example.net',?,1),(2,'solo','s@example.net',?,NULL);
		INSERT INTO memberships (user_id,member_id,role) VALUES (1,1,'operator'),(1,2,'viewer')`, string(h), string(h)); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{1}, 32))
	f := &fixture{clock: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	f.Service = &Service{DB: d, Box: box, Now: func() time.Time { return f.clock }}
	return f
}

func code(err error) string {
	var e *httpx.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func (f *fixture) try(user, pw string) (string, *Principal, error) {
	return f.Login(context.Background(), Attempt{Username: user, Password: pw, IP: "192.0.2.9"})
}

func TestSessionLifecycle(t *testing.T) {
	f, ctx := setup(t), context.Background()
	tok, p, err := f.try("ada", "correct horse")
	if err != nil || p.Role != Operator || p.MemberID != 1 {
		t.Fatalf("login: %+v %v", p, err)
	}
	var hash string
	if f.DB.QueryRow(`SELECT password_hash FROM users WHERE id=1`).Scan(&hash); hash[:9] != "$argon2id" {
		t.Error("imported hash was not upgraded")
	}
	other, _, err := f.try("ada", "correct horse")
	if err != nil {
		t.Fatalf("login after upgrade: %v", err)
	}
	if err := f.SwitchMember(ctx, p, 2); err != nil {
		t.Fatal(err)
	}
	if got := code(f.SwitchMember(ctx, p, 3)); got != "forbidden" {
		t.Errorf("switch to unlinked member: %q", got)
	}
	a, _ := f.Resolve(ctx, tok)
	b, _ := f.Resolve(ctx, other)
	if a.Role != Viewer || b.Role != Operator {
		t.Errorf("switching one session changed the other: %s %s", a.Role, b.Role)
	}
	if a.CanSee(3) || !a.CanSee(2) || !b.CanSee(3) {
		t.Error("visibility rules are wrong")
	}
	f.DB.Exec(`UPDATE members SET status='suspended' WHERE id=2`)
	if _, err := f.Resolve(ctx, tok); code(err) != "signed_out" {
		t.Errorf("suspended member still signed in: %v", err)
	}
	f.DB.Exec(`UPDATE users SET disabled=1 WHERE id=1`)
	if _, err := f.Resolve(ctx, other); code(err) != "signed_out" {
		t.Errorf("disabled user still signed in: %v", err)
	}
	if _, _, err := f.try("ada", "correct horse"); code(err) != "disabled" {
		t.Errorf("disabled login: %v", err)
	}
	if _, _, err := f.try("solo", "correct horse"); code(err) != "no_member" {
		t.Errorf("unlinked login: %v", err)
	}
}

// A new session begins with the member that is asked for, then the default one,
// then the one used last, then by name.
func TestFirstMember(t *testing.T) {
	f, ctx := setup(t), context.Background()
	f.DB.Exec(`INSERT INTO memberships (user_id,member_id,role) VALUES (2,1,'viewer'),(2,2,'viewer')`)
	begins := func(want, asked int64) {
		t.Helper()
		if _, p, err := f.Login(ctx, Attempt{Username: "solo", Password: "correct horse", Member: asked}); err != nil || p.MemberID != want {
			t.Errorf("begins with %+v %v, want member %d", p, err, want)
		}
	}
	begins(1, 0) // by name
	begins(2, 2)
	f.DB.Exec(`UPDATE memberships SET last_login_at = '2026-01-01T00:00:00Z' WHERE user_id = 2 AND member_id = 1`)
	begins(2, 0) // used last
	f.DB.Exec(`UPDATE users SET default_member_id = 1 WHERE id = 2`)
	begins(1, 0)
	begins(2, 2)
	begins(1, 3) // not theirs
	f.DB.Exec(`UPDATE members SET status = 'suspended' WHERE id = 2`)
	begins(1, 2)
}

func TestIdleExpiry(t *testing.T) {
	f, ctx := setup(t), context.Background()
	tok, _, _ := f.try("ada", "correct horse")
	for range 3 {
		f.clock = f.clock.Add(50 * time.Minute)
		if _, err := f.Resolve(ctx, tok); err != nil {
			t.Fatalf("active session expired: %v", err)
		}
	}
	f.clock = f.clock.Add(61 * time.Minute)
	if _, err := f.Resolve(ctx, tok); code(err) != "signed_out" {
		t.Errorf("idle session survived: %v", err)
	}
}

func TestThrottleTreatsUnknownUsersAlike(t *testing.T) {
	f := setup(t)
	for _, user := range []string{"ada", "nobody"} {
		for i := 1; i <= 5; i++ {
			if _, _, err := f.try(user, "wrong"); code(err) != "bad_credentials" {
				t.Fatalf("%s attempt %d: %v", user, i, err)
			}
		}
		if _, _, err := f.try(user, "correct horse"); code(err) != "throttled" {
			t.Errorf("%s: right password should be refused while blocked, got %v", user, err)
		}
	}
	f.clock = f.clock.Add(61 * time.Second)
	if _, _, err := f.try("ada", "correct horse"); err != nil {
		t.Errorf("block did not lift: %v", err)
	}
	// Neither may a block last until the date of a clock that ran ahead.
	f.clock = f.clock.AddDate(5, 0, 0)
	for range 5 {
		f.try("ada", "wrong")
	}
	f.clock = f.clock.AddDate(-5, 0, 0)
	if _, _, err := f.try("ada", "correct horse"); err != nil {
		t.Errorf("block until the wrong year: %v", err)
	}
}

func TestParallelGuessesAreCounted(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]int{}
	for range 20 {
		wg.Go(func() {
			_, _, err := f.try("ada", "wrong")
			mu.Lock()
			seen[code(err)]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if seen["bad_credentials"] != 5 || seen["throttled"] != 15 {
		t.Errorf("only five guesses may reach the password check: %v", seen)
	}
}

func TestSecondFactor(t *testing.T) {
	f, ctx := setup(t), context.Background()
	const secret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	f.DB.Exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (1, ?, 1)`, f.Box.Seal("totp:1", secret))
	tok, p, err := f.try("ada", "correct horse")
	if err != nil || !p.Pending || p.CanSee(1) {
		t.Fatalf("second factor should be pending: %+v %v", p, err)
	}
	good, _ := totp.At(secret, f.clock)
	if err := f.SecondFactor(ctx, p, good[:3]+" "+good[3:]); err != nil {
		t.Fatal(err)
	}
	if q, _ := f.Resolve(ctx, tok); q.Pending {
		t.Error("still pending after a valid code")
	}
	_, p2, _ := f.try("ada", "correct horse")
	if got := code(f.SecondFactor(ctx, p2, good)); got != "bad_code" {
		t.Errorf("replayed code: %q", got)
	}
	for range 4 {
		err = f.SecondFactor(ctx, p2, "000000")
	}
	f.clock = f.clock.Add(time.Minute)
	good, _ = totp.At(secret, f.clock)
	if code(err) != "second_factor_locked" || code(f.SecondFactor(ctx, p2, good)) != "second_factor_locked" {
		t.Errorf("account should lock after five wrong codes: %v", err)
	}
}

func TestClientIP(t *testing.T) {
	h := &HTTP{Proxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.5:1", "198.51.100.1", "203.0.113.5"},
		{"127.0.0.1:1", "6.6.6.6, 198.51.100.1", "198.51.100.1"},
		{"127.0.0.1:1", "", "127.0.0.1"},
		{"127.0.0.1:1", "garbage", "127.0.0.1"},
		{"[2001:db8::1]:1", "1.1.1.1", "2001:db8::1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := h.ClientIP(r); got != c.want {
			t.Errorf("%s via %q: got %s want %s", c.remote, c.xff, got, c.want)
		}
	}
}
