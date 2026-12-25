package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/spf13/pflag"

	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/traffic"
)

// reportCommand is for those who had such reports started by cron. The jobs of
// the server send the same ones at the times chosen in the interface.
func reportCommand() *cli.Command {
	root := &cli.Command{Use: "report", Short: "Print or mail a report about traffic",
		Long: `Print a report about traffic, or send it to the addresses that are named.
Nothing is printed or sent when there is nothing to say.

  peerloom report full noc@example.net --threshold 90

What is not given is as chosen in the interface under Traffic > Reports. There
the server also sends the reports by itself, at a day and hour of your choice.`}
	add := func(name, short string, flags func(*cli.Command, *api.ShellReport)) {
		s := api.ShellReport{Name: name}
		c := &cli.Command{Use: name + " [ADDRESS...]", Short: short, Args: cli.MaximumNArgs(20), RunE: func(cmd *cli.Command, args []string) error {
			var zero error
			cmd.Flags().Visit(func(f *pflag.Flag) {
				if f.Value.String() == "0" {
					zero = fmt.Errorf("--%s cannot be 0", f.Name)
				}
			})
			if zero != nil {
				return zero
			}
			cfg, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			box, err := boxOf(cfg)
			if err != nil {
				return err
			}
			measured, err := traffic.Existing(cmd.Context(), cfg.TrafficPath())
			if errors.Is(err, fs.ErrNotExist) {
				return errors.New("no traffic was measured yet. That begins when the server runs")
			}
			if err != nil {
				return err
			}
			defer measured.Close()
			s.To = strings.FieldsFunc(strings.Join(args, ","), func(r rune) bool { return r == ',' || r == ' ' })
			text, found, err := (&api.API{DB: d, Box: box, ID: &identity.HTTP{Service: &identity.Service{DB: d, Box: box}}, BaseURL: cfg.BaseURL, Traffic: measured, Mail: mail.FromSettings(d, box)}).ReportFromShell(cmd.Context(), s)
			switch {
			case err != nil:
				return err
			case found > 0 && len(s.To) > 0:
				fmt.Fprintf(cmd.OutOrStdout(), "%d entries. The server sends the mail within two minutes.\n", found)
			case found > 0:
				fmt.Fprint(cmd.OutOrStdout(), text)
			}
			return nil
		}}
		c.Flags().IntVar(&s.Days, "days", 0, "time it is about: 1 or 7 days")
		flags(c, &s)
		root.AddCommand(c)
	}
	add("full", "Ports and core links that are nearly full", func(c *cli.Command, s *api.ShellReport) {
		c.Flags().IntVar(&s.Percent, "threshold", 0, "used to that many percent or more")
	})
	add("errors", "Ports that count errors or discards", func(c *cli.Command, s *api.ShellReport) {
		c.Flags().BoolVar(&s.Errors, "errors", false, "only errors")
		c.Flags().BoolVar(&s.Discards, "discards", false, "only discards")
		c.Flags().IntVar(&s.Frames, "least", 0, "that many frames or more")
	})
	add("changes", "Members whose traffic is not what it usually is", func(c *cli.Command, s *api.ShellReport) {
		c.Flags().Float64Var(&s.Spread, "stddev", 0, "more than that many standard deviations from the usual")
		c.Flags().IntVar(&s.Megabits, "megabits", 0, "changed by that many Mbit/s or more")
	})
	return root
}
