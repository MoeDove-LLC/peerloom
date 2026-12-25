package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"peerloom/internal/cli"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/registry"
	"peerloom/internal/settings"
)

// registryCommand works with the objects of the page "Registry objects", for
// scripts and for servers without a browser at hand.
func registryCommand() *cli.Command {
	with := func(ctx context.Context, fn func(*registry.Service) error) error {
		cfg, d, err := existing(ctx)
		if err != nil {
			return err
		}
		defer d.Close()
		box, err := boxOf(cfg)
		if err != nil {
			return err
		}
		return fn(&registry.Service{DB: d, Box: box, Post: &outbox.Queue{DB: d, Box: box, Sender: mail.FromSettings(d, box)}})
	}
	c := &cli.Command{Use: "registry", Short: "Objects for the RIPE database, and names of AS numbers"}

	list := &cli.Command{Use: "list", Short: "List the objects and whether they have changed since the registry took them", Args: cli.NoArgs, RunE: func(cmd *cli.Command, _ []string) error {
		return with(cmd.Context(), func(s *registry.Service) error {
			all, err := registry.All(cmd.Context(), s.DB)
			if err != nil {
				return err
			}
			if len(all) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "There are no objects yet. Add them under Administration, Registry objects.")
				return nil
			}
			out := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 8, 2, ' ', 0)
			fmt.Fprintln(out, "TYPE\tNAME\tREGISTRY\tMEMBERS\tSTATE\tLAST ACCEPTED")
			for _, o := range all {
				v, err := s.Look(cmd.Context(), o.ID)
				if err != nil {
					return err
				}
				state, at := "never sent", "-"
				if v.Accepted != nil {
					at = v.Accepted.At
					if state = "unchanged"; v.Changed {
						state = "changed"
					}
				}
				fmt.Fprintf(out, "%s\t%s\t%s\t%d\t%s\t%s\n", o.Type, o.Name, o.Source, v.Text.Entries, state, at)
			}
			return out.Flush()
		})
	}}

	show := &cli.Command{Use: "show NAME", Short: "Print an object as it would go out now", Args: cli.ExactArgs(1),
		Long: "Print an object as it would go out now, and nothing else, so that the output can be used as a file.\nWhat there is to say about it goes to standard error.",
		RunE: func(cmd *cli.Command, args []string) error {
			return with(cmd.Context(), func(s *registry.Service) error {
				v, err := registryLook(cmd.Context(), s, args[0])
				if err != nil {
					return err
				}
				registryNotes(cmd.ErrOrStderr(), v)
				_, err = io.WriteString(cmd.OutOrStdout(), v.Text.String())
				return err
			})
		}}

	var there bool
	diff := &cli.Command{Use: "diff NAME", Short: "Show what has changed since the registry last took an object", Args: cli.ExactArgs(1),
		Long: "Show what has changed since the registry last took an object, or with --registry what is different\nfrom the object that the RIPE database has now. The exit status is 1 when anything is.",
		RunE: func(cmd *cli.Command, args []string) error {
			return with(cmd.Context(), func(s *registry.Service) error {
				v, err := registryLook(cmd.Context(), s, args[0])
				if err != nil {
					return err
				}
				lines := v.Changes
				if there {
					theirs, found, err := s.Compare(cmd.Context(), v)
					if err != nil {
						return registryProblem(err)
					}
					if lines = found; !theirs.Found {
						return errors.New("the registry does not have this object yet")
					}
					if theirs.Filtered {
						fmt.Fprintln(cmd.ErrOrStderr(), "The registry keeps some lines to itself, such as notify. They are left out here.")
					}
				} else if v.Accepted == nil {
					return errors.New("nothing was accepted by the registry yet. Compare with what it has: --registry")
				}
				if !registry.Changed(lines) {
					fmt.Fprintln(cmd.ErrOrStderr(), "No difference.")
					return nil
				}
				for _, l := range lines {
					if l.Op != "=" {
						fmt.Fprintln(cmd.OutOrStdout(), l.Op+" "+l.Text)
					}
				}
				return errors.New("there are differences")
			})
		}}
	diff.Flags().BoolVar(&there, "registry", false, "compare with what the RIPE database has now")

	var create, force bool
	send := &cli.Command{Use: "send NAME", Short: "Send an object to its registry, if it has changed", Args: cli.ExactArgs(1),
		Long: `Send an object to its registry, if it has changed since the registry last took it.

A list of members that is empty or suddenly much shorter is not sent, because
the records are more likely wrong than so many members gone. Look at it with
"registry diff", and use --force when it is right. The server sends objects by
itself once a day where that is switched on for them, so no timer is needed.`,
		RunE: func(cmd *cli.Command, args []string) error {
			return with(cmd.Context(), func(s *registry.Service) error {
				ctx := cmd.Context()
				v, err := registryLook(ctx, s, args[0])
				if err != nil {
					return err
				}
				registryNotes(cmd.ErrOrStderr(), v)
				switch {
				case force || create:
				case !v.Changed:
					fmt.Fprintln(cmd.OutOrStdout(), "Unchanged, so nothing was sent.")
					return nil
				case v.Hold == "empty" && v.Accepted == nil:
					return errors.New("not sent: the list has no members. If that is right, use --force")
				case v.Hold == "empty" || v.Hold == "shrunk":
					return fmt.Errorf("not sent: the list has %d members, and had %d when the registry last took it. If that is right, use --force", v.Text.Entries, v.Accepted.Entries)
				}
				x, err := s.Send(ctx, v.Object.ID, registry.Order{Way: "shell", Create: create, Seen: v.Hash(), Wait: time.Minute, Log: func(ctx context.Context, tx *sql.Tx, x registry.Sent) error {
					// There is no signed-in person here, so the entry says where it came from.
					_, err := tx.ExecContext(ctx, `INSERT INTO audit_log (action, entity, entity_id, summary, changes) VALUES ('send', 'registry_object', ?, ?, json_object('outcome', json_array(NULL, ?), 'source', json_array(NULL, 'command line')))`, v.Object.ID, v.Object.Name, x.Result)
					return err
				}})
				if err != nil {
					return registryProblem(err)
				}
				if x.Answer != "" {
					fmt.Fprintln(cmd.OutOrStdout(), x.Answer)
				}
				switch x.Result {
				case "accepted":
					fmt.Fprintln(cmd.OutOrStdout(), map[bool]string{true: "Sent by mail.", false: "The registry has accepted it."}[v.Object.Channel == "mail"])
					return nil
				case "waiting":
					fmt.Fprintln(cmd.OutOrStdout(), "The mail server does not take it yet. The running server tries again.")
					return nil
				case "missing":
					return errors.New("the registry does not have this object yet. Create it with --create")
				}
				return errors.New("the registry did not accept it")
			})
		}}
	send.Flags().BoolVar(&create, "create", false, "create the object in the RIPE database, which does not have it yet")
	send.Flags().BoolVar(&force, "force", false, "send also when nothing has changed or members are missing")

	var download bool
	names := &cli.Command{Use: "names [FILE]", Short: "Replace the names of AS numbers with a list from a file", Args: cli.MaximumNArgs(1),
		Long: `Replace the names of AS numbers with a list from a file, for servers that do not
reach the Internet. The list has a line for each number, after a first line that
begins with asn,name,class,cc:

  AS64500,"Example Net",Eyeball,IE

With --download the list comes from the address in the settings, by default
` + registry.NamesSource + `. The server does that by itself every
week, once it is switched on under Settings, Lookups.`,
		RunE: func(cmd *cli.Command, args []string) error {
			if download == (len(args) == 1) {
				return errors.New("name a file, or use --download")
			}
			return with(cmd.Context(), func(s *registry.Service) error {
				ctx := cmd.Context()
				var list []registry.Name
				var skipped int
				var err error
				source := ""
				if download {
					var set struct{ NamesURL, Contact string }
					if err := settings.Read(ctx, s.DB, "lookup", &set); err != nil {
						return err
					}
					source = set.NamesURL
					list, skipped, err = s.FetchNames(ctx, source, set.Contact)
				} else {
					var f *os.File
					if f, err = os.Open(args[0]); err != nil {
						return err
					}
					defer f.Close()
					source = f.Name()
					list, skipped, err = registry.ParseNames(f)
				}
				if err != nil {
					return fmt.Errorf("the stored names are unchanged: %w", err)
				}
				if err := s.StoreNames(ctx, list, skipped, source, nil); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Stored %d names, left out %d lines that could not be used.\n", len(list), skipped)
				return nil
			})
		}}
	names.Flags().BoolVar(&download, "download", false, "fetch the list from the address in the settings")

	c.AddCommand(list, show, diff, send, names)
	return c
}

