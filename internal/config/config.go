// Package config loads process-level settings. Everything an operator would
// change at runtime lives in the database instead, so this stays small.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Addr    string         // listen address
	DataDir string         // database, uploads and the generated secret live here
	BaseURL string         // public URL, used in emails and cookies
	Secret  []byte         // key for signing and for encrypting stored credentials
	Proxies []netip.Prefix // reverse proxies whose X-Forwarded-For is believed
}

func (c Config) DBPath() string      { return filepath.Join(c.DataDir, "peerloom.db") }
func (c Config) TrafficPath() string { return filepath.Join(c.DataDir, "traffic.db") } // measurements, apart from the records
func (c Config) FilesDir() string    { return filepath.Join(c.DataDir, "files") }
func (c Config) KeyPath() string     { return filepath.Join(c.DataDir, "secret.key") } // not used while PEERLOOM_SECRET is set
func (c Config) SecureCookies() bool { return strings.HasPrefix(c.BaseURL, "https://") }

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// Load reads PEERLOOM_* variables. It creates the data directory and the key
// if they are not there yet.
func Load() (Config, error) {
	c, err := read()
	if err != nil {
		return c, err
	}
	if err := os.MkdirAll(c.FilesDir(), 0o700); err != nil {
		return c, fmt.Errorf("create data directory: %w", err)
	}
	if c.Secret, err = loadSecret(c.KeyPath()); errors.Is(err, os.ErrNotExist) {
		if _, e := os.Stat(c.DBPath()); e == nil {
			slog.Warn("there is a database but no key, so a new key is made; stored passwords stay closed until the old key is back", "key", c.KeyPath())
		}
		c.Secret, err = createSecret(c.KeyPath())
	}
	return c, err
}

// Look is Load for commands that must not create anything, because they may
// run with the wrong directory. Secret is nil when there is no key.
func Look() (Config, error) {
	c, err := read()
	if err != nil {
		return c, err
	}
	if c.Secret, err = loadSecret(c.KeyPath()); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return c, err
}

func read() (Config, error) {
	c := Config{
		Addr:    env("PEERLOOM_ADDR", "127.0.0.1:8080"),
		DataDir: env("PEERLOOM_DATA", "./data"),
	}
	c.BaseURL = strings.TrimRight(env("PEERLOOM_URL", "http://"+c.Addr), "/")
	for _, v := range strings.Split(env("PEERLOOM_TRUSTED_PROXIES", "127.0.0.0/8,::1/128"), ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(v))
		if err != nil {
			return c, fmt.Errorf("PEERLOOM_TRUSTED_PROXIES: %w", err)
		}
		c.Proxies = append(c.Proxies, p)
	}
	return c, nil
}

func loadSecret(path string) ([]byte, error) {
	raw, from := os.Getenv("PEERLOOM_SECRET"), "PEERLOOM_SECRET"
	if raw == "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read secret: %w", err)
		}
		raw, from = string(b), path
	}
	key, err := hex.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("the secret must be 64 hexadecimal characters, and the one in %s is not", from)
	}
	return key, nil
}

func createSecret(path string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// O_EXCL: never overwrite a key that encrypted data may depend on.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create secret: %w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(hex.EncodeToString(key) + "\n"); err != nil {
		return nil, err
	}
	return key, f.Sync()
}
