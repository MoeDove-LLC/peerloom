package identity

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"peerloom/internal/totp"
)

func TestNewPasswordRules(t *testing.T) {
	for password, want := range map[string]string{
		"": "required", "elevenchars": "too_short", strings.Repeat("ab", 150): "too_long",
		"aaaaaaaaaaaa": "too_simple", "123456789012": "too_simple", "abcabcabcabc": "too_simple", "qqqqwwwwqqqq": "too_simple",
		"i like Lovelace a lot": "has_name", "LOVELACE rocks 42": "has_name",
		"correct horse battery": "", "密码需要足够长才安全可靠呀": "", "tr0ub4dor&3 and more": "",
	} {
		if got := CheckNewPassword(password, "lovelace", "ada@example.net"); got != want {
			t.Errorf("%q: got %q want %q", password, got, want)
		}
	}
	if got := CheckNewPassword("my cat ada sleeps", "ada", ""); got != "" {
		t.Errorf("three letters are too common to refuse: %q", got)
	}
}

func TestMatchCode(t *testing.T) {
	secret, err := NewSecret()
	if err != nil || len(secret) != 32 {
		t.Fatalf("secret %q %v", secret, err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for offset, ok := range map[time.Duration]bool{0: true, -30 * time.Second: true, 30 * time.Second: true, -90 * time.Second: false, 90 * time.Second: false} {
		code, _ := totp.At(secret, now.Add(offset))
		if got := MatchCode(secret, code, now, 0); (got != 0) != ok {
			t.Errorf("code from %s: step %d", offset, got)
		}
		if at := MatchCode(secret, code, now, 0); at != 0 && MatchCode(secret, code, now, at) != 0 {
			t.Errorf("code from %s works twice", offset)
		}
	}
	if MatchCode(secret, "", now, 0) != 0 || MatchCode(secret, "abcdef", now, 0) != 0 {
		t.Error("nonsense accepted")
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, digests, err := NewRecoveryCodes()
	if err != nil || len(codes) != 10 || len(digests) != 10 {
		t.Fatal(codes, err)
	}
	seen := map[string]bool{}
	for i, c := range codes {
		if seen[c] || recoveryDigest(c) != digests[i] || strings.Contains(digests[i], c) {
			t.Errorf("code %d: %s", i, c)
		}
		seen[c] = true
	}
	if recoveryDigest("OLB2-aaaa-aaaa-aaaa") != recoveryDigest(" 01 82aaaa aaaaaaaa") {
		t.Error("look-alike characters should read the same")
	}

	f, ctx := setup(t), context.Background()
	f.DB.Exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (1, ?, 1)`, f.Box.Seal("totp:1", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"))
	f.DB.Exec(`INSERT INTO recovery_codes (user_id, digest) VALUES (1, ?), (1, ?)`, digests[0], digests[1])
	tok, p, err := f.try("ada", "correct horse")
	if err != nil || !p.Pending {
		t.Fatal(p, err)
	}
	for range 7 {
		if _, err := f.UseRecoveryCode(ctx, p, codes[5]); code(err) != "bad_code" {
			t.Errorf("a code of nobody: %v", err)
		}
	}
	if got := code(f.SecondFactor(ctx, p, "000000")); got != "second_factor_locked" {
		t.Errorf("wrong recovery codes count too: %q", got)
	}
	if left, err := f.UseRecoveryCode(ctx, p, codes[0]); err != nil || left != 1 {
		t.Errorf("while locked: %d %v", left, err)
	}
	if q, err := f.Resolve(ctx, tok); err != nil || q.Pending {
		t.Errorf("still waiting: %+v %v", q, err)
	}
	if err := f.ProveSecondFactor(ctx, p, codes[1]); err != nil {
		t.Errorf("either kind of code should do: %v", err)
	}
	if got := code(f.ProveSecondFactor(ctx, p, "123456")); got != "bad_code" {
		t.Errorf("wrong authenticator code: %q", got)
	}
	f.DB.Exec(`UPDATE totp SET enabled = 0`)
	if _, err := f.UseRecoveryCode(ctx, p, codes[1]); code(err) != "bad_code" {
		t.Errorf("without two-step sign-in: %v", err)
	}
}

func TestIssuedKeysResolve(t *testing.T) {
	f, ctx := setup(t), context.Background()
	key, identifier, digest, err := IssueKey()
	if err != nil {
		t.Fatal(err)
	}
	f.DB.Exec(`INSERT INTO api_keys (membership_id,identifier,digest,description,expires_at) VALUES (1,?,?,'x',?)`, identifier, digest, stamp(f.clock.Add(time.Hour)))
	if p, err := f.ResolveKey(ctx, key, "192.0.2.1"); err != nil || p.UserID != 1 || p.SessionDigest() != "" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestActing(t *testing.T) {
	f, ctx := setup(t), context.Background()
	f.DB.Exec(`INSERT INTO memberships (user_id,member_id,role) VALUES (2,2,'manager')`)
	tok, p, err := f.try("ada", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	in := func(fn func(*sql.Tx) error) error {
		tx, err := f.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := in(func(tx *sql.Tx) error { return f.StopActing(ctx, tx, p) }); code(err) != "not_acting" {
		t.Errorf("stop before start: %v", err)
	}
	if err := in(func(tx *sql.Tx) error { return f.ActAs(ctx, tx, p, 2, 2) }); err != nil {
		t.Fatal(err)
	}
	q, err := f.Resolve(ctx, tok)
	if err != nil || q.UserID != 2 || q.ActorID != 1 || q.Role != Manager {
		t.Fatalf("acting: %+v %v", q, err)
	}
	for _, who := range []*Principal{p, q, {UserID: 1}} {
		if err := in(func(tx *sql.Tx) error { return f.ActAs(ctx, tx, who, 2, 2) }); code(err) != "already_acting" {
			t.Errorf("acting twice: %v", err)
		}
	}
	if err := in(func(tx *sql.Tx) error { return f.StopActing(ctx, tx, q) }); err != nil {
		t.Fatal(err)
	}
	if q, err = f.Resolve(ctx, tok); err != nil || q.UserID != 1 || q.MemberID != 1 || q.ActorID != 0 {
		t.Errorf("back: %+v %v", q, err)
	}
}