// registryLook finds an object by its name. The same name can be in several
// registries, so "RIPE::AS-EXAMPLE" works as well.
func registryLook(ctx context.Context, s *registry.Service, name string) (v registry.State, err error) {
	all, err := registry.All(ctx, s.DB)
	if err != nil {
		return v, err
	}
	source, key, named := strings.Cut(strings.ToUpper(name), "::")
	if !named {
		source, key = "", source
	}
	var found []registry.Object
	var known []string
	for _, o := range all {
		known = append(known, o.Name)
		if o.Name == key && (source == "" || o.Source == source) {
			found = append(found, o)
		}
	}
	switch len(found) {
	case 0:
		return v, fmt.Errorf("there is no object %s. There are: %s", name, cmp.Or(strings.Join(known, ", "), "none"))
	case 1:
		return s.Look(ctx, found[0].ID)
	}
	return v, fmt.Errorf("%s is there for several registries. Write %s::%s for one of them", key, found[0].Source, key)
}

func registryNotes(w io.Writer, v registry.State) {
	for _, n := range v.Text.Notes {
		switch n.Code {
		case "bad_set":
			fmt.Fprintf(w, "%s: %q is no name of a set, so the next best stands for it.\n", n.Member, n.Value)
		case "no_number":
			fmt.Fprintf(w, "%s: has no AS number and no set, so it is left out.\n", n.Member)
		}
	}
}

func registryProblem(err error) error {
	if t := (*registry.Trouble)(nil); errors.As(err, &t) {
		if t.Detail != "" {
			return fmt.Errorf("%s: %s", registry.Known[t.Code], t.Detail)
		}
		return errors.New(registry.Known[t.Code])
	}
	return err
}
