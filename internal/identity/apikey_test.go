package identity

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	"peerloom/internal/auth"
)

func TestAPIKeys(t *testing.T) {
	f, ctx := setup(t), context.Background()
	key, err := f.CreateKey(ctx, 1, "router", f.clock.Add(time.Hour), []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := f.ResolveKey(ctx, key, "192.0.2.7"); err != nil || p.Role != Operator || p.MemberID != 1 {
		t.Fatalf("valid key: %+v %v", p, err)
	}
	var stored string
	f.DB.QueryRow(`SELECT group_concat(identifier || digest) FROM api_keys`).Scan(&stored)
	if strings.Contains(stored, key[17:49]) {
		t.Error("the secret itself was stored")
	}
	flip := func(i int) string {
		b := []byte(key)
		b[i] = map[bool]byte{true: 'b', false: 'a'}[b[i] == 'a']
		return string(b)
	}
	forged := flip(20)
	forged = forged[:len(forged)-sumLen] + checksum(forged[:len(forged)-sumLen])
	for name, bad := range map[string]string{"typo": flip(20), "right checksum, wrong secret": forged, "empty": "", "other prefix": "x" + key, "cut short": key[:40]} {
		if _, err := f.ResolveKey(ctx, bad, "192.0.2.7"); code(err) != "bad_api_key" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.ResolveKey(ctx, key, "198.51.100.1"); code(err) != "network_not_allowed" {
		t.Errorf("outside the allowed network: %v", err)
	}
	// An imported key keeps its old prefix and stores a digest of the secret only.
	secret := strings.Repeat("Zz9", 11)[:secretLen]
	old := legacyPrefix + "_abcDEF012345_" + secret
	f.DB.Exec(`INSERT INTO api_keys (membership_id,identifier,digest,description,expires_at) VALUES (2,'abcDEF012345',?,'old',?)`, auth.Digest(secret), stamp(f.clock.Add(time.Hour)))
	if p, err := f.ResolveKey(ctx, old+checksum(old), "203.0.113.1"); err != nil || p.Role != Viewer {
		t.Errorf("imported key: %+v %v", p, err)
	}
	f.DB.Exec(`UPDATE users SET disabled = 1`)
	if _, err := f.ResolveKey(ctx, key, "192.0.2.7"); code(err) != "bad_api_key" {
		t.Errorf("disabled user: %v", err)
	}
	f.DB.Exec(`UPDATE users SET disabled = 0`)
	f.clock = f.clock.Add(2 * time.Hour)
	if _, err := f.ResolveKey(ctx, key, "192.0.2.7"); code(err) != "bad_api_key" {
		t.Errorf("expired key: %v", err)
	}
}

func TestChecksumIsPadded(t *testing.T) {
	for _, s := range []string{"", "a", "plm_x"} {
		if len(checksum(s)) != sumLen {
			t.Errorf("checksum(%q) = %q", s, checksum(s))
		}
	}
	if checksum("") != "000000" {
		t.Error("CRC-32 of nothing is zero")
	}
}
