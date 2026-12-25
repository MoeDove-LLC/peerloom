package main

import (
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"peerloom/internal/cli"
	"peerloom/internal/history"
	"peerloom/internal/traffic"
)

func importTrafficCommand() *cli.Command {
	var o history.Options
	c := &cli.Command{
		Use: "import-traffic", Short: "Add the traffic history of the older system, from the files of MRTG and sFlow", Args: cli.NoArgs,
		Long: `Add the traffic history of the older system, from the files of MRTG and sFlow.

Run it after import-legacy, which kept the numbers that the names of the files
are made of. The files are only read. What Peerloom measured itself stays as it
is; the history fills the time before. The server can keep running, and the
command can be repeated: what is there already is not added twice.

Start with --dry-run, which prints the same report and keeps nothing.

--mrtg names the directory with ixp, infras and members in it, --sflow the one
with ipv4 and ipv6 in it. In the .env of the older system they are called
GRAPHER_BACKEND_MRTG_LOGDIR and GRAPHER_BACKEND_SFLOW_ROOT. Copy them to this
server first and let the account that runs Peerloom read them.`,
		Example: `  sudo peerloom-run import-traffic --mrtg /srv/old-mrtg --dry-run
  sudo peerloom-run import-traffic --mrtg /srv/old-mrtg`,
		RunE: func(cmd *cli.Command, _ []string) error {
			if o.MRTG == "" && o.Sflow == "" {
				return errors.New("name the directory of the files with --mrtg or --sflow")
			}
			// Ctrl-C ends the run after the series that is being stored.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, d, err := existing(ctx)
			if err != nil {
				return err
			}
			defer d.Close()
			name := cfg.TrafficPath()
			if _, err := os.Stat(name); o.Dry && errors.Is(err, os.ErrNotExist) {
				dir, err := os.MkdirTemp("", "peerloom-dry-run-")
				if err != nil {
					return err
				}
				defer os.RemoveAll(dir)
				name = filepath.Join(dir, "traffic.db")
			}
			o.Main = d
			if o.Store, err = traffic.OpenBeside(ctx, name); err != nil {
				return err
			}
			defer o.Store.Close()
			report, err := history.Run(ctx, o)
			if report != nil && (err == nil || len(report.Lines) > 0) { // in a wrong directory the error says it all
				err = errors.Join(err, report.Write(cmd.OutOrStdout()))
			}
			return err
		},
	}
	c.Flags().StringVar(&o.MRTG, "mrtg", "", "directory with the files of MRTG")
	c.Flags().StringVar(&o.Sflow, "sflow", "", "directory with the files made from sFlow samples")
	c.Flags().BoolVar(&o.Dry, "dry-run", false, "read everything and print the report, but keep nothing")
	return c
}
