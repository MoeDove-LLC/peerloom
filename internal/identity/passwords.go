package identity

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"peerloom/internal/settings"
)

// CheckPassword applies every rule for new passwords: the ones that need no
// more than the password, and the comparison with leaked passwords when it is
// switched on. It returns a field code, or nothing when the password is fine.
func (s *Service) CheckPassword(ctx context.Context, password string, about ...string) (string, error) {
	if code := CheckNewPassword(password, about...); code != "" {
		return code, nil
	}
	x, err := settings.ReadExchange(ctx, s.DB)
	if err != nil {
		return "", err
	}
	if mostlyNames(password, x.SiteName, x.LegalName, x.OrgName) {
		return "has_exchange", nil
	}
	var on struct {
		LeakCheck bool
		LeakURL   string
	}
	if err := settings.Read(ctx, s.DB, "security", &on); err != nil || !on.LeakCheck {
		return "", err
	}
	known, err := leaked(ctx, on.LeakURL, password)
	if err != nil {
		// Nobody should be stuck with an old password because another service
		// is away. The error holds neither the password nor its hash.
		slog.WarnContext(ctx, "new password not compared with leaked ones", "err", err)
	}
	if known {
		return "leaked", nil
	}
	return "", nil
}

// letters keeps what counts when "Example-IX" and "example ix" are the same.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// mostlyNames reports whether little is left of a password without the name of
// the exchange, which every guesser tries first.
func mostlyNames(password string, names ...string) bool {
	plain := letters(password)
	rest := plain
	for _, name := range append(names, "Peerloom") {
		for _, part := range append([]string{name}, strings.Fields(name)...) {
			if part = letters(part); len(part) >= 3 {
				rest = strings.ReplaceAll(rest, part, "")
			}
		}
	}
	return rest != plain && utf8.RuneCountInString(rest) < 8
}

const leakPrefix = 5 // characters of the hash that leave this server

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// leaked asks a service in the style of "Pwned Passwords". It is told the
// first five characters of the SHA-1 hash and answers with the rest of every
// hash that starts so; the comparison happens here.
func leaked(ctx context.Context, base, password string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	hash := sha1Hex(password)
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/"+hash[:leakPrefix], nil)
	if err != nil {
		return false, errors.New("the address of the service is not valid")
	}
	r.Header.Set("Add-Padding", "true") // hides the size of the answer from the network
	r.Header.Set("User-Agent", "password-check")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(r)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // leaves out the address with the start of the hash
		}
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, fmt.Errorf("the service answered with status %d", res.StatusCode)
	}
	lines := bufio.NewScanner(io.LimitReader(res.Body, 4<<20))
	seen := false
	for lines.Scan() {
		rest, count, ok := strings.Cut(strings.TrimSpace(lines.Text()), ":")
		if !ok || len(rest) != len(hash)-leakPrefix {
			return false, errors.New("the service answered with something else than a list of hashes")
		}
		seen = true
		if strings.EqualFold(rest, hash[leakPrefix:]) && count != "0" { // zero marks padding
			return true, nil
		}
	}
	if err := lines.Err(); err != nil {
		return false, err
	}
	if !seen {
		return false, errors.New("the service sent an empty answer")
	}
	return false, nil
}
