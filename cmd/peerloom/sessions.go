package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"peerloom/internal/cli"
	"peerloom/internal/flowread"
)

const sessionsKeyVariable = "PEERLOOM_API_KEY"

func sessionsCommand() *cli.Command {
	var server, keyFile string
	var every time.Duration
	var show, noSessions, noTraffic bool
	c := &cli.Command{
		Use: "read-sflow", Short: "Report traffic and BGP sessions found in sFlow samples", Args: cli.NoArgs,
		Long: `Read the line output of sflowtool from standard input and report two things to
a Peerloom server: which addresses exchange BGP packets, and how much traffic
goes from one MAC address to another. The peering matrix and the peering list of
every member are built from the first, the traffic between members from the
second. Leave one out with --no-sessions or --no-traffic.

  sflowtool -p 6343 -l | peerloom read-sflow --server https://ixp.example.net

It needs an API key of an operator in the environment variable ` + sessionsKeyVariable + `,
or in a file named with --key-file. It needs no database and no configuration,
so it can run on the machine that receives the samples.

Sessions are sent every ten seconds, traffic whenever five minutes are over.
While the server cannot be reached both wait and are sent later. The command ends
when its input ends, and with an error when the server refuses the key, so let
the service manager restart it. See docs/sflow.md for a systemd unit.`,
		RunE: func(cmd *cli.Command, _ []string) error {
			if noSessions && noTraffic {
				return errors.New("nothing is left to report: use --no-sessions or --no-traffic, not both")
			}
			x := &flowread.Reader{Interval: every}
			if show {
				x.Out = cmd.OutOrStdout()
			} else {
				u, err := url.Parse(server)
				if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
					return errors.New("--server needs the address of the server, such as https://ixp.example.net")
				}
				if x.Key, err = sessionsKey(keyFile); err != nil {
					return err
				}
			}
			address := strings.TrimSuffix(server, "/") + "/admin/api/v4/sflow/"
			if !noSessions {
				x.URL = address + "bgp-sessions"
			}
			if !noTraffic {
				x.Traffic = address + "traffic"
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return x.Run(ctx, cmd.InOrStdin())
		},
	}
	c.Flags().StringVar(&server, "server", "", "public address of the Peerloom server")
	c.Flags().StringVar(&keyFile, "key-file", "", "file holding the API key")
	c.Flags().DurationVar(&every, "every", 10*time.Second, "time between two reports")
	c.Flags().BoolVar(&show, "print", false, "write the reports to standard output and send nothing")
	c.Flags().BoolVar(&noSessions, "no-sessions", false, "do not look for BGP sessions")
	c.Flags().BoolVar(&noTraffic, "no-traffic", false, "do not add up traffic")
	c.MarkFlagsMutuallyExclusive("server", "print")
	return c
}

func sessionsKey(file string) (string, error) {
	key := os.Getenv(sessionsKeyVariable)
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read the API key: %w", err)
		}
		key = string(raw)
	}
	if key = strings.TrimSpace(key); key == "" {
		return "", fmt.Errorf("no API key: set %s or name a file with --key-file", sessionsKeyVariable)
	}
	return key, nil
}
