package config

import (
	"bytes"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLookCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	t.Setenv("PEERLOOM_DATA", dir)
	t.Setenv("PEERLOOM_SECRET", "")
	if c, err := Look(); err != nil || c.Secret != nil || c.DataDir != dir {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("looking made the directory", err)
	}
	made, err := Load()
	if err != nil || len(made.Secret) != 32 {
		t.Fatalf("%+v %v", made, err)
	}
	if c, err := Look(); err != nil || !bytes.Equal(c.Secret, made.Secret) {
		t.Errorf("another key: %x %v", c.Secret, err)
	}
	if c, err := Load(); err != nil || !bytes.Equal(c.Secret, made.Secret) {
		t.Errorf("the key changed: %x %v", c.Secret, err)
	}
	if err := os.WriteFile(made.KeyPath(), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "the one in "+made.KeyPath()+" is not") {
		t.Errorf("a damaged key file: %v", err)
	}
	t.Setenv("PEERLOOM_SECRET", strings.Repeat("ab", 32))
	if c, err := Look(); err != nil || hex.EncodeToString(c.Secret) != strings.Repeat("ab", 32) {
		t.Errorf("the variable comes first: %x %v", c.Secret, err)
	}
}

// A database without its key starts, but not without a word.
func TestLostKeyIsReported(t *testing.T) {
	dir, log := t.TempDir(), &bytes.Buffer{}
	t.Setenv("PEERLOOM_DATA", dir)
	t.Setenv("PEERLOOM_SECRET", "")
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	c, err := Load()
	if err != nil || log.Len() > 0 {
		t.Fatalf("a new installation: %v %s", err, log)
	}
	for _, f := range []func() error{func() error { return os.WriteFile(c.DBPath(), nil, 0o600) }, func() error { return os.Remove(c.KeyPath()) }} {
		if err := f(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(); err != nil || !strings.Contains(log.String(), "no key") {
		t.Errorf("%v %s", err, log)
	}
}
