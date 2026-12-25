// Peerloom: management platform for Internet exchange points.
// SPDX-License-Identifier: GPL-2.0-only
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"peerloom"
	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/server"
	"peerloom/internal/snmp"
	"peerloom/internal/traffic"
	"peerloom/web"
)

func main() {
	if err := commands().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func commands() *cli.Command {
	root := &cli.Command{Use: "peerloom", Short: "Management platform for Internet exchange points", Version: version(),
		Long: `Management platform for Internet exchange points

On a server set up by the guide, write "sudo peerloom-run" instead of
"peerloom", or a command looks for its database in the wrong place.`}
	root.AddCommand(
		&cli.Command{Use: "serve", Short: "Run the web server", Args: cli.NoArgs, RunE: serve},
		&cli.Command{Use: "migrate", Short: "Apply pending database migrations", Args: cli.NoArgs, RunE: func(cmd *cli.Command, _ []string) error {
			_, d, err := setup(cmd.Context())
			if err != nil {
				return err
			}
			return d.Close()
		}},
		&cli.Command{Use: "licenses", Short: "Print the licences of Peerloom and of everything in it", Args: cli.NoArgs, RunE: func(cmd *cli.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), peerloom.Licenses())
			return err
		}},
	)
	root.AddCommand(initCommand(), importLegacyCommand(), backupCommand(), userCommand(), irrCommand(), patchCommand(), sessionsCommand(), reportCommand())
	root.AddCommand(networkCommands()...)
	root.AddCommand(portsCommands()...)
	root.AddCommand(routerCommand(), logosCommand())
	root.AddCommand(mailingListCommand())
	root.AddCommand(registryCommand())
	root.AddCommand(mrtgCommand())
	root.AddCommand(atlasCommand())
	root.AddCommand(importTrafficCommand())
	root.AddCommand(latencyCommands()...)
	root.AddCommand(ptrCommand())
	return root
}

// version names the release this program was built from, as far as Go knows it.
func version() string {
	v, date := api.Build()
	if date != "" {
		v += ", source of " + date
	}
	return v
}

// setup makes the data directory where there is none. Commands that need what
// is there already use existing.
func setup(ctx context.Context) (config.Config, *sql.DB, error) {
	cfg, err := config.Load()
	if err != nil {
		return cfg, nil, err
	}
	d, err := openDatabase(ctx, cfg)
	return cfg, d, err
}

func openDatabase(ctx context.Context, cfg config.Config) (*sql.DB, error) {
	d, err := db.Open(cfg.DBPath())
	if err != nil {
		return nil, err
	}
	applied, err := db.Migrate(ctx, d)
	if err != nil {
		d.Close()
		return nil, err
	}
	if len(applied) > 0 {
		slog.Info("database migrated", "applied", applied)
	}
	return d, nil
}

func serve(cmd *cli.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, d, err := setup(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	box, err := crypt.NewBox(cfg.Secret)
	if err != nil {
		return err
	}
	if err := snmp.SeedVendors(ctx, d); err != nil {
		return fmt.Errorf("add common vendors: %w", err)
	}
	id := &identity.HTTP{Service: &identity.Service{DB: d, Box: box}, Secure: cfg.SecureCookies(), Proxies: cfg.Proxies}
	measured, err := traffic.Open(ctx, cfg.TrafficPath())
	if err != nil {
		return err
	}
	defer measured.Close()
	app := &server.Server{Cfg: cfg, DB: d, UI: web.Dist(), ID: id, Box: box, Traffic: measured}
	srv := &http.Server{Addr: cfg.Addr, Handler: app.Routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	// Listen first: a second copy started by mistake must not run any job.
	socket, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	if err := app.API().PostResume(ctx); err != nil {
		return fmt.Errorf("resume the outbox: %w", err)
	}
	background := &jobs.Scheduler{DB: d}
	background.Add(app.API().Jobs()...)
	failed, idle := make(chan error, 2), make(chan struct{})
	go func() {
		defer close(idle)
		if err := background.Run(ctx); err != nil && ctx.Err() == nil {
			failed <- fmt.Errorf("background jobs: %w", err)
		}
	}()
	go func() { failed <- srv.Serve(socket) }()
	slog.Info("listening", "url", cfg.BaseURL)
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stop() // ends the jobs too when the web server failed; a second signal kills
	shut, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = errors.Join(err, srv.Shutdown(shut))
	select { // running jobs record that they were stopped
	case <-idle:
	case <-shut.Done():
		slog.Warn("a background job did not stop in time")
	}
	return err
}
