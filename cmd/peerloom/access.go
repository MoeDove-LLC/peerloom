package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/identity"
)

// mailingListCommand does on the server what the script for Mailman does over
// the network.
func mailingListCommand() *cli.Command {
	root := &cli.Command{Use: "mailing-list", Short: "Who wants which mailing list, and a script for Mailman"}
	with := func(ctx context.Context, do func(*api.API) error) error {
		cfg, d, err := existing(ctx)
		if err != nil {
			return err
		}
		defer d.Close()
		return do(&api.API{DB: d, ID: &identity.HTTP{Service: &identity.Service{DB: d}}, BaseURL: cfg.BaseURL})
	}
	// format adds the option and returns what writes the answer.
	format := func(c *cli.Command) func(lines string, v any) error {
		var as string
		c.Flags().StringVar(&as, "format", "text", "text or json")
		return func(lines string, v any) error {
			switch as {
			case "text":
				_, err := io.WriteString(c.OutOrStdout(), lines)
				return err
			case "json":
				return json.NewEncoder(c.OutOrStdout()).Encode(v)
			}
			return fmt.Errorf("--format is text or json, not %q", as)
		}
	}
	for _, x := range []struct {
		name, short string
		wanted      bool
	}{{"subscribers", "Print the addresses that belong on a list", true}, {"unsubscribed", "Print the addresses that must not be on a list", false}} {
		c := &cli.Command{Use: x.name + " LIST", Short: x.short, Args: cli.ExactArgs(1), Long: x.short + ", one on each line.\nLIST is the short name of the list."}
		write := format(c)
		c.RunE = func(cmd *cli.Command, args []string) error {
			return with(cmd.Context(), func(a *api.API) error {
				all, err := a.MailingListAddresses(cmd.Context(), args[0], x.wanted)
				if err != nil {
					return err
				}
				lines := ""
				for _, s := range all {
					lines += s + "\n"
				}
				return write(lines, all)
			})
		}
		root.AddCommand(c)
	}
	match := &cli.Command{
		Use: "init LIST", Short: "Learn who is on a list already", Args: cli.ExactArgs(1),
		Long: `Learn who is on a list already.

Reads the addresses that are on the list from standard input, one on each line.
Whoever has one of them and never answered counts as a subscriber from then on.
Somebody who said no in Peerloom is not subscribed again, however often this is
repeated.`,
		Example: "  /usr/local/mailman/bin/list_members news | sudo peerloom-run mailing-list init news",
	}
	write := format(match)
	match.RunE = func(cmd *cli.Command, args []string) error {
		in, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 16<<20))
		if err != nil {
			return err
		}
		return with(cmd.Context(), func(a *api.API) error {
			out, err := a.MatchMailingList(cmd.Context(), args[0], strings.Split(string(in), "\n"))
			if err != nil {
				return err
			}
			return write(out.String(), out)
		})
	}
	var mailman int
	script := &cli.Command{
		Use: "sync-script", Short: "Print a script that keeps the lists of Mailman in step", Args: cli.NoArgs,
		Long: `Print a script that keeps the lists of Mailman in step with what people chose.

It runs on the server of Mailman, by cron, and asks Peerloom over the network with
the API key of an operator. The interface has the same script to download under
Administration, Mailing lists.`,
		Example: "  sudo peerloom-run mailing-list sync-script --mailman 3 > peerloom-mailing-lists",
		RunE: func(cmd *cli.Command, _ []string) error {
			if mailman != 2 && mailman != 3 {
				return fmt.Errorf("--mailman is 2 or 3, not %d", mailman)
			}
			return with(cmd.Context(), func(a *api.API) error {
				text, err := a.MailingListScript(cmd.Context(), mailman)
				if err != nil {
					return err
				}
				_, err = io.WriteString(cmd.OutOrStdout(), text)
				return err
			})
		},
	}
	script.Flags().IntVar(&mailman, "mailman", 0, "the version of Mailman, 2 or 3")
	script.MarkFlagRequired("mailman")
	root.AddCommand(match, script)
	return root
}
