// Package totp computes the codes of authenticator apps as RFC 4226 and RFC 6238
// describe them: six digits, SHA-1, and a new code every 30 seconds.
package totp

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Step is how many seconds a code lasts.
const Step = 30

var errSecret = errors.New("the two-step secret is not base32")

// Code returns the code for one step, counted from 1970. The secret is base32
// as apps show it, in upper or lower case, with or without padding.
func Code(secret string, step int64) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(strings.TrimSpace(secret), "=")))
	if err != nil || len(key) == 0 {
		return "", errSecret
	}
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[at:])&(1<<31-1)%1_000_000), nil
}

// At returns the code an app shows at t.
func At(secret string, t time.Time) (string, error) { return Code(secret, t.Unix()/Step) }

// Valid reports whether code is the one for that step. How long it takes says
// nothing about the right code.
func Valid(code, secret string, step int64) bool {
	want, err := Code(secret, step)
	return err == nil && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(code)), []byte(want)) == 1
}
