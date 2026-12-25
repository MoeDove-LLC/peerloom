package mail

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

// fakeServer speaks just enough SMTP to check what the client does.
type fakeServer struct {
	auth         string // methods offered, empty for none
	noStartTLS   bool
	implicitTLS  bool
	silent       bool   // accepts the connection and never speaks
	refuse       string // first word of what is refused; "." stands for the message itself
	with         string // the answer in that case
	cert         tls.Certificate
	roots        *x509.CertPool
	port         int
	mu           sync.Mutex
	from         string
	to           []string
	data, login  string
	sentInClear  bool
	conversation []string
}

func start(t *testing.T, f *fakeServer) *fakeServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	f.roots = x509.NewCertPool()
	f.roots.AddCert(leaf)
	f.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f.port = l.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeServer) serve(c net.Conn) {
	defer c.Close()
	if f.silent {
		_, _ = io.Copy(io.Discard, c)
		return
	}
	secure := false
	if f.implicitTLS {
		c, secure = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{f.cert}}), true
	}
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	hear := func() string { s, _ := r.ReadString('\n'); return strings.TrimRight(s, "\r\n") }
	say("220 test")
	for {
		line := hear()
		if line == "" {
			return
		}
		f.mu.Lock()
		f.conversation = append(f.conversation, line)
		verb, rest, _ := strings.Cut(line, " ")
		if f.refuse != "" && strings.HasPrefix(line, f.refuse) {
			f.mu.Unlock()
			say(cmp.Or(f.with, "550 no thanks"))
			continue
		}
		switch strings.ToUpper(verb) {
		case "EHLO":
			out := []string{"test"}
			if !secure && !f.noStartTLS {
				out = append(out, "STARTTLS")
			}
			if f.auth != "" && (secure || f.noStartTLS) {
				out = append(out, "AUTH "+f.auth)
			}
			for i, v := range out {
				say(map[bool]string{true: "250 ", false: "250-"}[i == len(out)-1] + v)
			}
		case "STARTTLS":
			say("220 go")
			c, secure = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{f.cert}}), true
			r = bufio.NewReader(c)
		case "AUTH":
			method, first, _ := strings.Cut(rest, " ")
			if method == "LOGIN" {
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				u, _ := base64.StdEncoding.DecodeString(hear())
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				p, _ := base64.StdEncoding.DecodeString(hear())
				f.login = string(u) + "/" + string(p)
			} else {
				raw, _ := base64.StdEncoding.DecodeString(first)
				f.login = strings.ReplaceAll(strings.TrimPrefix(string(raw), "\x00"), "\x00", "/")
			}
			f.sentInClear = !secure
			say("235 ok")
		case "MAIL":
			f.from = rest
			say("250 ok")
		case "RCPT":
			f.to = append(f.to, rest)
			say("250 ok")
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				s, err := r.ReadString('\n')
				if err != nil || s == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(s, "."))
			}
			f.data = b.String()
			if f.refuse == "." {
				say(f.with)
			} else {
				say("250 stored")
			}
		case "QUIT":
			say("221 bye")
			f.mu.Unlock()
			return
		default:
			say("500 what")
		}
		f.mu.Unlock()
	}
}

func (f *fakeServer) sender(security string) *SMTP {
	return &SMTP{Config: Config{Host: "127.0.0.1", Port: f.port, Security: security, FromName: "测试 IX", FromAddress: "ix@example.net"}, Timeout: 5 * time.Second, roots: f.roots}
}

