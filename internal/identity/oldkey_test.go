package identity

import (
	"context"
	"strings"
	"testing"
	"time"

	"peerloom/internal/auth"
)

func TestOldKeys(t *testing.T) {
	token := strings.Repeat("aB3", 16) // 48 characters, as they used to be
	id, secret, ok := OldKey(token)
	if !ok || secret != token || len(id) != 20 || strings.Contains(token, id) {
		t.Fatalf("%q %q %v", id, secret, ok)
	}
	if again, _, _ := OldKey(token); again != id {
		t.Error("the identifier must not change")
	}
	for name, bad := range map[string]string{"empty": "", "short": "secret", "overlong": strings.Repeat("a", 256), "damaged current key": keyPrefix + "_" + token, "damaged imported key": legacyPrefix + "_" + token} {
		if _, _, ok := OldKey(bad); ok {
			t.Errorf("%s: accepted", name)
		}
	}

	f, ctx := setup(t), context.Background()
	if _, err := f.DB.Exec(`INSERT INTO api_keys (membership_id, identifier, digest, description, expires_at) VALUES (2, ?, ?, 'old', ?)`, id, auth.Digest(token), stamp(f.clock.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if p, err := f.ResolveKey(ctx, token, "192.0.2.1"); err != nil || p.Role != Viewer {
		t.Errorf("an imported key does not work: %+v, %v", p, err)
	}
	for name, bad := range map[string]string{"another key": token[1:] + "x", "the identifier": id, "the digest": auth.Digest(token)} {
		if _, err := f.ResolveKey(ctx, bad, "192.0.2.1"); code(err) != "bad_api_key" {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.clock = f.clock.Add(2 * time.Hour)
	if _, err := f.ResolveKey(ctx, token, "192.0.2.1"); code(err) != "bad_api_key" {
		t.Errorf("expired: %v", err)
	}
}
