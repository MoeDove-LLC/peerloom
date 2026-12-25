package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

func TestAppPasswords(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		p, err := NewAppPassword()
		if err != nil || !regexp.MustCompile(`^([2-9a-hjkmnp-zA-HJKMNP-Z]{4}-){3}[2-9a-hjkmnp-zA-HJKMNP-Z]{4}$`).MatchString(p) || seen[p] {
			t.Fatalf("%q %v", p, err)
		}
		seen[p] = true
	}
	const pw = "Hd7k-x9Pq-4mTz-Wc3R"
	made, err := HashApp(t.Context(), pw)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	salt := strings.Repeat("a1", 32)
	sum := sha256.Sum256([]byte(pw + salt))
	b := base64.RawStdEncoding
	php := func(kind string, key func(password, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte) string {
		return fmt.Sprintf("$%s$v=19$m=1024,t=2,p=2$%s$%s", kind, b.EncodeToString([]byte("sixteen byte sal")), b.EncodeToString(key([]byte(pw), []byte("sixteen byte sal"), 2, 1024, 2, 32)))
	}
	for _, c := range []struct{ kind, hash, salt string }{
		{"bcrypt", made, ""}, {"bcrypt", strings.Replace(string(old), "$2a$", "$2y$", 1), ""}, {"sha256", hex.EncodeToString(sum[:]), salt},
		{"argon2i", php("argon2i", argon2.Key), ""}, {"argon2id", php("argon2id", argon2.IDKey), ""},
	} {
		if got := AppKind(c.hash, c.salt); got != c.kind {
			t.Errorf("%s was taken for %q", c.hash, got)
		}
		for entered, want := range map[string]bool{pw: true, pw + "x": false, strings.ReplaceAll(pw, "-", ""): false, "": false} {
			if ok, err := VerifyApp(t.Context(), c.kind, c.hash, c.salt, entered); ok != want || err != nil {
				t.Errorf("%s: %q gives %v %v", c.kind, entered, ok, err)
			}
		}
	}
	// Made by other programs: libxcrypt, and OpenSSL with the numbers of the older system.
	for hash, kind := range map[string]string{
		"$2y$05$L7GqBaT4QCM6zyObh2hgPuCDQqVBaxYzPlWN4dbs1Z0aJpWQzTTbC":                                     "bcrypt",
		"$argon2i$v=19$m=1024,t=2,p=2$YzEyR1N4NE1IZGM3N3d5ag$R5+F70xr3NGZiOshZYMOZmrd7GrB+jMhsLtb8sBrAg4":  "argon2i",
		"$argon2id$v=19$m=1024,t=2,p=2$YzEyR1N4NE1IZGM3N3d5ag$3yE/bRERmw/ZQ9/OXIJkrnsMLMeXgfhcPb/on4S2QSA": "argon2id",
	} {
		if ok, err := VerifyApp(t.Context(), AppKind(hash, ""), hash, "", pw); AppKind(hash, "") != kind || !ok || err != nil {
			t.Errorf("%s: %s %v %v", kind, AppKind(hash, ""), ok, err)
		}
	}
	for _, hash := range []string{"", pw, "$2y$10$short", "$argon2i$v=19$m=4194304,t=2,p=2$c2FsdHNhbHQ$" + strings.Repeat("A", 43), "$1$md5$x", hex.EncodeToString(sum[:])} {
		if kind := AppKind(hash, ""); kind != "" {
			t.Errorf("%q was taken for %s", hash, kind)
		}
	}
}
