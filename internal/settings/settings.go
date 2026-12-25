// Package settings stores what operators configure at run time. Each section
// is one row of the settings table holding a JSON object, so code that needs a
// section decodes it into its own struct with Read.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"peerloom/internal/country"
	"peerloom/internal/crypt"
	"peerloom/internal/httpx"
)

type Queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Value is a field together with what is stored for it.
type Value struct {
	Field
	Value any  `json:"value"` // the default when nothing is stored; null for a secret
	Set   bool `json:"set"`   // whether something is stored
}

type State struct {
	ID        string  `json:"id"`
	Fields    []Value `json:"fields"`
	UpdatedAt string  `json:"updatedAt"`
	UpdatedBy string  `json:"updatedBy"`
	Version   int64   `json:"version"` // counts changes; a save names the ones its form was opened with
}

// name is where the value sits in the section's row.
func (f Field) name() string {
	_, name, _ := strings.Cut(f.Key, ".")
	if f.Kind == Secret {
		name += "Enc"
	}
	return name
}

func find(key string) (Field, bool) {
	for _, s := range Catalogue {
		for _, f := range s.Fields {
			if f.Key == key {
				return f, true
			}
		}
	}
	return Field{}, false
}

func row(ctx context.Context, q Queryer, section string) (map[string]json.RawMessage, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, section).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("settings %s: %w", section, err)
	}
	return out, nil
}

// Read fills into, a pointer to a struct, with the section's defaults and then
// with what is stored. Secrets are left out; use OpenSecret.
func Read(ctx context.Context, q Queryer, section string, into any) error {
	stored, err := row(ctx, q, section)
	if err != nil {
		return err
	}
	all := map[string]any{}
	for _, s := range Catalogue {
		if s.ID != section {
			continue
		}
		for _, f := range s.Fields {
			if v, ok := stored[f.name()]; f.Kind == Secret {
				continue
			} else if ok {
				all[f.name()] = v
			} else {
				all[f.name()] = f.Default
			}
		}
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("settings %s: %w", section, err)
	}
	return nil
}

func place(key string) string { return "settings:" + strings.Replace(key, ".", ":", 1) }

// OpenSecret returns a secret in clear text, or "" when none is stored.
func OpenSecret(ctx context.Context, q Queryer, box *crypt.Box, key string) (string, error) {
	f, _ := find(key)
	section, _, _ := strings.Cut(key, ".")
	stored, err := row(ctx, q, section)
	if err != nil || stored[f.name()] == nil {
		return "", err
	}
	var sealed string
	if err := json.Unmarshal(stored[f.name()], &sealed); err != nil {
		return "", fmt.Errorf("settings %s: %w", key, err)
	}
	plain, err := box.Open(place(key), sealed)
	if err != nil {
		return "", fmt.Errorf("settings %s: %w", key, err)
	}
	return plain, nil
}