func TestDelivery(t *testing.T) {
	for name, c := range map[string]struct {
		server   *fakeServer
		security string
	}{
		"STARTTLS with PLAIN": {&fakeServer{auth: "PLAIN LOGIN"}, StartTLS},
		"TLS with LOGIN only": {&fakeServer{auth: "LOGIN", implicitTLS: true}, TLS},
	} {
		t.Run(name, func(t *testing.T) {
			f := start(t, c.server)
			s := f.sender(c.security)
			s.Username, s.Password = "relay", "s3cret"
			long := strings.Repeat("Plain words first ", 4) + strings.Repeat("很长的主题", 20)
			err := s.Send(context.Background(), Message{To: []string{"a@example.net", "b@example.net"}, Subject: long, Text: "Line one\n.dot first\n中文\n",
				Attachments: []Attachment{{Name: "授权书.pdf", Type: "application/pdf", Data: bytes.Repeat([]byte{0, 1, 2, 250}, 100)}}})
			if err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.login != "relay/s3cret" || f.sentInClear {
				t.Errorf("signed in as %q, in clear: %v", f.login, f.sentInClear)
			}
			if !strings.Contains(f.from, "<ix@example.net>") || len(f.to) != 2 {
				t.Errorf("envelope: %q %q", f.from, f.to)
			}
			for _, l := range strings.Split(f.data, "\r\n") {
				if len(l) > 78 && !strings.HasPrefix(l, "Content-") {
					t.Errorf("line of %d bytes: %q", len(l), l)
				}
			}
			m, err := mail.ReadMessage(strings.NewReader(f.data))
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := (&mime.WordDecoder{}).DecodeHeader(m.Header.Get("Subject")); got != long {
				t.Errorf("subject: %q", got)
			}
			if from, _ := m.Header.AddressList("From"); len(from) != 1 || from[0].Name != "测试 IX" {
				t.Errorf("from: %v", from)
			}
			if to, _ := m.Header.AddressList("To"); len(to) != 2 {
				t.Errorf("to: %v", to)
			}
			_, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
			mr := multipart.NewReader(m.Body, params["boundary"])
			for i, want := range []string{"Line one\r\n.dot first\r\n中文\r\n", strings.Repeat("\x00\x01\x02\xfa", 100)} {
				p, err := mr.NextPart()
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
				if string(raw) != want {
					t.Errorf("part %d: %q", i, raw)
				}
				if i == 1 && p.FileName() != "授权书.pdf" {
					t.Errorf("file name: %q", p.FileName())
				}
			}
		})
	}
}

