package crypt

import (
	"bytes"
	"testing"
)

func TestBox(t *testing.T) {
	b, err := NewBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := b.Seal("switch:1:snmp", "public")
	if s == b.Seal("switch:1:snmp", "public") {
		t.Error("equal inputs should not give equal ciphertexts")
	}
	if got, err := b.Open("switch:1:snmp", s); err != nil || got != "public" {
		t.Errorf("round trip: %q %v", got, err)
	}
	if _, err := b.Open("switch:2:snmp", s); err == nil {
		t.Error("value opened in the wrong place")
	}
	if _, err := b.Open("switch:1:snmp", "public"); err == nil {
		t.Error("plaintext accepted as ciphertext")
	}
	for _, n := range []int{1, 2, 79, 80, 81, 255} {
		if got := len(b.Seal("x", string(make([]byte, n)))); got != SealedLen(n) {
			t.Errorf("%d bytes seal to %d, not %d", n, got, SealedLen(n))
		}
	}
	other, _ := NewBox(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Open("switch:1:snmp", s); err == nil {
		t.Error("opened with the wrong key")
	}
	if got, err := b.Open("x", b.Seal("x", "")); err != nil || got != "" {
		t.Error("empty value should stay empty")
	}
}
