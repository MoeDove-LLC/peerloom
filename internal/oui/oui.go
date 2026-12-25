// Package oui names the maker of a network card from the first six digits of
// its MAC address, using the list the IEEE publishes.
package oui

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Source is where the list is published.
const Source = "https://standards-oui.ieee.org/oui/oui.txt"

// MaxSize guards against a download that is not the list.
const MaxSize = 32 << 20

var line = regexp.MustCompile(`^\s*([0-9A-Fa-f]{6})\s+\(base 16\)\s+(\S.*?)\s*$`)

// Parse reads the published text and returns prefix to organisation.
func Parse(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if m := line.FindStringSubmatch(sc.Text()); m != nil && utf8.ValidString(m[2]) {
			out[strings.ToLower(m[1])] = m[2]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("the file holds no vendor prefixes")
	}
	return out, nil
}

// Save stores the list and the time of the update.
func Save(ctx context.Context, tx *sql.Tx, list map[string]string, replace bool) error {
	if err := Store(ctx, tx, list, replace); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('oui.updated', json_quote(?1)) ON CONFLICT (key) DO UPDATE SET value = json_quote(?1), updated_at = ?1`, time.Now().UTC().Format(time.RFC3339))
	return err
}

// Store saves the list. With replace, prefixes missing from it are removed.
func Store(ctx context.Context, tx *sql.Tx, list map[string]string, replace bool) error {
	if replace {
		if _, err := tx.ExecContext(ctx, `DELETE FROM oui`); err != nil {
			return err
		}
	}
	st, err := tx.PrepareContext(ctx, `INSERT INTO oui (prefix, organisation) VALUES (?1, ?2) ON CONFLICT (prefix) DO UPDATE SET organisation = ?2`)
	if err != nil {
		return err
	}
	defer st.Close()
	for prefix, name := range list {
		if _, err := st.ExecContext(ctx, prefix, name); err != nil {
			return err
		}
	}
	return nil
}

// Fetch downloads and parses the list.
func Fetch(ctx context.Context, url string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "peerloom")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the list server answered %s", res.Status)
	}
	return Parse(io.LimitReader(res.Body, MaxSize))
}
