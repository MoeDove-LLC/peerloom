package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"peerloom/internal/cli"
	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/legacy"
	"peerloom/internal/traffic"
)

func importLegacyCommand() *cli.Command {
	var o legacy.Options
	c := &cli.Command{
		Use: "import-legacy", Short: "Copy an existing MySQL or MariaDB installation into an empty Peerloom database", Args: cli.NoArgs,
		Long: `Copy an existing MySQL or MariaDB installation into an empty Peerloom database.

The source is only read, in one consistent snapshot, so it can stay in use.
Either everything is stored or nothing is. Start with --dry-run: it prints the
same report and touches neither the source nor your data directory. Run the
import itself as the user the server runs as, so it can read what was stored:
the helper peerloom-run does that.

The source address holds a password. Set it as PEERLOOM_LEGACY_DSN instead of
--dsn to keep it out of the process list and the shell history. Its form is
user:password@tcp(host:3306)/database or user@unix(/path/to.sock)/database.`,
		Example: `  In a root shell, so that the helper passes the address on:
  read -rs PEERLOOM_LEGACY_DSN; export PEERLOOM_LEGACY_DSN
  peerloom-run import-legacy --files /srv/old-ixp --dry-run
  peerloom-run import-legacy --files /srv/old-ixp`,
		RunE: func(cmd *cli.Command, _ []string) error {
			if o.DSN = cmp.Or(o.DSN, os.Getenv("PEERLOOM_LEGACY_DSN")); o.DSN == "" {
				return errors.New("name the source with --dsn or PEERLOOM_LEGACY_DSN")
			}
			// Ctrl-C rolls back and removes the files copied so far.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			target := openReal
			if o.Dry {
				target = openScratch
			}
			d, files, key, done, err := target(ctx)
			if err != nil {
				return err
			}
			defer done()
			if o.Box, err = crypt.NewBox(key); err != nil {
				return err
			}
			o.DB, o.Into = d, files
			// A dry run keeps its measurements with the rest that is thrown away.
			measured := filepath.Join(files, "traffic.db")
			if !o.Dry {
				cfg, err := config.Load()
				if err != nil {
					return err
				}
				measured = cfg.TrafficPath()
			}
			if o.Traffic, err = traffic.Open(ctx, measured); err != nil {
				return err
			}
			defer o.Traffic.Close()
			report, err := legacy.Run(ctx, o)
			if report != nil && len(report.Tables) > 0 {
				err = errors.Join(err, report.Write(cmd.OutOrStdout()))
			}
			return err
		},
	}
	c.Flags().StringVar(&o.DSN, "dsn", "", "source, as user:password@tcp(host:3306)/database")
	c.Flags().StringVar(&o.Files, "files", "", "directory of the older installation, for documents and settings")
	c.Flags().StringVar(&o.Zone, "timezone", "", "time zone of the older system (default: from its settings, else UTC)")
	c.Flags().StringVar(&o.CA, "tls-ca", "", "certificate authority file; turns on TLS to the source")
	c.Flags().BoolVar(&o.Dry, "dry-run", false, "check everything and print the report, but keep nothing")
	return c
}

func openReal(ctx context.Context) (*sql.DB, string, []byte, func(), error) {
	cfg, d, err := setup(ctx)
	if err != nil {
		return nil, "", nil, nil, err
	}
	return d, cfg.FilesDir(), cfg.Secret, func() { d.Close() }, nil
}

// openScratch makes a database that is thrown away afterwards, sealed with a
// key nobody keeps.
func openScratch(ctx context.Context) (*sql.DB, string, []byte, func(), error) {
	dir, err := os.MkdirTemp("", "peerloom-dry-run-")
	if err != nil {
		return nil, "", nil, nil, err
	}
	d, err := db.Open(filepath.Join(dir, "peerloom.db"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", nil, nil, err
	}
	done := func() { d.Close(); os.RemoveAll(dir) }
	if _, err := db.Migrate(ctx, d); err != nil {
		done()
		return nil, "", nil, nil, err
	}
	return d, dir, []byte(crypt.RandomKey()), done, nil
}
