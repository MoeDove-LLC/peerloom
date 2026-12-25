package main

import (
	"io"

	"peerloom/internal/api"
	"peerloom/internal/cli"
)

func mrtgCommand() *cli.Command {
	return &cli.Command{
		Use: "mrtg-config", Short: "Print the configuration for MRTG", Args: cli.NoArgs,
		Long: "Print the configuration for MRTG, for exchanges that keep it running beside Peerloom. A script on another\nmachine gets the same from /admin/api/v4/grapher/mrtg-config. See docs/mrtg.md.\nIt holds the SNMP communities of the switches, so take care where you store it.",
		Example: `  In a root shell, so that only root can read the file:
  umask 077
  peerloom-run mrtg-config > /root/peerloom.cfg`,
		RunE: func(cmd *cli.Command, _ []string) error {
			cfg, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			box, err := boxOf(cfg)
			if err != nil {
				return err
			}
			text, err := (&api.API{DB: d, Box: box, BaseURL: cfg.BaseURL}).MRTGConfig(cmd.Context())
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
}
