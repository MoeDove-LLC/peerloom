package registry

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// NamesSource is where the list of AS numbers is fetched from at first.
const NamesSource = "https://bgp.tools/asns.csv"

// largestNames and mostNames guard against a file that is not the list, and
// fewestNames against one from there that is cut off: about 120 000 networks
// have a name, in a file of 6 MB.
const (
	largestNames = 32 << 20
	mostNames    = 500_000
	fewestNames  = 50_000
)

// Name is what a list says about an AS number.
type Name struct {
	ASN     int64  `json:"asn"`
	Name    string `json:"name"`
	Class   string `json:"class"`   // such as Eyeball or Content; a word of whoever made the list
	Country string `json:"country"` // two letters, or empty
}

// ErrNames means that a file is no list of AS numbers.
var ErrNames = errors.New("this is not a list of AS numbers: its first line has to begin with asn,name,class,cc")

// ParseNames reads a list with the columns asn, name, class and cc. Lines that
// cannot be used are counted and left out.
func ParseNames(r io.Reader) (list []Name, skipped int, err error) {
	all := &io.LimitedReader{R: r, N: largestNames + 1}
	sc := bufio.NewScanner(all)
	sc.Buffer(nil, 1<<20)
	if !sc.Scan() {
		return nil, 0, errors.Join(ErrNames, sc.Err())
	}
	if head := fields(strings.TrimPrefix(sc.Text(), "\ufeff")); len(head) < 4 || !slices.Equal(head[:4], []string{"asn", "name", "class", "cc"}) {
		return nil, 0, ErrNames
	}
	seen := map[int64]bool{}
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		f := fields(sc.Text())
		if len(f) < 4 {
			skipped++
			continue
		}
		n, ok := number(f[0])
		x := Name{n, oneLine(f[1], 300), oneLine(f[2], 40), strings.ToUpper(oneLine(f[3], 40))}
		if !ok || x.Name == "" || seen[n] {
			skipped++
			continue
		}
		if len(x.Country) != 2 || strings.ContainsFunc(x.Country, func(r rune) bool { return r < 'A' || r > 'Z' }) {
			x.Country = ""
		}
		seen[n] = true
		if list = append(list, x); len(list) > mostNames {
			return nil, 0, fmt.Errorf("the list has more than %d names", mostNames)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	if all.N == 0 {
		return nil, 0, errTooLarge
	}
	if len(list) == 0 {
		return nil, 0, errors.New("the list names no AS number")
	}
	return list, skipped, nil
}

// fields splits a line at its commas. In quotes a comma is a character, and a
// quote is written twice or behind a backslash. Every record has one line, so a
// quote that is missing spoils no more than that.
func fields(line string) (out []string) {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(line); i++ {
		next := byte(0)
		if i+1 < len(line) {
			next = line[i+1]
		}
		switch c := line[i]; {
		case quoted && next == '"' && (c == '"' || c == '\\'):
			b.WriteByte('"')
			i++
		case c == '"' && (quoted || b.Len() == 0): // elsewhere it is part of a name
			quoted = !quoted
		case c == ',' && !quoted:
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	return append(out, b.String())
}

// oneLine takes from a text of others what would garble a page: line breaks,
// control characters, and marks that turn the direction of writing.
func oneLine(s string, most int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Bidi_Control, r):
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))), " ")
	if utf8.RuneCountInString(s) > most {
		s = string([]rune(s)[:most])
	}
	return s
}

// FetchNames downloads the list. The usual source asks for a contact, which is
// sent only when somebody has entered one. A list that has lost most of its
// names is taken for one that is cut off; a file that somebody hands over is not.
func (s *Service) FetchNames(ctx context.Context, address, contact string) ([]Name, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	body, err := s.get(ctx, address, contact, largestNames)
	if err != nil {
		return nil, 0, err
	}
	list, skipped, err := ParseNames(bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	var stored int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM as_names`).Scan(&stored); err != nil {
		return nil, 0, err
	}
	if address == NamesSource && len(list) < fewestNames || len(list) < stored/2 {
		return nil, 0, fmt.Errorf("the list has only %d names, and %d are stored, so it was not used", len(list), stored)
	}
	return list, skipped, nil
}

// get reads a file that somebody else publishes. A redirect is followed on the
// same host only, and only where a certificate proves which host that is:
// otherwise whoever runs the server could rename a machine inside the network
// of the exchange to it, and choose what this server asks there.
func (s *Service) get(ctx context.Context, address, contact string, largest int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	agent := "Peerloom"
	if contact != "" {
		agent += " (" + contact + ")"
	}
	req.Header.Set("User-Agent", agent)
	res, err := (&http.Client{Transport: s.HTTP, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if first := via[0].URL; len(via) > 3 || first.Scheme != "https" || r.URL.Scheme != "https" || r.URL.Host != first.Host {
			return http.ErrUseLastResponse
		}
		return nil
	}}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if to, err := res.Location(); err == nil {
			return nil, fmt.Errorf("%s, to %s", res.Status, to)
		}
		return nil, errors.New(res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(largest)+1))
	if err == nil && len(body) > largest {
		err = errTooLarge
	}
	return body, err
}

var errTooLarge = errors.New("the file is too large")

// NamesInfo says how old the stored list is.
type NamesInfo struct {
	Names   int    `json:"names"`
	At      string `json:"at"` // empty for a list that came with an import
	Source  string `json:"source"`
	Skipped int    `json:"skipped"`
}

func ReadNamesInfo(ctx context.Context, q Querier) (i NamesInfo, err error) {
	var raw string
	if err = q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM as_names), coalesce((SELECT value FROM settings WHERE key = 'as-names.read'), '{}')`).Scan(&i.Names, &raw); err != nil {
		return i, err
	}
	names := i.Names
	err = json.Unmarshal([]byte(raw), &i)
	i.Names = names
	return i, err
}

// StoreNames replaces the list. What is there already is read before, so that
// the transaction only writes the few lines that differ from last week.
func (s *Service) StoreNames(ctx context.Context, list []Name, skipped int, source string, log func(*sql.Tx) error) error {
	old := map[int64]Name{}
	rs, err := s.DB.QueryContext(ctx, `SELECT asn, name, class, country FROM as_names`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var x Name
		if err := rs.Scan(&x.ASN, &x.Name, &x.Class, &x.Country); err != nil {
			rs.Close()
			return err
		}
		old[x.ASN] = x
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil {
		return err
	}
	var changed []Name
	for _, x := range list {
		if old[x.ASN] != x {
			changed = append(changed, x)
		}
		delete(old, x.ASN)
	}
	note, err := json.Marshal(NamesInfo{At: s.now().Format(time.RFC3339), Source: source, Skipped: skipped})
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		gone, err := tx.PrepareContext(ctx, `DELETE FROM as_names WHERE asn = ?`)
		if err != nil {
			return err
		}
		defer gone.Close()
		for n := range old {
			if _, err := gone.ExecContext(ctx, n); err != nil {
				return err
			}
		}
		put, err := tx.PrepareContext(ctx, `INSERT INTO as_names (asn, name, class, country) VALUES (?1,?2,?3,?4) ON CONFLICT (asn) DO UPDATE SET name = ?2, class = ?3, country = ?4`)
		if err != nil {
			return err
		}
		defer put.Close()
		for _, x := range changed {
			if _, err := put.ExecContext(ctx, x.ASN, x.Name, x.Class, x.Country); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('as-names.read', ?1) ON CONFLICT (key) DO UPDATE SET value = ?1, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')`, string(note)); err != nil {
			return err
		}
		if log == nil {
			return nil
		}
		return log(tx)
	})
}
