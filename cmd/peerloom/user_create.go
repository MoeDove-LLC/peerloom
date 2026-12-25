package main

import (
	"errors"
	"fmt"
	"strings"

	"peerloom/internal/api"
	"peerloom/internal/auth"
	"peerloom/internal/cli"
	"peerloom/internal/crypt"
	"peerloom/internal/identity"
)

// userCreateCommand is for scripts, and for the first person of an exchange
// that nobody can sign in to yet.
func userCreateCommand() *cli.Command {
	var u api.ShellUser
	var role string
	c := &cli.Command{
		Use: "create USERNAME", Short: "Create an account for a member or for the exchange", Args: cli.ExactArgs(1),
		Long: "Create an account for a member or for the exchange.\nThe password is read from standard input, or generated when standard input is empty. No mail is sent, so hand it over yourself.",
		Example: `  sudo peerloom-run user create ada --name "Ada Byron" --email ada@example.net --role operator
  sudo peerloom-run user create bob --name "Bob Smith" --email bob@example.org --member examplenet --role manager`,
		RunE: func(cmd *cli.Command, args []string) error {
			if u.Username, u.Role = args[0], identity.Role(role); u.Member == "" && u.Role != identity.Operator {
				return errors.New("name the member with --member, or pass --role operator for the exchange itself")
			}
			_, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			given, err := readPassword()
			if err != nil {
				return err
			}
			password := given
			if password == "" {
				password = crypt.RandomKey()
			} else if err := checkPassword(cmd.Context(), password, u.Username); err != nil {
				return err
			}
			if u.PasswordHash, err = auth.Hash(cmd.Context(), password); err != nil {
				return err
			}
			member, err := (&api.API{DB: d}).PeopleFromShell(cmd.Context(), u)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created %q as %s of %s.\n", strings.ToLower(u.Username), role, member)
			if given == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Password (shown once): %s\n", password)
			}
			return nil
		},
	}
	c.Flags().StringVar(&u.Name, "name", "", "name of the person")
	c.Flags().StringVar(&u.Email, "email", "", "email address")
	c.Flags().StringVar(&u.Member, "member", "", "code name of the member; left out, an operator belongs to the exchange itself")
	c.Flags().StringVar(&role, "role", "viewer", "viewer reads, manager also changes and invites people, operator runs the exchange")
	c.Flags().BoolVar(&u.Separate, "separate", false, "make another account although the email address belongs to one already")
	for _, f := range []string{"name", "email"} {
		c.MarkFlagRequired(f)
	}
	return c
}
