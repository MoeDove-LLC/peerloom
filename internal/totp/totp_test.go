package totp

import (
	"encoding/base32"
	"testing"
	"time"
)

// The examples of RFC 4226, appendix D, and RFC 6238, appendix B. The latter
// prints eight digits, of which an app shows the last six.
func TestCodesOfTheStandards(t *testing.T) {
	secret := base32.StdEncoding.EncodeToString([]byte("12345678901234567890"))
	for i, want := range []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"} {
		if got, err := Code(secret, int64(i)); got != want || err != nil {
			t.Errorf("step %d: %s %v, want %s", i, got, err, want)
		}
	}
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got, err := At(secret, time.Unix(at, 0)); got != want || err != nil {
			t.Errorf("at %d: %s %v, want %s", at, got, err, want)
		}
	}
}

func TestSecretsAsPeopleTypeThem(t *testing.T) {
	want, err := Code("JBSWY3DPEHPK3PXPJA", 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"jbswy3dpehpk3pxpja", " JBSWY3DPEHPK3PXPJA\n", "JBSWY3DPEHPK3PXPJA======"} {
		if got, err := Code(s, 7); got != want || err != nil {
			t.Errorf("%q: %s %v", s, got, err)
		}
	}
	for _, s := range []string{"", "=", "0189", "A"} {
		if got, err := Code(s, 7); err == nil {
			t.Errorf("%q was accepted and gave %s", s, got)
		}
		if Valid("", s, 7) || Valid("000000", s, 7) {
			t.Errorf("%q let somebody in", s)
		}
	}
	if !Valid(want, "JBSWY3DPEHPK3PXPJA", 7) || !Valid(" "+want+" ", "JBSWY3DPEHPK3PXPJA", 7) {
		t.Error("the right code was refused")
	}
	for _, code := range []string{"", want[:5], want + "0", "0" + want} {
		if Valid(code, "JBSWY3DPEHPK3PXPJA", 7) {
			t.Errorf("%q was accepted", code)
		}
	}
}
