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
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// Application passwords are checked by other systems, which read their hashes.
// New ones are bcrypt, because all of them know it. Those from the older system
// keep the kind they have: nobody could tell the other system about a new hash.

// appAlphabet leaves out what people confuse when they type it from a screen.
const appAlphabet = "23456789abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ"

// NewAppPassword makes a password like "Hd7k-x9Pq-4mTz-Wc3R" with 92 bits. The
// dashes belong to it.
func NewAppPassword() (string, error) {
	out, b := make([]byte, 0, 19), make([]byte, 1)
	for len(out) < 19 {
		if len(out)%5 == 4 {
			out = append(out, '-')
			continue
		}
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		// 216 is the largest multiple of 54 below 256; more would be biased.
		if b[0] < 216 {
			out = append(out, appAlphabet[b[0]%54])
		}
	}
	return string(out), nil
}

// HashApp takes no more rounds than usual. Nobody can guess a password of that
// length, while a switch waits for every check.
func HashApp(ctx context.Context, password string) (string, error) {
	if err := acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-slots }()
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

// AppKind names the kind of a stored hash, or nothing for one that VerifyApp
// cannot read. A salt of its own has only sha256.
func AppKind(hash, salt string) string {
	switch raw, err := hex.DecodeString(hash); {
	case err == nil && len(raw) == sha256.Size && salt != "":
		return "sha256"
	case salt != "":
		return ""
	}
	if _, err := bcrypt.Cost([]byte(hash)); err == nil && len(hash) == 60 {
		return "bcrypt"
	}
	for _, kind := range []string{"argon2i", "argon2id"} {
		if _, _, _, err := argon(hash, kind); err == nil {
			return kind
		}
	}
	return ""
}

// VerifyApp compares a password with a stored hash.
func VerifyApp(ctx context.Context, kind, hash, salt, password string) (bool, error) {
	if err := acquire(ctx); err != nil {
		return false, err
	}
	defer func() { <-slots }()
	switch kind {
	case "bcrypt":
		if len(password) > 72 { // see Verify
			password = password[:72]
		}
		err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, nil
		}
		return err == nil, err
	case "sha256": // of the password and the text of the salt, not its bytes
		sum := sha256.Sum256([]byte(password + salt))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(hash))) == 1, nil
	}
	p, own, want, err := argon(hash, kind)
	if err != nil {
		return false, err
	}
	key := argon2.IDKey
	if kind == "argon2i" {
		key = argon2.Key
	}
	return subtle.ConstantTimeCompare(key([]byte(password), own, p.time, p.memory, p.threads, uint32(len(want))), want) == 1, nil
}

func argon(hash, kind string) (p params, salt, key []byte, err error) {
	part := strings.Split(hash, "$")
	if len(part) != 6 || part[1] != kind || part[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, nil, nil, errFormat
	}
	if _, err := fmt.Sscanf(part[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil || p.time == 0 || p.time > 100 || p.threads == 0 || p.memory > 1<<20 {
		return p, nil, nil, errFormat
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(part[4])
	key, err2 := base64.RawStdEncoding.DecodeString(part[5])
	if err1 != nil || err2 != nil || len(key) < 16 {
		return p, nil, nil, errFormat
	}
	return p, salt, key, nil
}
