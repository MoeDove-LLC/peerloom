package mail

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	StartTLS = "starttls" // plain connection that must be upgraded before anything is sent
	TLS      = "tls"      // encrypted from the first byte
	Plain    = "none"     // only for a relay on this machine
)

// Config is one SMTP server and the address mail comes from.
type Config struct {
	Host, Security        string
	Port                  int
	Username, Password    string
	FromName, FromAddress string
}

// Check returns field codes for the settings form.
func (c Config) Check() map[string]string {
	bad := map[string]string{}
	host := c.Host
	switch {
	case host == "":
		bad["host"] = "required"
	case len(host) > 253 || strings.ContainsAny(host, " /@\\") || headerSafe(host) != nil || (strings.Contains(host, ":") && net.ParseIP(host) == nil):
		bad["host"] = "invalid"
	}
	if c.Port < 1 || c.Port > 65535 {
		bad["port"] = "invalid"
	}
	switch c.Security {
	case StartTLS, TLS:
	case Plain:
		if !loopback(host) {
			bad["security"] = "loopback_only"
		} else if c.Username != "" {
			bad["username"] = "needs_encryption"
		}
	default:
		bad["security"] = "invalid"
	}
	if headerSafe(c.Username) != nil || len(c.Username) > 255 {
		bad["username"] = "invalid"
	}
	if headerSafe(c.Password) != nil || len(c.Password) > 1024 {
		bad["password"] = "invalid"
	}
	if c.FromAddress == "" {
		bad["fromAddress"] = "required"
	} else if address(c.FromAddress) != nil {
		bad["fromAddress"] = "email"
	}
	if headerSafe(c.FromName) != nil || len(c.FromName) > 255 {
		bad["fromName"] = "invalid"
	}
	return bad
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// SMTP delivers through one server. The zero Timeout means a minute for the
// conversation up to the message, and a minute for each piece of the message:
// large files may take their time as long as they move, though never more than
// Longest. The answer to the message may take longer than that: whoever hangs
// up while the server is still filing a message sends it twice.
type SMTP struct {
	Config
	Timeout time.Duration
	Filing  time.Duration // two minutes when zero
	Now     func() time.Time
	roots   *x509.CertPool // tests trust their own certificate
}

// Longest is the time after which the last piece of a message must have begun.
const Longest = 4 * time.Minute

// ErrUnsure means that the server took the whole message but never confirmed
// it. It may have delivered it all the same.
var ErrUnsure = errors.New("the server took the message but did not confirm it")

type silence struct{}

func (silence) Error() string { return "the server did not answer in time" }
func (silence) Unwrap() error { return context.DeadlineExceeded }

func (s *SMTP) Send(ctx context.Context, m Message) error {
	if err := m.Validate(); err != nil {
		return &Refusal{Permanent: true, Err: err}
	}
	if bad := s.Check(); len(bad) > 0 {
		return fmt.Errorf("mail settings are not valid: %v", bad)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	pause, start := cmp.Or(max(s.Timeout, 0), time.Minute), time.Now()
	limit := time.AfterFunc(pause, func() { cancel(context.DeadlineExceeded) })
	defer limit.Stop()
	moving := func() {
		if time.Since(start) < Longest {
			limit.Reset(pause)
		}
	}
	complete := false
	if err := s.deliver(ctx, m, moving, func() { complete = true; limit.Reset(cmp.Or(max(s.Filing, 0), 2*time.Minute)) }); err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = silence{}
		}
		if answer := (*textproto.Error)(nil); complete && !errors.As(err, &answer) {
			err = fmt.Errorf("%w: %w", ErrUnsure, err)
		}
		return fmt.Errorf("mail server %s: %w", s.Host, err)
	}
	return nil
}

// about marks the server's answers that concern this message alone. Lost
// connections, "service not available" and "sign in first" concern them all.
func about(err error) error {
	var answer *textproto.Error
	if errors.As(err, &answer) && answer.Code != 421 && answer.Code != 530 && answer.Code != 535 {
		return &Refusal{Permanent: answer.Code >= 500, Err: err}
	}
	return err
}

// shortConn ends the conversation with a server that will not stop talking.
type shortConn struct {
	net.Conn
	left int
}

func (c *shortConn) Read(b []byte) (int, error) {
	if c.left <= 0 {
		return 0, errors.New("the server sends far more than a mail server would")
	}
	n, err := c.Conn.Read(b[:min(len(b), c.left)])
	c.left -= n
	return n, err
}

func (s *SMTP) deliver(ctx context.Context, m Message, moving, written func()) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	// net/smtp knows nothing of contexts; closing the connection ends any wait.
	conn = &shortConn{conn, 1 << 20}
	raw := conn // conn itself may change below, while time runs out
	defer context.AfterFunc(ctx, func() { raw.Close() })()
	secure := &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12, RootCAs: s.roots}
	if s.Security == TLS {
		encrypted := tls.Client(conn, secure)
		if err := encrypted.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = encrypted
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello(helo()); err != nil {
		return err
	}
	if s.Security == StartTLS {
		// Carrying on in clear would let anyone on the path switch TLS off.
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the server does not offer STARTTLS")
		}
		if err := c.StartTLS(secure); err != nil {
			return err
		}
	}
	if s.Username != "" {
		if err := s.login(c); err != nil {
			return err
		}
	}
	if err := c.Mail(s.FromAddress); err != nil {
		return err
	}
	for _, to := range m.recipients() {
		if err := c.Rcpt(to); err != nil {
			return about(fmt.Errorf("recipient refused: %w", err))
		}
	}
	w, err := c.Data()
	if err != nil {
		return about(err)
	}
	id, at := cmp.Or(m.ID, rand.Text()), m.Date
	if at.IsZero() {
		at = time.Now()
		if s.Now != nil {
			at = s.Now()
		}
	}
	domain := s.FromAddress[strings.LastIndex(s.FromAddress, "@")+1:]
	from := mail.Address{Name: s.FromName, Address: s.FromAddress}
	for piece := range slices.Chunk(m.render(from, id+"@"+domain, "=_"+id, at), 64<<10) {
		if _, err := w.Write(piece); err != nil {
			return err
		}
		moving()
	}
	written()
	if err := w.Close(); err != nil {
		return about(err)
	}
	// The message is accepted by now; a rude goodbye does not undo that, and
	// nobody should wait for one.
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_ = c.Quit()
	return nil
}

func (s *SMTP) login(c *smtp.Client) error {
	ok, methods := c.Extension("AUTH")
	if !ok {
		return errors.New("the server does not accept a username and password")
	}
	var auth smtp.Auth = smtp.PlainAuth("", s.Username, s.Password, s.Host)
	if offered := strings.Fields(strings.ToUpper(methods)); !slices.Contains(offered, "PLAIN") && slices.Contains(offered, "LOGIN") {
		auth = &loginAuth{s.Username, s.Password}
	}
	return c.Auth(auth)
}

// loginAuth is the LOGIN method, which some hosted servers offer alone.
type loginAuth struct{ username, password string }

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("refusing to send a password over an unencrypted connection")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(prompt []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(prompt))) {
	case "username:":
		return []byte(a.username), nil
	case "password:":
		return []byte(a.password), nil
	}
	return nil, errors.New("the server asked an unknown question during sign-in")
}

func helo() string {
	if h, err := os.Hostname(); err == nil && h != "" && headerSafe(h) == nil && !strings.ContainsAny(h, " ") {
		return h
	}
	return "localhost"
}
