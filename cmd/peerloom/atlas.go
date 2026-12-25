package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"peerloom/internal/api"
	"peerloom/internal/cli"
)

func atlasCommand() *cli.Command {
	c := &cli.Command{Use: "atlas", Short: "Paths between members, measured with RIPE Atlas"}
	c.AddCommand(atlasProbesCommand(), atlasStartCommand(), atlasRunsCommand())
	return c
}

// atlasAPI opens what the commands need. The caller closes the database.
func atlasAPI(cmd *cli.Command) (*api.API, error) {
	cfg, d, err := existing(cmd.Context())
	if err != nil {
		return nil, err
	}
	box, err := boxOf(cfg)
	if err != nil {
		d.Close()
		return nil, err
	}
	return &api.API{DB: d, Box: box}, nil
}

func atlasProbesCommand() *cli.Command {
	var asn int64
	c := &cli.Command{
		Use: "probes", Short: "Ask RIPE Atlas which members have probes", Args: cli.NoArgs,
		Long: "Ask RIPE Atlas which public probes stand in the networks of the members, or of one\nmember. The server does this by itself once a week when there is a key in the settings.",
		RunE: func(cmd *cli.Command, _ []string) error {
			a, err := atlasAPI(cmd)
			if err != nil {
				return err
			}
			defer a.DB.Close()
			var member int64
			if asn != 0 {
				if err := a.DB.QueryRowContext(cmd.Context(), `SELECT id FROM members WHERE asn = ? ORDER BY id LIMIT 1`, asn).Scan(&member); errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("no member has AS%d", asn)
				} else if err != nil {
					return err
				}
			}
			sum, err := a.AtlasReadProbes(cmd.Context(), member)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Asked about %d networks. %d of them have %d probes.\n", sum.Asked, sum.Members, sum.Probes)
			if sum.Failed > 0 {
				return fmt.Errorf("%d answers could not be read, and those members keep what was known: %s", sum.Failed, sum.Detail)
			}
			return nil
		},
	}
	c.Flags().Int64Var(&asn, "asn", 0, "only the member with this AS number")
	return c
}

func atlasStartCommand() *cli.Command {
	var in api.AtlasStart
	var asns []int64
	var yes bool
	c := &cli.Command{
		Use: "start", Short: "Measure the paths between members on a VLAN", Args: cli.NoArgs,
		Long: `Say how many measurements a run would take and what it would cost in credits, and
start it with --yes. The running server then sends the measurements to RIPE Atlas.
Without --asn, everybody on the VLAN takes part whose probe works for the protocol.`,
		Example: `  sudo peerloom-run atlas start --vlan 1 --family 4 --asn 64500,64501 --yes`,
		RunE: func(cmd *cli.Command, _ []string) error {
			a, err := atlasAPI(cmd)
			if err != nil {
				return err
			}
			defer a.DB.Close()
			id, p, err := a.AtlasFromShell(cmd.Context(), in, asns, yes)
			if err != nil {
				return err
			}
			var names []string
			for _, m := range p.Members {
				names = append(names, m.Name)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s, IPv%d, %d members: %s\n%d measurements for %d credits.\n", p.VLAN, in.Family, len(p.Members), strings.Join(names, ", "), len(p.Pairs), p.Credits)
			if yes {
				fmt.Fprintf(out, "Run %d is ready. The server begins with it at %s.\n", id, p.At.UTC().Format("2006-01-02 15:04 UTC"))
			} else {
				fmt.Fprintln(out, "Nothing was started. Add --yes to do so.")
			}
			return nil
		},
	}
	c.Flags().Int64Var(&in.VLANID, "vlan", 0, "number of the VLAN, as in the address of its page")
	c.Flags().IntVar(&in.Family, "family", 0, "4 or 6")
	c.Flags().Int64SliceVar(&asns, "asn", nil, "AS `numbers` of the members that take part, separated by commas (default: everybody)")
	c.Flags().Lookup("asn").DefValue = "" // or the help shows an empty list
	c.Flags().StringVar(&in.At, "at", "", "when to begin, such as 2026-01-31T22:00:00Z (default: now)")
	c.Flags().BoolVar(&yes, "yes", false, "start it, which costs credits at RIPE")
	c.MarkFlagRequired("vlan")
	c.MarkFlagRequired("family")
	return c
}

func atlasRunsCommand() *cli.Command {
	return &cli.Command{
		Use: "runs", Short: "List the runs and what came of them", Args: cli.NoArgs,
		RunE: func(cmd *cli.Command, _ []string) error {
			a, err := atlasAPI(cmd)
			if err != nil {
				return err
			}
			defer a.DB.Close()
			runs, err := a.AtlasList(cmd.Context(), 20)
			if err != nil {
				return err
			}
			if len(runs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing has been measured yet.")
			}
			for _, x := range runs {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %s, IPv%d: %s, %d of %d measurements over. Pairs: %d across the exchange, %d one way only, %d around it, %d without a result\n",
					strconv.FormatInt(x.ID, 10), x.ScheduledAt, x.VLAN, x.Family, x.State, x.Over, x.Total, x.Both, x.OneWay, x.Outside, x.Unknown)
				if x.Problem != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "    waiting, because RIPE Atlas: %s %s\n", x.Problem, x.Detail)
				}
			}
			return nil
		},
	}
}