// Mail written by a person is answered to that person and is not automatic.
func TestReplyTo(t *testing.T) {
	f := start(t, &fakeServer{})
	m := Message{To: []string{"a@example.net"}, Subject: "Hello", Text: "Hi"}
	for _, reply := range []string{"", "maria@member.example"} {
		m.ReplyTo = reply
		if err := f.sender(StartTLS).Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		got, err := mail.ReadMessage(strings.NewReader(f.data))
		f.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		to, _ := got.Header.AddressList("Reply-To")
		if auto := got.Header.Get("Auto-Submitted") != ""; auto != (reply == "") || len(to) != len(reply)/max(len(reply), 1) || reply != "" && to[0].Address != reply {
			t.Errorf("reply to %q: %v, automatic %v", reply, to, auto)
		}
	}
	for _, bad := range []string{"no address", "a@example.net\r\nBcc: b@example.net"} {
		m.ReplyTo = bad
		if err := f.sender(StartTLS).Send(context.Background(), m); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestRefusals(t *testing.T) {
	good := Message{To: []string{"a@example.net"}, Subject: "Hello", Text: "Hi"}
	t.Run("downgrade", func(t *testing.T) {
		f := start(t, &fakeServer{noStartTLS: true, auth: "PLAIN"})
		s := f.sender(StartTLS)
		s.Username, s.Password = "relay", "s3cret"
		if err := s.Send(context.Background(), good); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
			t.Errorf("server without STARTTLS: %v", err)
		}
		if f.login != "" || f.data != "" {
			t.Error("something was sent in clear")
		}
	})
	t.Run("untrusted certificate", func(t *testing.T) {
		f := start(t, &fakeServer{})
		s := f.sender(StartTLS)
		s.roots = x509.NewCertPool()
		if err := s.Send(context.Background(), good); err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("recipient", func(t *testing.T) {
		f := start(t, &fakeServer{refuse: "RCPT"})
		if err := f.sender(StartTLS).Send(context.Background(), good); err == nil || !strings.Contains(err.Error(), "recipient refused") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("silent server", func(t *testing.T) {
		f := start(t, &fakeServer{silent: true})
		s := f.sender(StartTLS)
		s.Timeout = 200 * time.Millisecond
		begun := time.Now()
		if err := s.Send(context.Background(), good); !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > 3*time.Second {
			t.Errorf("after %s: %v", time.Since(begun), err)
		}
	})
	t.Run("caller gave up", func(t *testing.T) {
		f := start(t, &fakeServer{silent: true})
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)
		if err := f.sender(StartTLS).Send(ctx, good); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	})
}

// TestAnswers tells three kinds of trouble apart: this message will never be
// taken, this message can be tried again, and the server cannot be used.
func TestAnswers(t *testing.T) {
	const never, later, server = "never", "later", "server"
	for _, c := range []struct{ refuse, with, want string }{
		{"RCPT", "550 5.1.1 no such user", never}, {"RCPT", "452 4.2.2 mailbox full", later}, {"RCPT", "421 closing down", server}, {"RCPT", "530 sign in first", server},
		{".", "554 looks like spam", never}, {".", "451 try again later", later}, {".", "552 too big", never}, {"DATA", "451 not now", later},
		{"MAIL", "550 not from you", server}, {"MAIL", "451 not now", server},
	} {
		f := start(t, &fakeServer{refuse: c.refuse, with: c.with})
		err := f.sender(StartTLS).Send(t.Context(), Message{To: []string{"a@example.net"}, Subject: "Hello", Text: "Hi"})
		var r *Refusal
		got := server
		if errors.As(err, &r) {
			got = map[bool]string{true: never, false: later}[r.Permanent]
		}
		if err == nil || got != c.want || !strings.Contains(err.Error(), c.with[:3]) {
			t.Errorf("%s answered with %q: %v (%s), want %s", c.refuse, c.with, err, got, c.want)
		}
	}
}

// TestRepeat checks that a second attempt is recognisable as the same message,
// and that one mailbox at a time gets it.
func TestRepeat(t *testing.T) {
	m := Message{ID: "ABC123", Date: time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC), To: []string{"a@example.net", "b@example.net"}, Cc: []string{"c@example.net"}, Only: "c@example.net", Subject: "Hello", Text: "Hi",
		Attachments: []Attachment{{Name: "a.pdf", Type: "application/pdf", Data: []byte("x")}}}
	var data [2]string
	for i := range data {
		f := start(t, &fakeServer{})
		if err := f.sender(StartTLS).Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if len(f.to) != 1 || !strings.Contains(f.to[0], "c@example.net") {
			t.Errorf("envelope: %q", f.to)
		}
		data[i] = f.data
	}
	if data[0] != data[1] {
		t.Errorf("attempts differ:\n%s\n%s", data[0], data[1])
	}
	got, err := mail.ReadMessage(strings.NewReader(data[0]))
	if err != nil {
		t.Fatal(err)
	}
	to, _ := got.Header.AddressList("To")
	cc, _ := got.Header.AddressList("Cc")
	if got.Header.Get("Message-Id") != "<ABC123@example.net>" || !strings.HasPrefix(got.Header.Get("Date"), "Mon, 04 May 2026 03:02:01") || len(to) != 2 || len(cc) != 1 {
		t.Errorf("header: %v", got.Header)
	}
}

func TestHeaderInjection(t *testing.T) {
	f := start(t, &fakeServer{})
	pdf := func(name, kind string) []Attachment { return []Attachment{{Name: name, Type: kind, Data: []byte("x")}} }
	for name, m := range map[string]Message{
		"line break in subject":         {To: []string{"a@example.net"}, Subject: "Hi\r\nBcc: evil@example.org"},
		"bare newline in subject":       {To: []string{"a@example.net"}, Subject: "Hi\nBcc: evil@example.org"},
		"line break in address":         {To: []string{"a@example.net\r\nBcc: evil@example.org"}, Subject: "Hi"},
		"second address in one string":  {To: []string{"a@example.net, evil@example.org"}, Subject: "Hi"},
		"display name in address":       {To: []string{"Evil <evil@example.org>"}, Subject: "Hi"},
		"line break in attachment name": {To: []string{"a@example.net"}, Subject: "Hi", Attachments: pdf("a\r\nX: y.pdf", "application/pdf")},
		"line break in attachment type": {To: []string{"a@example.net"}, Subject: "Hi", Attachments: pdf("a.pdf", "text/plain\r\nX: y")},
		"nobody to send to":             {Subject: "Hi"},
		"no subject":                    {To: []string{"a@example.net"}, Subject: " "},
	} {
		for kind, s := range map[string]Sender{"smtp": f.sender(StartTLS), "recorder": &Recorder{}} {
			if err := s.Send(context.Background(), m); err == nil {
				t.Errorf("%s: %s accepted it", name, kind)
			}
		}
	}
	bad := f.sender(StartTLS)
	bad.FromName = "IX\r\nBcc: evil@example.org"
	if err := bad.Send(context.Background(), Message{To: []string{"a@example.net"}, Subject: "Hi"}); err == nil {
		t.Error("line break in the sender name was accepted")
	}
	if len(f.conversation) > 0 {
		t.Errorf("refused messages still reached the server: %q", f.conversation)
	}
}

func TestConfigCheck(t *testing.T) {
	ok := Config{Host: "smtp.example.net", Port: 587, Security: StartTLS, FromAddress: "ix@example.net"}
	with := func(f func(*Config)) Config { c := ok; f(&c); return c }
	if bad := ok.Check(); len(bad) > 0 {
		t.Errorf("valid settings: %v", bad)
	}
	for _, h := range []string{"localhost", "127.0.0.1", "::1"} {
		if bad := with(func(c *Config) { c.Host, c.Security = h, Plain }).Check(); len(bad) > 0 {
			t.Errorf("local relay %s: %v", h, bad)
		}
	}
	for field, c := range map[string]Config{
		"host":        with(func(c *Config) { c.Host = "a b" }),
		"port":        with(func(c *Config) { c.Port = 70000 }),
		"security":    with(func(c *Config) { c.Security = Plain }),
		"fromAddress": with(func(c *Config) { c.FromAddress = "nobody" }),
		"fromName":    with(func(c *Config) { c.FromName = "a\nb" }),
		"username":    with(func(c *Config) { c.Host, c.Security, c.Username = "localhost", Plain, "u" }),
		"password":    with(func(c *Config) { c.Password = "a\nb" }),
	} {
		if bad := c.Check(); bad[field] == "" || len(bad) != 1 {
			t.Errorf("%s: %v", field, bad)
		}
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{3}, 32))
	s := FromSettings(d, box)
	msg := Message{To: []string{"a@example.net"}, Subject: "Hi"}
	if err := s.Send(ctx, msg); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("before set-up: %v", err)
	}
	f := start(t, &fakeServer{noStartTLS: true})
	want := Config{Host: "127.0.0.1", Port: f.port, Security: Plain, Password: "s3cret", FromAddress: "ix@example.net"}
	tx, _ := d.Begin()
	if err := Save(ctx, tx, box, want); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	var raw string
	d.QueryRow(`SELECT value FROM settings WHERE key = 'mail'`).Scan(&raw)
	if strings.Contains(raw, "s3cret") || !strings.Contains(raw, `"passwordEnc":"v1:`) {
		t.Errorf("password must be sealed: %s", raw)
	}
	if got, err := Load(ctx, d, box); err != nil || got != want {
		t.Errorf("read back: %+v %v", got, err)
	}
	if err := s.Send(ctx, msg); err != nil || !strings.Contains(f.data, "Subject: Hi") {
		t.Errorf("send through the stored server: %v %q", err, f.data)
	}
	other, _ := crypt.NewBox(bytes.Repeat([]byte{4}, 32))
	if _, err := Load(ctx, d, other); err == nil {
		t.Error("opened with another key")
	}
}
