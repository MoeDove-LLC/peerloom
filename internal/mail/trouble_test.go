package mail

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// rude is a mail server that answers each command with a line of the script
// and does the rest itself: then is called for what the script does not know.
func rude(t *testing.T, serve func(c net.Conn, r *textproto.Reader)) *SMTP {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); serve(c, textproto.NewReader(bufio.NewReader(c))) }()
		}
	}()
	return &SMTP{Config: Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Security: Plain, FromAddress: "ix@example.net"}}
}

// polite answers everything up to the message itself.
func polite(c net.Conn, r *textproto.Reader) {
	io.WriteString(c, "220 test\r\n")
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		if line == "DATA" {
			io.WriteString(c, "354 go\r\n")
			return
		}
		io.WriteString(c, "250 ok\r\n")
	}
}

var plain = Message{To: []string{"a@example.net"}, Subject: "s", Text: "t"}

// Once the server has said "stored", nothing it does afterwards matters.
func TestSilentAfterStoring(t *testing.T) {
	t.Parallel()
	s := rude(t, func(c net.Conn, r *textproto.Reader) {
		polite(c, r)
		r.ReadDotLines()
		io.WriteString(c, "250 stored\r\n")
		io.Copy(io.Discard, c)
	})
	s.Timeout, s.Filing = 30*time.Second, 30*time.Second
	start := time.Now()
	if err := s.Send(t.Context(), plain); err != nil || time.Since(start) > 15*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

// A server that never stops talking must not fill the memory.
func TestEndlessAnswer(t *testing.T) {
	t.Parallel()
	sent := make(chan int, 1)
	s := rude(t, func(c net.Conn, _ *textproto.Reader) {
		n := 0
		line := strings.Repeat("x", 1<<16)
		for {
			m, err := io.WriteString(c, line)
			if n += m; err != nil || n > 200<<20 {
				sent <- n
				return
			}
		}
	})
	s.Timeout = 20 * time.Second
	err := s.Send(t.Context(), plain)
	if n := <-sent; err == nil || n > 50<<20 {
		t.Errorf("read %d MB: %v", n>>20, err)
	}
}

// Large files take their time on a slow line. As long as they move, the
// delivery goes on.
func TestSlowLine(t *testing.T) {
	t.Parallel()
	s := rude(t, func(c net.Conn, r *textproto.Reader) {
		polite(c, r)
		c.(*net.TCPConn).SetReadBuffer(256 << 10)
		tail := ""
		for buf := make([]byte, 256<<10); !strings.HasSuffix(tail, "\r\n.\r\n"); time.Sleep(150 * time.Millisecond) {
			n, err := io.ReadAtLeast(r.R, buf, 1)
			if err != nil {
				return
			}
			tail += string(buf[max(0, n-5):n])
			tail = tail[max(0, len(tail)-5):]
		}
		io.WriteString(c, "250 stored\r\n")
		r.ReadLine()
		io.WriteString(c, "221 bye\r\n")
	})
	s.Timeout, s.Filing = 4*time.Second, 30*time.Second
	m := plain
	m.Attachments = []Attachment{{Name: "x.pdf", Data: make([]byte, 10<<20)}}
	start := time.Now()
	if err := s.Send(t.Context(), m); err != nil {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

// RFC 5322 allows 998 characters in a line. Servers cut or refuse longer ones.
func TestLinesStayShort(t *testing.T) {
	m := plain
	m.Subject = strings.Repeat("会员备注很长", 85)
	m.Attachments = []Attachment{{Name: strings.Repeat("授权书", 80) + ".pdf", Type: "application/pdf", Data: []byte("x")}}
	if err := m.Validate(); err != nil {
		t.Error(err)
	}
	for l := range strings.Lines(string(m.render(mail.Address{Address: "ix@example.net"}, "id", "b", time.Now()))) {
		if len(l) > 1000 {
			t.Errorf("%d bytes: %.60s", len(l), l)
		}
	}
}

// A server that takes a message and never confirms it may have delivered it.
// The caller must be able to tell, because every further attempt may be one
// more copy in somebody's mailbox.
func TestNeverConfirmed(t *testing.T) {
	t.Parallel()
	s := rude(t, func(c net.Conn, r *textproto.Reader) {
		polite(c, r)
		r.ReadDotLines()
		io.Copy(io.Discard, c)
	})
	s.Timeout, s.Filing = 5*time.Second, 300*time.Millisecond
	err := s.Send(t.Context(), plain)
	if !errors.Is(err, ErrUnsure) || !strings.Contains(err.Error(), "did not answer in time") {
		t.Error(err)
	}
	silent := rude(t, func(c net.Conn, r *textproto.Reader) { io.Copy(io.Discard, c) })
	silent.Timeout = 300 * time.Millisecond
	if err := silent.Send(t.Context(), plain); err == nil || errors.Is(err, ErrUnsure) || !strings.Contains(err.Error(), "did not answer in time") {
		t.Error(err)
	}
}
