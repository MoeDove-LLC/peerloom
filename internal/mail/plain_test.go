package mail

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// Programs that change a routing registry by mail may read it without decoding.
func TestPlain(t *testing.T) {
	const text = "password:       hush\nas-set:         AS-SET-IX\nmembers:        AS64500\nremarks:        a = b, Münch\n"
	raw := string(Message{To: []string{"a@b.example"}, Subject: "x", Text: text, Plain: true}.render(mail.Address{Address: "c@d.example"}, "1@d", "b", time.Now()))
	if !strings.Contains(raw, "\r\n\r\npassword:       hush\r\nas-set:         AS-SET-IX\r\nmembers:        AS64500\r\n") {
		t.Error(raw)
	}
	if strings.Contains(raw, "Auto-Submitted") {
		t.Error("the registry would not answer")
	}
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(quotedprintable.NewReader(m.Body)); err != nil || m.Header.Get("Content-Transfer-Encoding") != "quoted-printable" || strings.ReplaceAll(string(got), "\r\n", "\n") != text {
		t.Errorf("%q %v", got, err)
	}
}
