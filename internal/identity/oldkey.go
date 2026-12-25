package identity

import (
	"strings"

	"peerloom/internal/auth"
)

// OldKey maps a key without prefix, identifier or checksum to the identifier
// it is stored under. The system this data may come from kept such keys as
// readable text; the importer stores a digest and derives the identifier from
// it, so the lookup works like that of any other key.
func OldKey(token string) (id, secret string, ok bool) {
	// Those keys were 48 random characters. A short one could be guessed.
	if len(token) < 32 || len(token) > 255 || strings.HasPrefix(token, keyPrefix+"_") || strings.HasPrefix(token, legacyPrefix+"_") {
		return "", "", false
	}
	return "old-" + auth.Digest(token)[:16], token, true
}
