package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"peerloom/internal/api"
	"peerloom/internal/cli"
	"peerloom/internal/httpx"
	"peerloom/internal/latency"
)

// latencyCommands measure latency, or write what a Smokeping needs to do it.
func latencyCommands() []*cli.Command {
	x := &latency.Client{}
	var keyFile string
	var show bool
	measure := &cli.Command{
		Use: "measure-latency", Short: "Measure how fast the addresses of members answer", Args: cli.NoArgs,
		Long: `Send echo requests (ping) to the addresses of members and report to a Peerloom
server how fast they answer. Run it on a machine that has an address in the
peering LAN. That may be the server itself.

  peerloom measure-latency --server https://ixp.example.net

It needs an API key of an operator in the environment variable ` + sessionsKeyVariable + `,
or in a file named with --key-file. It needs no database and no configuration,
and no other program. The kernel has to let its user send echo requests:

  sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"

The server names the addresses: those of connected ports that may be pinged and
are not in a private VLAN. Each gets 20 requests in every five minutes, one at a
time. Addresses in networks that this machine has no address in are left out,
so run it once more in every LAN that is on its own.

While the server cannot be reached, a day of results waits and is sent later.
The command ends with an error when the server refuses the key, so let the
service manager restart it. See docs/latency.md for a systemd unit.`,
		RunE: func(cmd *cli.Command, _ []string) error {
			u, err := url.Parse(x.URL)
			if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
				return errors.New("--server needs the address of the server, such as https://ixp.example.net")
			}
			if x.Key, err = sessionsKey(keyFile); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if show {
				return x.Once(ctx, cmd.OutOrStdout())
			}
			return x.Run(ctx)
		},
	}
	measure.Flags().StringVar(&x.URL, "server", "", "public address of the Peerloom server")
	measure.Flags().StringVar(&keyFile, "key-file", "", "file holding the API key")
	measure.Flags().BoolVar(&show, "print", false, "measure once, which takes half a minute, write the result to standard output and report nothing")
	measure.MarkFlagRequired("server")

	var vlan int64
	var protocol, probe, level string
	config := &cli.Command{
		Use: "smokeping-config", Short: "Print the targets of one VLAN for Smokeping", Args: cli.NoArgs,
		Long: `Print the targets of one VLAN for Smokeping, as /admin/api/v4/grapher/config
gives them: the addresses of connected ports that may be pinged. Only lines
that begin with "#" change from one time to the next.`,
		Example: `  sudo peerloom-run smokeping-config --vlan 2 --protocol ipv4 > targets-vlan2-ipv4.cfg`,
		RunE: func(cmd *cli.Command, _ []string) error {
			family := map[string]int{"ipv4": 4, "ipv6": 6}[protocol]
			if family == 0 {
				return errors.New("--protocol is ipv4 or ipv6")
			}
			_, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			text, err := (&api.API{DB: d}).SmokepingTargets(cmd.Context(), vlan, family, probe, level)
			if e := (*httpx.Error)(nil); errors.As(err, &e) && e.Status == 404 {
				var known string
				if err := d.QueryRowContext(cmd.Context(), `SELECT coalesce(group_concat(id || ' (' || name || ')', ', ' ORDER BY id), 'none') FROM vlans`).Scan(&known); err != nil {
					return err
				}
				return fmt.Errorf("no VLAN has the number %d. There are: %s", vlan, known)
			} else if errors.As(err, &e) && len(e.Fields) > 0 {
				return errors.New("--probe is a name of letters, digits, dashes and underscores, and --level consists of plus signs")
			}
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
	config.Flags().Int64Var(&vlan, "vlan", 0, "number of the VLAN in Peerloom, as in the address of its page")
	config.Flags().StringVar(&protocol, "protocol", "", "ipv4 or ipv6")
	config.Flags().StringVar(&probe, "probe", "", "name of the probe in Smokeping (default FPing, or FPing6 for IPv6)")
	config.Flags().StringVar(&level, "level", "+++", "plus signs in front of each target")
	config.MarkFlagRequired("vlan")
	config.MarkFlagRequired("protocol")
	return []*cli.Command{measure, config}
}
