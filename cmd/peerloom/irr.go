package main

import (
	"errors"
	"fmt"

	"peerloom/internal/cli"
	"peerloom/internal/irr"
)

func irrCommand() *cli.Command {
	var asn, member int64
	var force bool
	update := &cli.Command{
		Use: "update", Short: "Refresh the members' lists from the routing registries", Args: cli.NoArgs,
		Long: "Refresh the lists of every member that the route servers filter, or of one member.\nThe server does this by itself on a schedule. The exit status is 1 when any list could not be refreshed.",
		RunE: func(cmd *cli.Command, _ []string) error {
			ctx := cmd.Context()
			_, d, err := existing(ctx)
			if err != nil {
				return err
			}
			defer d.Close()
			u := &irr.Updater{DB: d}
			if asn != 0 {
				if err := d.QueryRowContext(ctx, `SELECT id FROM members WHERE asn = ?`, asn).Scan(&member); err != nil {
					return fmt.Errorf("no member has AS%d", asn)
				}
			}
			ids := []int64{member}
			if member == 0 {
				if ids, err = u.Members(ctx); err != nil {
					return err
				}
			}
			failed := 0
			for _, id := range ids {
				var name string
				if err := d.QueryRowContext(ctx, `SELECT display_name FROM members WHERE id = ?`, id).Scan(&name); err != nil {
					return fmt.Errorf("member %d not found", id)
				}
				job, err := u.Start(ctx, id, force)
				if errors.Is(err, irr.ErrBusy) {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: another refresh is running\n", name)
					continue
				}
				if err != nil {
					return err
				}
				r := job.Run(ctx)
				if r.Failed() {
					failed++
				}
				if r.Error != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", name, r.Error)
				}
				for _, i := range r.Items {
					fmt.Fprintf(cmd.OutOrStdout(), "%s: IPv%d %s: %s, %d entries, %d new, %d gone\n", name, i.Family, i.Kind, i.Code, i.Entries, i.Added, i.Removed)
					if i.Failed() && i.Detail != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", i.Detail)
					}
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d members could not be refreshed completely", failed, len(ids))
			}
			return nil
		},
	}
	update.Flags().Int64Var(&asn, "asn", 0, "only the member with this AS number")
	update.Flags().Int64Var(&member, "member", 0, "only the member with this id")
	update.Flags().BoolVar(&force, "accept-shrink", false, "also apply lists that lost most of their entries")
	update.MarkFlagsMutuallyExclusive("asn", "member")
	c := &cli.Command{Use: "irr", Short: "Routing registry data"}
	c.AddCommand(update)
	return c
}
