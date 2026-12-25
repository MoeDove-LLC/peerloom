// Package crypt encrypts credentials that must be recoverable, such as SNMP
// communities, BGP MD5 keys and TOTP seeds.
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

const prefix = "v1:"

type Box struct{ aead cipher.AEAD }

func NewBox(secret []byte) (*Box, error) {
	key, err := hkdf.Key(sha256.New, secret, nil, "peerloom stored credentials", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return &Box{aead}, err
}

// Seal binds the value to its place (for example "switch:12:snmp") so a
// ciphertext copied into another row will not open.
func (b *Box) Seal(place, plain string) string {
	if plain == "" {
		return ""
	}
	return prefix + base64.RawStdEncoding.EncodeToString(b.aead.Seal(nil, nil, []byte(plain), []byte(place)))
}

// SealedLen is the length of a sealed text of n bytes. It grows with n, so a
// query can find values that are too long without opening them.
func SealedLen(n int) int { return len(prefix) + base64.RawStdEncoding.EncodedLen(12+n+16) } // nonce, text, tag

func (b *Box) Open(place, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, found := strings.CutPrefix(sealed, prefix)
	data, err := base64.RawStdEncoding.DecodeString(raw)
	if !found || err != nil {
		return "", errors.New("stored credential is malformed")
	}
	plain, err := b.aead.Open(nil, nil, data, []byte(place))
	if err != nil {
		return "", errors.New("stored credential cannot be decrypted; was the secret key changed?")
	}
	return string(plain), nil
}

// RandomKey returns a key an operator can paste into a router.
func RandomKey() string { return rand.Text() }
