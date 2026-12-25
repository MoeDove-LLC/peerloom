package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
	"peerloom/internal/settings"
)

func TestInitCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PEERLOOM_DATA", dir)
	run := func(args ...string) (string, error) {
		c, out := initCommand(), &bytes.Buffer{}
		c.SetArgs(append([]string{"--exchange", "示例交换中心", "--username", "ada", "--email", "ada@example.net"}, args...))
		c.SetOut(out)
		err := c.ExecuteContext(t.Context())
		return out.String(), err
	}
	for _, wrong := range [][]string{{"--timezone", "Shanghai"}, {"--language", "de"}} {
		if out, err := run(wrong...); err == nil || !strings.Contains(err.Error(), wrong[1]) {
			t.Errorf("%v: %q %v", wrong, out, err)
		}
	}
	// The one that is a day ahead of UTC for most of the day.
	if out, err := run("--timezone", "Pacific/Kiritimati", "--language", "zh"); err != nil || !strings.Contains(out, "shown once") {
		t.Fatal(out, err)
	}
	if _, err := run(); err == nil {
		t.Error("a second operator was created")
	}
	d, err := db.Open(filepath.Join(dir, "peerloom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var joined, letters, own string
	if err := d.QueryRow(`SELECT (SELECT joined_on FROM members), (SELECT value ->> 'language' FROM settings WHERE key = 'exchange'), (SELECT prefs ->> 'language' FROM users)`).Scan(&joined, &letters, &own); err != nil {
		t.Fatal(err)
	}
	today, err := settings.Day(t.Context(), d, time.Now())
	if err != nil || today != time.Now().UTC().Add(14*time.Hour).Format(time.DateOnly) || joined != today || letters != "zh" || own != "zh" {
		t.Errorf("today %q joined %q letters %q operator %q: %v", today, joined, letters, own, err)
	}
}

// The settings page asks for a time zone until somebody has chosen one. The
// language alone chooses none, and UTC is a choice like any other.
func TestInitStoresWhatWasSaid(t *testing.T) {
	for want, args := range map[string][]string{`{"language":"zh"}`: {"--language", "zh"}, `{"timeZone":"UTC"}`: {"--timezone", "UTC"}, ``: nil} {
		dir := t.TempDir()
		t.Setenv("PEERLOOM_DATA", dir)
		c := initCommand()
		c.SetArgs(append([]string{"--exchange", "IX", "--username", "ada", "--email", "ada@example.net"}, args...))
		c.SetOut(&bytes.Buffer{})
		if err := c.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		d, err := db.Open(filepath.Join(dir, "peerloom.db"))
		if err != nil {
			t.Fatal(err)
		}
		var stored string
		err = d.QueryRow(`SELECT coalesce((SELECT value FROM settings WHERE key = 'exchange'), '')`).Scan(&stored)
		if d.Close(); err != nil || stored != want {
			t.Errorf("%v: stored %q, want %q %v", args, stored, want, err)
		}
	}
}
