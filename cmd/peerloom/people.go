package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"peerloom/internal/auth"
	"peerloom/internal/cli"
	"peerloom/internal/crypt"
	"peerloom/internal/identity"
)

// userCommand is the way back in when nobody can sign in to help: whoever can
// run it can read the database anyway.
func userCommand() *cli.Command {
	root := &cli.Command{Use: "user", Short: "Create accounts, and help people who cannot sign in"}
	var dropCodes bool
	password := &cli.Command{
		Use: "set-password USERNAME", Short: "Set a new password and sign the user out everywhere", Args: cli.ExactArgs(1),
		Long: "Set a new password and sign the user out everywhere.\nThe password is read from standard input, or generated when standard input is empty.",
		RunE: func(cmd *cli.Command, args []string) error {
			given, err := readPassword()
			if err != nil {
				return err
			}
			next := given
			if next == "" {
				next = crypt.RandomKey()
			} else if err := checkPassword(cmd.Context(), next, args[0]); err != nil {
				return err
			}
			hash, err := auth.Hash(cmd.Context(), next)
			if err != nil {
				return err
			}
			changes := []string{`UPDATE users SET password_hash = ?2, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id = ?1`, `DELETE FROM sessions WHERE user_id = ?1 OR actor_id = ?1`, `DELETE FROM password_resets WHERE user_id = ?1`,
				`DELETE FROM email_changes WHERE user_id = ?1`, unlockPassword}
			if dropCodes {
				changes = append(changes, `DELETE FROM totp WHERE user_id = ?1`, `DELETE FROM recovery_codes WHERE user_id = ?1`)
			}
			if err := changeUser(cmd.Context(), args[0], "password_set_from_shell", hash, changes); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Password of %q changed.\n", args[0])
			if given == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Password (shown once): %s\n", next)
			}
			return nil
		},
	}
	password.Flags().BoolVar(&dropCodes, "remove-second-factor", false, "also turn off two-step sign-in, for a lost phone without recovery codes")
	unlock := &cli.Command{
		Use: "unlock USERNAME", Short: "Lift locks caused by wrong passwords or codes", Args: cli.ExactArgs(1),
		RunE: func(cmd *cli.Command, args []string) error {
			if err := changeUser(cmd.Context(), args[0], "unlocked_from_shell", "", []string{unlockPassword, `DELETE FROM app_password_throttle WHERE username = (SELECT username FROM users WHERE id = ?1)`, `UPDATE totp SET failures = 0, notified_at = NULL WHERE user_id = ?1`}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%q is unlocked.\n", args[0])
			return nil
		},
	}
	rule := &cli.Command{
		Use: "lift-two-step-rule", Short: "Stop demanding two-step sign-in from any role", Args: cli.NoArgs,
		Long: "Stop demanding two-step sign-in from any role.\nPeople who use it keep it. This is the way back when nobody can finish setting it up, for example because the clock of this server is wrong.",
		RunE: func(cmd *cli.Command, _ []string) error {
			_, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			for _, q := range []string{`UPDATE settings SET value = json_remove(value, '$.twoStepOperator', '$.twoStepManager', '$.twoStepViewer'), updated_by = NULL, updated_by_username = NULL, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE key = 'security'`,
				`INSERT INTO audit_log (action, entity, summary) VALUES ('two_step_rule_lifted_from_shell', 'settings', 'security')`} {
				if _, err := d.ExecContext(cmd.Context(), q); err != nil {
					return err
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "No role needs two-step sign-in any more.")
			return nil
		},
	}
	root.AddCommand(password, unlock, rule)
	root.AddCommand(userCreateCommand())
	return root
}

func checkPassword(ctx context.Context, password, username string) error {
	_, d, err := existing(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	code, err := (&identity.Service{DB: d}).CheckPassword(ctx, password, username)
	if err == nil && code != "" {
		err = fmt.Errorf("that password is not acceptable: %s", strings.ReplaceAll(code, "_", " "))
	}
	return err
}

const unlockPassword = `DELETE FROM login_throttle WHERE username = (SELECT username FROM users WHERE id = ?1)`

// changeUser runs the statements for one user, with ?1 the id and ?2 extra,
// and logs the action without an actor.
func changeUser(ctx context.Context, username, action, extra string, statements []string) error {
	_, d, err := existing(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("there is no user %q", username)
	}
	if err != nil {
		return err
	}
	for _, q := range statements {
		if _, err := tx.ExecContext(ctx, q, id, extra); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (action, entity, entity_id, summary) VALUES (?, 'user', ?, ?)`, action, id, username); err != nil {
		return err
	}
	return tx.Commit()
}
