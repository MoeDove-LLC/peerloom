// Package mail sends plain-text messages through the exchange's SMTP server.
package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Attachment struct {
	Name, Type string
	Data       []byte
}

type Message struct {
	To, Cc        []string
	Subject, Text string
	Attachments   []Attachment
	// ReplyTo is set when a person wrote the message through this server.
	// Answers then go to that person, and it does not count as automatic mail.
	ReplyTo string
	// Only limits delivery to one of the people named above, for senders that
	// hand a message to each mailbox by itself.
	Only string
	// ID and Date stay the same when a message is tried again, so that a
	// receiver who got it twice can tell. They are made up when empty.
	ID   string
	Date time.Time
	// Plain is for programs that act on what they read. They may not decode it,
	// so ASCII stays as it is, and may not answer mail that calls itself automatic.
	Plain bool
}

func (m Message) recipients() []string {
	if m.Only != "" {
		return []string{m.Only}
	}
	return append(slices.Clone(m.To), m.Cc...)
}

type Sender interface {
	Send(context.Context, Message) error
}

// Refusal is a mail server's answer about one message or one address, as
// opposed to trouble with reaching the server or signing in to it.
type Refusal struct {
	Permanent bool // asking again would get the same answer
	Err       error
}

func (r *Refusal) Error() string { return r.Err.Error() }
func (r *Refusal) Unwrap() error { return r.Err }

var (
	// ErrNotConfigured means nobody has entered an SMTP server yet.
	ErrNotConfigured = errors.New("mail is not configured")
	// ErrHeader means a value would have added or broken a message header.
	ErrHeader = errors.New("mail header contains a control character")
)

// headerSafe refuses rather than strips: a line break in a subject or address
// is an attack or a bug, and neither should be sent in a cleaned-up form.
func headerSafe(values ...string) error {
	for _, v := range values {
		if !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
			return ErrHeader
		}
	}
	return nil
}

func address(v string) error {
	if err := headerSafe(v); err != nil {
		return err
	}
	if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
		return fmt.Errorf("%q is not a mail address", v)
	}
	return nil
}

// Validate reports what makes a message unfit to send.
func (m Message) Validate() error {
	if len(m.To) == 0 {
		return errors.New("mail has no recipient")
	}
	for _, to := range append(m.recipients(), append(slices.Clone(m.To), m.Cc...)...) {
		if err := address(to); err != nil {
			return err
		}
	}
	if m.ReplyTo != "" {
		if err := address(m.ReplyTo); err != nil {
			return err
		}
	}
	if strings.TrimSpace(m.Subject) == "" {
		return errors.New("mail has no subject")
	}
	if err := headerSafe(m.Subject); err != nil {
		return err
	}
	// A header line may hold 998 bytes. Other scripts are spread over several.
	if len(m.Subject) > 900 && !foreign(m.Subject) {
		return errors.New("mail subject is too long")
	}
	for _, a := range m.Attachments {
		if err := headerSafe(a.Name, a.Type); err != nil {
			return err
		}
		if a.Name == "" {
			return errors.New("attachment has no name")
		}
		if _, _, err := mime.ParseMediaType(a.Type); a.Type != "" && err != nil {
			return fmt.Errorf("attachment %q: %w", a.Name, err)
		}
	}
	return nil
}

// render builds the message as it goes over the wire.
func (m Message) render(from mail.Address, id, boundary string, at time.Time) []byte {
	var b strings.Builder
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	people := func(k string, list []string) {
		out := make([]string, len(list))
		for i, v := range list {
			out[i] = (&mail.Address{Address: v}).String()
		}
		header(k, strings.Join(out, ",\r\n "))
	}
	header("From", from.String())
	people("To", m.To)
	if len(m.Cc) > 0 {
		people("Cc", m.Cc)
	}
	header("Subject", subject(m.Subject))
	header("Date", at.Format(time.RFC1123Z))
	header("Message-ID", "<"+id+">")
	header("MIME-Version", "1.0")
	if m.ReplyTo != "" {
		header("Reply-To", (&mail.Address{Address: m.ReplyTo}).String())
	} else if !m.Plain {
		header("Auto-Submitted", "auto-generated")
	}
	if len(m.Attachments) == 0 && m.Plain {
		header("Content-Type", "text/plain; charset=utf-8")
		header("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		w := quotedprintable.NewWriter(&b)
		w.Write([]byte(lines(m.Text)))
		w.Close()
		return []byte(b.String())
	}
	if len(m.Attachments) == 0 {
		part(&b, `text/plain; charset=utf-8`, "", []byte(lines(m.Text)))
		return []byte(b.String())
	}
	header("Content-Type", `multipart/mixed; boundary="`+boundary+`"`)
	b.WriteString("\r\n--" + boundary + "\r\n")
	part(&b, `text/plain; charset=utf-8`, "", []byte(lines(m.Text)))
	for _, a := range m.Attachments {
		kind := a.Type
		if kind == "" {
			kind = "application/octet-stream"
		}
		b.WriteString("--" + boundary + "\r\n")
		part(&b, kind, disposition(a.Name), a.Data)
	}
	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}

// part always uses base64, which survives relays that rewrap or strip bytes.
func part(b *strings.Builder, kind, disposition string, data []byte) {
	b.WriteString("Content-Type: " + kind + "\r\nContent-Transfer-Encoding: base64\r\n")
	if disposition != "" {
		b.WriteString("Content-Disposition: " + disposition + "\r\n")
	}
	b.WriteString("\r\n")
	for text := base64.StdEncoding.EncodeToString(data); text != ""; {
		n := min(76, len(text))
		b.WriteString(text[:n] + "\r\n")
		text = text[n:]
	}
}

// disposition shortens a name that does not fit on one line, but keeps its end,
// which says what kind of file it is.
func disposition(name string) string {
	out := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if r := []rune(name); len(out) > 900 && len(r) > 60 {
		return disposition(string(r[:40]) + "…" + string(r[len(r)-12:]))
	}
	return out
}

func lines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

func foreign(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
}

// subject encodes other scripts in pieces of at most 42 bytes, each on its own
// line, because a line holding an encoded word may not pass 76 characters.
func subject(s string) string {
	if !foreign(s) {
		return s
	}
	var words []string
	piece := ""
	// Every piece is encoded, even one that is plain ASCII: the space between
	// two encoded words is dropped on reading, any other space is kept.
	flush := func() {
		words, piece = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString([]byte(piece))+"?="), ""
	}
	for _, r := range s {
		if len(piece)+utf8.RuneLen(r) > 42 {
			flush()
		}
		piece += string(r)
	}
	flush()
	return strings.Join(words, "\r\n ")
}

// Recorder keeps messages instead of sending them. Tests use it to see what
// would have gone out; it refuses the same messages as the real sender.
type Recorder struct {
	Err  error // returned by Send when set
	mu   sync.Mutex
	sent []Message
}

func (r *Recorder) Send(_ context.Context, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Err != nil {
		return r.Err
	}
	if err := m.Validate(); err != nil {
		return &Refusal{Permanent: true, Err: err}
	}
	r.sent = append(r.sent, m)
	return nil
}

// Ready is false after Fail(ErrNotConfigured), like a server nobody set up.
func (r *Recorder) Ready(context.Context, Querier) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if errors.Is(r.Err, ErrNotConfigured) {
		return r.Err
	}
	return nil
}

// Sent returns a copy, so a test can look while a request is still running.
func (r *Recorder) Sent() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.sent...)
}

func (r *Recorder) Fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Err = err
}

func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = nil
}
