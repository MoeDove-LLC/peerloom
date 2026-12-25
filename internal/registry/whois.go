package registry

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Whois asks a server about an address or prefix and returns its answer as it
// came, but for characters that nobody can see. The end of a very long one is
// missing, which the last line shows.
func Whois(ctx context.Context, host string, port int, question string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	defer c.Close()
	if end, ok := ctx.Deadline(); ok {
		if err := c.SetDeadline(end); err != nil {
			return "", err
		}
	}
	if _, err := io.WriteString(c, question+"\r\n"); err != nil {
		return "", err
	}
	const largest = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(c, largest+1))
	if err != nil {
		return "", err
	}
	if len(raw) > largest {
		raw = append(raw[:largest], "\n…"...)
	}
	text := strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(string(raw), "?"))
	if text = strings.TrimSpace(text); text == "" {
		return "", errors.New("the server sent nothing")
	}
	return text + "\n", nil
}
