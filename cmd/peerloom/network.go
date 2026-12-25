package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"peerloom/internal/cli"
	"peerloom/internal/snmp"
)

// networkCommands are the shell versions of tasks that also run in the web
// interface, for scripts and for working without a browser.
func networkCommands() []*cli.Command {
	open := func(cmd *cli.Command) (*sql.DB, *snmp.Poller, error) {
		cfg, d, err := existing(cmd.Context())
		if err != nil {
			return nil, nil, err
		}
		box, err := boxOf(cfg)
		if err != nil {
			d.Close()
			return nil, nil, err
		}
		return d, &snmp.Poller{DB: d, Box: box}, nil
	}
	byName := func(cmd *cli.Command, d *sql.DB, name string) (id int64, err error) {
		if err = d.QueryRowContext(cmd.Context(), `SELECT id FROM switches WHERE name = ?`, name).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			err = fmt.Errorf("no switch is called %q", name)
		}
		return id, err
	}

	var dry bool
	poll := &cli.Command{Use: "poll [name]", Short: "Read one switch, or all of them, over SNMP", Args: cli.MaximumNArgs(1), RunE: func(cmd *cli.Command, args []string) error {
		d, p, err := open(cmd)
		if err != nil {
			return err
		}
		defer d.Close()
		if len(args) == 0 {
			if dry {
				return errors.New("--dry-run needs the name of a switch")
			}
			sum, err := p.PollAll(cmd.Context())
			fmt.Fprintln(cmd.OutOrStdout(), sum)
			if err == nil && sum.Failed > 0 {
				err = fmt.Errorf("%d switches could not be read", sum.Failed)
			}
			return err
		}
		id, err := byName(cmd, d, args[0])
		if err != nil {
			return err
		}
		read := p.Poll
		if dry {
			read = p.Preview
		}
		res, err := read(cmd.Context(), id)
		if err != nil {
			return err
		}
		printPoll(cmd.OutOrStdout(), res)
		return nil
	}}
	poll.Flags().BoolVar(&dry, "dry-run", false, "show the result without storing it")

	var follow string
	remap := &cli.Command{Use: "remap name", Short: "Decide about interfaces a switch has renumbered", Args: cli.ExactArgs(1),
		Long: "Shows the renumbering that polling has found. With --follow names each port keeps its name and takes the new number;\nwith --follow numbers each port keeps its number and takes the new name.",
		RunE: func(cmd *cli.Command, args []string) error {
			d, _, err := open(cmd)
			if err != nil {
				return err
			}
			defer d.Close()
			id, err := byName(cmd, d, args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			tx, err := d.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			shift, err := snmp.PendingShift(ctx, tx, id)
			if err != nil {
				return err
			}
			if shift == nil {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to decide.")
				return nil
			}
			printPoll(cmd.OutOrStdout(), &snmp.Result{Name: args[0], Shift: shift})
			switch f := snmp.Follow(follow); f {
			case "":
				return nil
			case snmp.Names, snmp.Numbers:
				if err := shift.Resolve(ctx, tx, id, f); err != nil {
					return err
				}
			default:
				return errors.New("--follow must be names or numbers")
			}
			// There is no signed-in person here, so the entry says where it came from.
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (action, entity, entity_id, summary, changes) VALUES ('remap', 'switch', ?, ?, json_object('follow', json_array(NULL, ?), 'source', json_array(NULL, 'command line')))`, id, args[0], follow); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Done. The next poll refreshes the ports.")
			return nil
		}}
	remap.Flags().StringVar(&follow, "follow", "", "names or numbers; left out, nothing changes")

	var quiet bool
	speeds := &cli.Command{Use: "speeds", Short: "List member ports that run at another speed than agreed", Args: cli.NoArgs, RunE: func(cmd *cli.Command, _ []string) error {
		d, _, err := open(cmd)
		if err != nil {
			return err
		}
		defer d.Close()
		rs, err := d.QueryContext(cmd.Context(), `SELECT s.name, coalesce(p.if_name, p.name), m.display_name, l.speed_mbps, p.speed_mbps FROM port_links l JOIN switch_ports p ON p.id = l.switch_port_id JOIN switches s ON s.id = p.switch_id
			JOIN ports o ON o.id = l.port_id JOIN members m ON m.id = o.member_id WHERE s.active = 1 AND l.state IN ('connected','quarantine') AND p.oper_state = 1 AND l.speed_mbps <> p.speed_mbps ORDER BY 1, 2`)
		if err != nil {
			return err
		}
		defer rs.Close()
		n, out := 0, tabwriter.NewWriter(cmd.OutOrStdout(), 0, 8, 2, ' ', 0)
		for rs.Next() {
			var sw, port, member string
			var agreed, actual int64
			if err := rs.Scan(&sw, &port, &member, &agreed, &actual); err != nil {
				return err
			}
			if n++; n == 1 {
				fmt.Fprintln(out, "SWITCH\tPORT\tMEMBER\tAGREED MBPS\tACTUAL MBPS")
			}
			fmt.Fprintf(out, "%s\t%s\t%s\t%d\t%d\n", sw, port, member, agreed, actual)
		}
		if err := errors.Join(rs.Err(), out.Flush()); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%d ports run at another speed than agreed", n)
		}
		if !quiet {
			fmt.Fprintln(cmd.OutOrStdout(), "All member ports run at the agreed speed.")
		}
		return nil
	}}
	speeds.Flags().BoolVar(&quiet, "quiet", false, "print nothing when all is well, for cron")

	group := &cli.Command{Use: "switch", Short: "Poll and check switches"}
	group.AddCommand(poll, remap, speeds)
	return []*cli.Command{group}
}

func printPoll(w io.Writer, r *snmp.Result) {
	for _, p := range r.New {
		fmt.Fprintf(w, "new       %s (ifIndex %d)\n", p.Name, p.Index)
	}
	if r.Shift == nil {
		fmt.Fprintf(w, "%s: %d ports updated, %d new, %d not on the switch\n", r.Name, r.Updated, len(r.New), len(r.Missing))
		return
	}
	fmt.Fprintf(w, "%s has renumbered its interfaces:\n", r.Name)
	for _, c := range r.Shift.Changes {
		switch {
		case c.To != 0:
			fmt.Fprintf(w, "%-10s %s: ifIndex %d is now %d\n", c.Kind, c.Name, c.From, c.To)
		case c.NowName != "":
			fmt.Fprintf(w, "%-10s %s: ifIndex %d now stands for %s\n", c.Kind, c.Name, c.From, c.NowName)
		default:
			fmt.Fprintf(w, "%-10s %s: ifIndex %d is gone\n", c.Kind, c.Name, c.From)
		}
	}
	fmt.Fprintf(w, "Those ports are not updated until you decide what they keep, their names or their numbers:\n  sudo peerloom-run switch remap %[1]s --follow names\n  sudo peerloom-run switch remap %[1]s --follow numbers\n", quoted(r.Name))
}
