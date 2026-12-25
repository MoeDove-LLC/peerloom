package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/db"
	"peerloom/internal/identity"
)

func TestUserCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PEERLOOM_DATA", dir)
	empty, err := os.Create(filepath.Join(dir, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	stdin := os.Stdin
	os.Stdin = empty
	defer func() { os.Stdin = stdin }()

	ctx := context.Background()
	_, d, err := setup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := &identity.Service{DB: d}
	if err := id.Bootstrap(ctx, "IX", "ada", "a@example.net", "the first password", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := id.Login(ctx, identity.Attempt{Username: "ada", Password: "the first password"}); err != nil {
		t.Fatal(err)
	}
	d.Exec(`INSERT INTO login_throttle (username, failures, last_failure_at, blocked_until) VALUES ('ada', 9, '2999-01-01T00:00:00Z', '2999-01-01T00:00:00Z'); INSERT INTO totp (user_id, secret_enc, enabled, failures) VALUES (1, 'x', 1, 5)`)
	// Somebody who knew the old password asked for another address. The password
	// itself comes from the older system and is too weak to sign in with here.
	weak, err := bcrypt.GenerateFromPassword([]byte("abc"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE users SET password_hash = ? WHERE id = 1; INSERT INTO email_changes (user_id, digest, email, created_at, expires_at) VALUES (1, 'd', 'x@example.org', '2026-01-01T00:00:00Z', '2999-01-01T00:00:00Z')`, string(weak)); err != nil {
		t.Fatal(err)
	}
	d.Close()

	run := func(args ...string) (string, error) {
		c, out := userCommand(), &bytes.Buffer{}
		c.SetArgs(args)
		c.SetOut(out)
		c.SetErr(out)
		err := c.ExecuteContext(ctx)
		return out.String(), err
	}
	if _, err := run("unlock", "nobody"); err == nil {
		t.Error("an unknown user should be an error")
	}
	if out, err := run("unlock", "ADA"); err != nil {
		t.Fatal(out, err)
	}
	out, err := run("set-password", "ada", "--remove-second-factor")
	if err != nil {
		t.Fatal(out, err)
	}
	_, password, _ := strings.Cut(strings.TrimSpace(out), "(shown once): ")
	d, err = db.Open(filepath.Join(dir, "peerloom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var sessions, codes, logged, waiting int
	d.QueryRow(`SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM totp), (SELECT count(*) FROM audit_log), (SELECT count(*) FROM email_changes)`).Scan(&sessions, &codes, &logged, &waiting)
	if sessions != 0 || codes != 0 || logged != 2 || waiting != 0 {
		t.Errorf("sessions %d, second factors %d, log entries %d, changes of address %d", sessions, codes, logged, waiting)
	}
	if _, p, err := (&identity.Service{DB: d}).Login(ctx, identity.Attempt{Username: "ada", Password: password}); err != nil || p.Pending {
		t.Errorf("sign in with %q: %+v %v", password, p, err)
	}

	// The way back when nobody can finish setting up two-step sign-in.
	if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES ('security', '{"twoStepOperator":true,"twoStepViewer":true,"leakUrl":"https://example.net/"}')`); err != nil {
		t.Fatal(err)
	}
	if out, err := run("lift-two-step-rule"); err != nil {
		t.Fatal(out, err)
	}
	if _, p, err := (&identity.Service{DB: d}).Login(ctx, identity.Attempt{Username: "ada", Password: password}); err != nil || !p.Settled() {
		t.Errorf("the rule still holds: %+v %v", p, err)
	}
	var left string
	d.QueryRow(`SELECT value || (SELECT action FROM audit_log ORDER BY id DESC LIMIT 1) FROM settings WHERE key = 'security'`).Scan(&left)
	if left != `{"leakUrl":"https://example.net/"}two_step_rule_lifted_from_shell` {
		t.Errorf("stored: %s", left)
	}
	for password, want := range map[string]string{"short": "too short", "ada was here today": "", "peerloom 123": "has exchange"} {
		err := checkPassword(ctx, password, "ada")
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v", password, err)
		}
	}
}
