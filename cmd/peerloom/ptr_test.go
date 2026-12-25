package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"peerloom/internal/api"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

// Without the right key somebody would have to enter the token for Cloudflare
// again, so a backup tries the key on it as well.
func TestBackupTriesTheTokenForCloudflare(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{1}, 32))
	other, _ := crypt.NewBox(bytes.Repeat([]byte{2}, 32))
	if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES ('ptr', json_object('ttl', 1, 'tokenEnc', ?))`, box.Seal(api.PTRTokenPlace, "token")); err != nil {
		t.Fatal(err)
	}
	for want, b := range map[int]*crypt.Box{1: box, 0: other} {
		if opened, all, err := tryKey(t.Context(), d, b); err != nil || opened != want || all != 1 {
			t.Errorf("opened %d of %d, want %d: %v", opened, all, want, err)
		}
	}
}
