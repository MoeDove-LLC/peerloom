package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/crc32"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
)

// A key reads prefix_identifier_secret+checksum. The checksum catches typing
// mistakes without a database lookup and lets secret scanners spot leaks.
const (
	keyPrefix    = "plm"
	legacyPrefix = "ixpm" // keys issued by the system this data may come from
	idLen        = 12
	secretLen    = 32
	sumLen       = 6
	alphabet     = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

func random(n int) (string, error) {
	out := make([]byte, 0, n)
	buf := make([]byte, n*2)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			// 248 is the largest multiple of 62 below 256; more would be biased.
			if b < 248 && len(out) < n {
				out = append(out, alphabet[b%62])
			}
		}
	}
	return string(out), nil
}

func checksum(s string) string {
	n := crc32.ChecksumIEEE([]byte(s))
	out := []byte("000000")
	for i := sumLen - 1; n > 0; i-- {
		out[i] = alphabet[n%62]
		n /= 62
	}
	return string(out)
}

func splitKey(token string) (id, secret string, ok bool) {
	part := strings.Split(token, "_")
	if len(part) != 3 || !slices.Contains([]string{keyPrefix, legacyPrefix}, part[0]) || len(part[1]) != idLen || len(part[2]) != secretLen+sumLen {
		return "", "", false
	}
	body := token[:len(token)-sumLen]
	return part[1], part[2][:secretLen], subtle.ConstantTimeCompare([]byte(checksum(body)), []byte(token[len(token)-sumLen:])) == 1
}

// CreateKey returns the full key, which is never stored and cannot be shown
// again. The key acts for one membership, whatever the user does in a browser.
func (s *Service) CreateKey(ctx context.Context, membership int64, description string, expires time.Time, networks []netip.Prefix) (string, error) {
	id, err := random(idLen)
	if err != nil {
		return "", err
	}
	secret, err := random(secretLen)
	if err != nil {
		return "", err
	}
	if networks == nil {
		networks = []netip.Prefix{}
	}
	nets, err := json.Marshal(networks)
	if err != nil {
		return "", err
	}
	body := keyPrefix + "_" + id + "_" + secret
	_, err = s.DB.ExecContext(ctx, `INSERT INTO api_keys (membership_id, identifier, digest, description, allowed_networks, expires_at) VALUES (?,?,?,?,?,?)`,
		membership, id, auth.Digest(secret), description, string(nets), stamp(expires))
	return body + checksum(body), err
}

var errKey = &httpx.Error{Status: 401, Code: "bad_api_key", Message: "Invalid credentials"}

func (s *Service) ResolveKey(ctx context.Context, token, ip string) (*Principal, error) {
	id, secret, ok := splitKey(token)
	if !ok {
		id, secret, ok = OldKey(token)
	}
	if !ok {
		return nil, errKey
	}
	now := s.now()
	var key int64
	var digest, nets string
	var used sql.NullString
	p := &Principal{}
	err := s.DB.QueryRowContext(ctx, `SELECT k.id, k.digest, k.allowed_networks, k.last_used_at, u.id, u.username, u.name, m.id, m.display_name, ms.role
		FROM api_keys k JOIN memberships ms ON ms.id = k.membership_id JOIN users u ON u.id = ms.user_id JOIN members m ON m.id = ms.member_id
		WHERE k.identifier = ? AND k.expires_at > ? AND u.disabled = 0 AND `+activeMember, id, stamp(now), stamp(now)).
		Scan(&key, &digest, &nets, &used, &p.UserID, &p.Username, &p.Name, &p.MemberID, &p.MemberName, &p.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errKey
	}
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(auth.Digest(secret)), []byte(digest)) != 1 {
		return nil, errKey
	}
	var allowed []netip.Prefix
	if err := json.Unmarshal([]byte(nets), &allowed); err != nil {
		return nil, err
	}
	if len(allowed) > 0 {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !slices.ContainsFunc(allowed, func(n netip.Prefix) bool { return n.Contains(addr) }) {
			return nil, &httpx.Error{Status: 403, Code: "network_not_allowed", Message: "This API key may not be used from " + ip}
		}
	}
	if used.String < stamp(now.Add(-time.Minute)) {
		if _, err := s.DB.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, stamp(now), ip, key); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// errKeyNotHere answers a key, right or wrong, where LoadKey is not used.
var errKeyNotHere = &httpx.Error{Status: 403, Code: "key_not_here", Message: "API keys do not work at this address. The page of your API keys lists those where they do"}

func sentKey(r *http.Request) string {
	token := r.Header.Get("X-IXP-Manager-API-Key")
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && token == "" {
		token = v
	}
	return token
}

// SentKey reports whether a request carries an API key, right or wrong.
func SentKey(r *http.Request) bool { return sentKey(r) != "" }

// LoadKey accepts a key where scripts are expected. A key that was sent but is
// wrong is always an error, never a fall-back to anonymous access.
func (h *HTTP) LoadKey(next http.Handler) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if token := sentKey(r); token != "" {
			p, err := h.ResolveKey(r.Context(), strings.TrimSpace(token), h.ClientIP(r))
			if err != nil {
				return err
			}
			r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, p))
		}
		next.ServeHTTP(w, r)
		return nil
	})
}
