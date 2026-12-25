package auth

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestPasswords(t *testing.T) {
	ctx := context.Background()
	h, err := Hash(ctx, "正确 horse")
	if err != nil {
		t.Fatal(err)
	}
	old, _ := bcrypt.GenerateFromPassword([]byte("legacy"), bcrypt.MinCost)
	php := strings.Replace(string(old), "$2a$", "$2y$", 1) // prefix written by the old system
	for _, c := range []struct {
		name, hash, pw  string
		ok, upgrade, er bool
	}{
		{"match", h, "正确 horse", true, false, false},
		{"mismatch", h, "wrong", false, false, false},
		{"imported", php, "legacy", true, true, false},
		{"imported mismatch", php, "nope", false, false, false},
		{"empty hash", "", "", false, false, true},
		{"truncated", h[:40], "x", false, false, true},
		{"absurd memory", strings.Replace(h, "m=19456", "m=4194304", 1), "x", false, false, true},
	} {
		ok, up, err := Verify(ctx, c.hash, c.pw)
		if ok != c.ok || (ok && up != c.upgrade) || (err != nil) != c.er {
			t.Errorf("%s: ok=%v upgrade=%v err=%v", c.name, ok, up, err)
		}
	}
}

func TestTokens(t *testing.T) {
	a, d, err := NewToken()
	b, _, _ := NewToken()
	if err != nil || a == b || len(a) != 43 || Digest(a) != d || strings.Contains(d, a) {
		t.Fatalf("bad token %q %q %v", a, d, err)
	}
}