// All returns every section for the settings pages. Secrets only say whether
// one is stored.
func All(ctx context.Context, q Queryer) ([]State, error) {
	out := []State{}
	for _, s := range Catalogue {
		stored, err := row(ctx, q, s.ID)
		if err != nil {
			return nil, err
		}
		st := State{ID: s.ID, Fields: []Value{}, Version: 1} // as long as nothing is stored
		err = q.QueryRowContext(ctx, `SELECT s.updated_at, coalesce(u.username, s.updated_by_username, ''), s.version + 1 FROM settings s LEFT JOIN users u ON u.id = s.updated_by WHERE s.key = ?`, s.ID).Scan(&st.UpdatedAt, &st.UpdatedBy, &st.Version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		for _, f := range s.Fields {
			raw, ok := stored[f.name()]
			v := Value{Field: f, Value: f.Default, Set: ok}
			if ok && f.Kind != Secret {
				v.Value = raw
			}
			st.Fields = append(st.Fields, v)
		}
		out = append(out, st)
	}
	return out, nil
}

// Save applies changes keyed by "section.name". null puts a field back to its
// default, or clears a secret. The returned maps describe the change for the
// audit log and never hold a secret.
func Save(ctx context.Context, tx *sql.Tx, box *crypt.Box, user int64, changes map[string]json.RawMessage) (before, after map[string]any, err error) {
	bad, sections := map[string]string{}, map[string]map[string]json.RawMessage{}
	before, after = map[string]any{}, map[string]any{}
	for key, raw := range changes {
		f, ok := find(key)
		if !ok {
			bad[key] = "unknown"
			continue
		}
		section, _, _ := strings.Cut(key, ".")
		name := f.name()
		if sections[section] == nil {
			if sections[section], err = row(ctx, tx, section); err != nil {
				return nil, nil, err
			}
		}
		stored := sections[section]
		old, had := stored[name]
		if string(raw) == "null" || len(raw) == 0 {
			delete(stored, name)
		} else {
			v, code := f.check(raw)
			if code != "" {
				bad[key] = code
				continue
			}
			if f.Kind == Secret {
				v = box.Seal(place(key), v.(string))
			}
			if stored[name], err = json.Marshal(v); err != nil {
				return nil, nil, err
			}
		}
		if f.Kind == Secret {
			before[key], after[key] = map[bool]string{true: "set", false: "not set"}[had], "changed"
			if stored[name] == nil {
				after[key] = "not set"
			}
			continue
		}
		before[key], after[key] = f.Default, f.Default
		if had {
			before[key] = old
		}
		if v := stored[name]; v != nil {
			after[key] = v
		}
	}
	for _, s := range Catalogue {
		for _, f := range s.Fields {
			_, moved := changes[f.SentTo]
			_, given := changes[f.Key]
			stored := sections[s.ID]
			if f.SentTo == "" || !moved && !given || stored[f.name()] == nil {
				continue
			}
			target, _ := find(f.SentTo)
			to := target.Default
			if v := stored[target.name()]; v != nil {
				to = v
			}
			if !given && plain(before[f.SentTo]) != plain(after[f.SentTo]) {
				// Otherwise pointing the address at another server would hand it a
				// secret that nobody can read here.
				bad[f.Key] = "enter_again"
			} else if u, err := url.Parse(plain(to)); target.Kind == URL && (err != nil || u.Scheme != "https") {
				bad[f.SentTo] = "key_needs_https"
			}
		}
	}
	if len(bad) > 0 {
		return nil, nil, httpx.Invalid(bad)
	}
	for section, stored := range sections {
		b, err := json.Marshal(stored)
		if err != nil {
			return nil, nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1,?2,?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?2`, section, string(b), user); err != nil {
			return nil, nil, err
		}
	}
	return before, after, nil
}

// plain is a text as Save holds it: stored JSON or a default from the catalogue.
func plain(v any) (s string) {
	if raw, ok := v.(json.RawMessage); ok {
		_ = json.Unmarshal(raw, &s)
		return s
	}
	s, _ = v.(string)
	return s
}

// check returns the value in its stored form, or a code saying what is wrong.
func (f Field) check(raw json.RawMessage) (any, string) {
	decode := func(v any) bool { return json.Unmarshal(raw, v) == nil }
	switch f.Kind {
	case Bool:
		var v bool
		if !decode(&v) {
			return nil, "type"
		}
		return v, ""
	case Int:
		var v int
		if !decode(&v) {
			return nil, "type"
		}
		if v < f.Min || v > f.Max {
			return nil, "range"
		}
		return v, ""
	case Choice:
		var v string
		if !decode(&v) {
			return nil, "type"
		}
		if !slices.Contains(f.Options, v) {
			return nil, "choice"
		}
		return v, ""
	case List, Choices, Emails:
		var v []string
		if !decode(&v) {
			return nil, "type"
		}
		out := []string{}
		for _, s := range v {
			s = strings.TrimSpace(s)
			if f.Kind == Choices && !slices.Contains(f.Options, s) || !clean(s) || utf8.RuneCountInString(s) > 100 && f.Kind != Emails || len(s) > 254 {
				return nil, "choice"
			}
			if a, err := mail.ParseAddress(s); f.Kind == Emails && s != "" && (err != nil || a.Address != s) {
				return nil, "email"
			}
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if len(out) > f.Max {
			return nil, "too_long"
		}
		return out, ""
	case ASNs:
		var v []uint32
		if !decode(&v) || slices.Contains(v, 0) {
			return nil, "asn"
		}
		v = append([]uint32{}, v...)
		slices.Sort(v)
		if v = slices.Compact(v); len(v) > f.Max {
			return nil, "too_long"
		}
		return v, ""
	case Numbers:
		var v []int
		if !decode(&v) {
			return nil, "type"
		}
		v = append([]int{}, v...)
		slices.Sort(v)
		if v = slices.Compact(v); len(v) > 100 {
			return nil, "too_long"
		}
		if len(v) > 0 && (v[0] < f.Min || v[len(v)-1] > f.Max) {
			return nil, "range"
		}
		return v, ""
	}
	var v string
	if !decode(&v) {
		return nil, "type"
	}
	v = strings.TrimSpace(v) // secrets too: they are keys that are copied from somewhere
	switch {
	case !clean(v):
		return nil, "characters"
	case f.Max > 0 && utf8.RuneCountInString(v) > f.Max:
		return nil, "too_long"
	case v == "" && f.Kind == Secret:
		return nil, "required"
	case f.Kind == TimeZone && !KnownZone(v):
		return nil, "timezone"
	case v == "":
		return v, ""
	}
	switch f.Kind {
	case Email:
		if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
			return nil, "email"
		}
		if !FullDomain(v) {
			return nil, "email_domain"
		}
	case URL:
		bare := !strings.Contains(v, "://")
		if bare {
			v = "https://" + v // people tend to leave it out
		}
		if u, err := url.Parse(v); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || bare && !strings.Contains(u.Hostname(), ".") {
			return nil, "url"
		}
	case Country:
		if v = strings.ToUpper(v); !country.Known(v) {
			return nil, "country"
		}
	case Host:
		v = strings.ToLower(v)
		if ip, err := netip.ParseAddr(v); err == nil && ip.Zone() == "" {
			v = ip.String()
		} else if !hostForm.MatchString(v) {
			return nil, "host"
		}
	}
	return v, ""
}

var hostForm = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// FullDomain says whether a mail address can work from elsewhere. Members write
// to those of the exchange, so a name that only its own network knows is a
// typing mistake.
func FullDomain(address string) bool {
	return strings.Contains(strings.Trim(address[strings.LastIndexByte(address, '@')+1:], "."), ".")
}

func clean(s string) bool { return !strings.ContainsFunc(s, unicode.IsControl) }
