package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"peerloom/internal/cli"
	"peerloom/internal/crypt"
	"peerloom/internal/identity"
)

func initCommand() *cli.Command {
	var exchange, username, email string
	var at identity.Locale
	c := &cli.Command{
		Use: "init", Short: "Create the exchange and its first operator", Args: cli.NoArgs,
		Long: "Create the exchange and its first operator.\nThe password is read from standard input, or generated when standard input is empty.",
		RunE: func(cmd *cli.Command, _ []string) error {
			password, err := readPassword()
			if err != nil {
				return err
			}
			generated := password == ""
			if generated {
				password = crypt.RandomKey()
			}
			_, d, err := setup(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			if err := (&identity.Service{DB: d}).Bootstrap(cmd.Context(), exchange, username, email, password, at); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created operator %q.\n", username)
			if generated {
				fmt.Fprintf(cmd.OutOrStdout(), "Password (shown once): %s\n", password)
			}
			return nil
		},
	}
	c.Flags().StringVar(&exchange, "exchange", "", "name of the Internet exchange")
	c.Flags().StringVar(&username, "username", "", "operator username")
	c.Flags().StringVar(&email, "email", "", "operator email address")
	c.Flags().StringVar(&at.Language, "language", "en", "language of letters and mail where nobody chose another: en or zh")
	c.Flags().StringVar(&at.TimeZone, "timezone", "", "time zone of the exchange, such as Asia/Shanghai (default UTC); it decides which day it is")
	for _, f := range []string{"exchange", "username", "email"} {
		c.MarkFlagRequired(f)
	}
	return c
}

// readPassword never blocks on a terminal, where typing would be echoed.
func readPassword() (string, error) {
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice != 0 {
		return "", nil
	}
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return "", sc.Err()
	}
	pw := strings.TrimRight(sc.Text(), "\r")
	if strings.TrimSpace(pw) == "" {
		return "", errors.New("the password on standard input is blank")
	}
	return pw, nil
}
