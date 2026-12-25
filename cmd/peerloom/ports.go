package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"

	"peerloom/internal/cli"
	"peerloom/internal/config"
	"peerloom/internal/fdb"
	"peerloom/internal/oui"
)

// portsCommands are the jobs behind the MAC address pages. Both are safe to
// run from a timer.
func portsCommands() []*cli.Command {
	var replace bool
	vendors := &cli.Command{
		Use: "oui-update [file]", Short: "Update the list of network card makers", Args: cli.MaximumNArgs(1),
		Long: "Update the list of network card makers from a file, or from " + oui.Source + " when no file is given.",
		RunE: func(cmd *cli.Command, args []string) error {
			return portsDatabase(cmd.Context(), func(_ config.Config, d *sql.DB) error {
				var list map[string]string
				var err error
				if len(args) == 1 {
					f, oerr := os.Open(args[0])
					if oerr != nil {
						return oerr
					}
					defer f.Close()
					list, err = oui.Parse(f)
				} else {
					list, err = oui.Fetch(cmd.Context(), oui.Source)
				}
				if err != nil {
					return err
				}
				tx, err := d.BeginTx(cmd.Context(), nil)
				if err != nil {
					return err
				}
				defer tx.Rollback()
				if err := oui.Save(cmd.Context(), tx, list, replace); err != nil {
					return err
				}
				if err := tx.Commit(); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Stored %d prefixes.\n", len(list))
				return nil
			})
		},
	}
	vendors.Flags().BoolVar(&replace, "replace", false, "also remove prefixes that the new list no longer holds")

	learn := &cli.Command{
		Use: "learn-macs [switch]", Short: "Read which MAC addresses the switches see on member ports", Args: cli.MaximumNArgs(1),
		RunE: func(cmd *cli.Command, args []string) error {
			only := ""
			if len(args) == 1 {
				only = args[0]
			}
			return portsDatabase(cmd.Context(), func(cfg config.Config, d *sql.DB) error {
				box, err := boxOf(cfg)
				if err != nil {
					return err
				}
				rep, err := (&fdb.Learner{DB: d, Box: box}).Run(cmd.Context(), only)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%d switches read, %d addresses seen, %d old ones removed.\n", rep.Switches, rep.Addresses, rep.Expired)
				if len(rep.Failed) == 0 {
					return nil
				}
				var names []string
				for name := range rep.Failed {
					names = append(names, name)
				}
				sort.Strings(names)
				for _, name := range names {
					fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", name, rep.Failed[name])
				}
				return fmt.Errorf("%d switches could not be read", len(names))
			})
		},
	}
	return []*cli.Command{vendors, learn}
}

func portsDatabase(ctx context.Context, fn func(config.Config, *sql.DB) error) error {
	cfg, d, err := existing(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	return fn(cfg, d)
}
