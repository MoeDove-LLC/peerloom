package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"peerloom/internal/cli"
	"peerloom/internal/httpx"
	"peerloom/internal/routerconf"
)

func routerCommand() *cli.Command {
	show := &cli.Command{
		Use: "config HANDLE", Short: "Print the configuration of one router", Args: cli.ExactArgs(1),
		Long:    "Print the configuration of one router, as its update script would fetch it. Nothing is changed or recorded.\nIt holds the MD5 keys of the sessions, so take care where you store it.",
		Example: `  sudo peerloom-run router config rs1-lan1-ipv4 | bird -p -c /dev/stdin`,
		RunE: func(cmd *cli.Command, args []string) error {
			cfg, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			box, err := boxOf(cfg)
			if err != nil {
				return err
			}
			text, err := routerconf.Load(cmd.Context(), d, box, args[0], time.Now())
			if e := (*httpx.Error)(nil); errors.As(err, &e) && e.Status == 404 {
				var known string
				if err := d.QueryRowContext(cmd.Context(), `SELECT coalesce(group_concat(handle, ', ' ORDER BY handle), '') FROM routers`).Scan(&known); err != nil {
					return err
				}
				if known == "" {
					return errors.New("there are no routers yet")
				}
				return fmt.Errorf("no router has the handle %q. There are: %s", args[0], known)
			} else if errors.As(err, &e) {
				return errors.New(strings.ToLower(e.Message[:1]) + e.Message[1:])
			}
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
	group := &cli.Command{Use: "router", Short: "Look at the configuration of routers"}
	group.AddCommand(show)
	return group
}
