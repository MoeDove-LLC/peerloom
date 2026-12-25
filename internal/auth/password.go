// Package auth holds credential primitives: password hashes and tokens.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

type params struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
}

var current = params{memory: 19 * 1024, time: 2, threads: 1}

// AtOnce is how many hashes are computed at the same time. Each needs about
// 19 MiB, so a burst of logins must queue rather than exhaust memory. There are
// never more than processors: on a small server several would slow each other
// down, and one from the older system would then take longer than the time that
// hides it, see refusal in package identity.
var AtOnce = min(4, runtime.GOMAXPROCS(0))

var slots = make(chan struct{}, AtOnce)

func acquire(ctx context.Context) error {
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if err := acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-slots }()
	p := current
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, 32)
	b := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.memory, p.time, p.threads, b.EncodeToString(salt), b.EncodeToString(key)), nil
}

var errFormat = errors.New("unrecognised password hash")

// Imported reports whether a stored hash comes from the older system. It is
// replaced at the first sign-in.
func Imported(stored string) bool { return strings.HasPrefix(stored, "$2") }

// Verify reports whether the password matches and whether the stored hash
// should be replaced. Hashes imported from bcrypt are accepted and upgraded.
func Verify(ctx context.Context, stored, password string) (ok, upgrade bool, err error) {
	if err := acquire(ctx); err != nil {
		return false, false, err
	}
	defer func() { <-slots }()
	if Imported(stored) {
		// bcrypt only ever used the first 72 bytes; keep matching old hashes.
		pw := []byte(password)
		if len(pw) > 72 {
			pw = pw[:72]
		}
		switch err := bcrypt.CompareHashAndPassword([]byte(stored), pw); {
		case err == nil:
			return true, true, nil
		case errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
			return false, false, nil
		default:
			return false, false, errFormat
		}
	}
	part := strings.Split(stored, "$")
	if len(part) != 6 || part[1] != "argon2id" {
		return false, false, errFormat
	}
	var version int
	var p params
	if _, err := fmt.Sscanf(part[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, false, errFormat
	}
	if _, err := fmt.Sscanf(part[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil || p.time == 0 || p.threads == 0 || p.memory > 1<<20 {
		return false, false, errFormat
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(part[4])
	want, err2 := base64.RawStdEncoding.DecodeString(part[5])
	if err1 != nil || err2 != nil || len(want) < 16 {
		return false, false, errFormat
	}
	got := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, p != current, nil
}

// NewToken returns a random token for the client and the digest to store, so
// a leaked database does not leak usable sessions or API keys.
func NewToken() (token, digest string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, Digest(token), nil
}

func Digest(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}
