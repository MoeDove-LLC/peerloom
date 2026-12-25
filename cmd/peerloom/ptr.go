package main

import (
	"errors"

	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/crypt"
)

func ptrCommand() *cli.Command {
	run := func(do func(*cli.Command, *api.API) error) func(*cli.Command, []string) error {
		return func(cmd *cli.Command, _ []string) error {
			cfg, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			box, err := crypt.NewBox(cfg.Secret)
			if err != nil {
				return err
			}
			return do(cmd, &api.API{DB: d, Box: box})
		}
	}
	c := &cli.Command{Use: "ptr", Short: "PTR records kept at Cloudflare"}
	c.AddCommand(
		&cli.Command{Use: "status", Short: "Show what the last comparison found", Args: cli.NoArgs,
			Long: "Show for each subnet how many records were in step at the last comparison.\nThis asks nobody.",
			RunE: run(func(cmd *cli.Command, a *api.API) error { return a.PTRStatus(cmd.Context(), cmd.OutOrStdout()) })},
		&cli.Command{Use: "diff", Short: "Compare with Cloudflare and change nothing", Args: cli.NoArgs,
			Long: "Compare the host names of the subnets that are switched on with the records at\nCloudflare and list what is not in step. The exit status is 1 when there is any.",
			RunE: run(func(cmd *cli.Command, a *api.API) error {
				return ptrResult(a.PTRRun(cmd.Context(), cmd.OutOrStdout(), false))
			})},
		&cli.Command{Use: "sync", Short: "Bring the records at Cloudflare in step", Args: cli.NoArgs,
			Long: "Bring the records of the subnets that are switched on in step. The server does this\nby itself. Conflicts and many deletions at once still wait for an answer on the\npage Reverse DNS. The exit status is 1 when something is not in step afterwards.",
			RunE: run(func(cmd *cli.Command, a *api.API) error {
				return ptrResult(a.PTRRun(cmd.Context(), cmd.OutOrStdout(), true))
			})},
	)
	return c
}

func ptrResult(same bool, err error) error {
	if err == nil && !same {
		return errors.New("not everything is in step")
	}
	return err
}
