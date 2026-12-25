package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	"peerloom/internal/config"
	"peerloom/internal/crypt"
)

// existing opens the database of an installation that is there already. Without
// the settings of the service, a command looks in the wrong directory. It must
// say so and not leave an empty database and a new key there.
func existing(ctx context.Context) (config.Config, *sql.DB, error) {
	cfg, err := config.Look()
	if err == nil {
		err = hasDatabase(cfg)
	}
	if err != nil {
		return cfg, nil, err
	}
	d, err := openDatabase(ctx, cfg)
	return cfg, d, err
}

func hasDatabase(cfg config.Config) error {
	_, err := os.Stat(cfg.DBPath())
	switch {
	case !errors.Is(err, os.ErrNotExist): // nil, or one that may not be read
		return err
	case os.Getenv("PEERLOOM_DATA") != "":
		return fmt.Errorf("there is no database here (%w); PEERLOOM_DATA has to name the data directory of the server", err)
	}
	command := "sudo peerloom-run"
	for _, a := range os.Args[1:] {
		command += " " + quoted(a)
	}
	return fmt.Errorf("there is no database here (%w). On a server set up by the guide, the command is: %s", err, command)
}

// quoted writes an argument the way a shell has to be given it.
func quoted(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("-_./:=@%+,", c)
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// boxOf needs the key that is there. Another one would open nothing.
func boxOf(cfg config.Config) (*crypt.Box, error) {
	if cfg.Secret == nil {
		return nil, fmt.Errorf("there is no key at %s, and PEERLOOM_SECRET is not set", cfg.KeyPath())
	}
	return crypt.NewBox(cfg.Secret)
}
