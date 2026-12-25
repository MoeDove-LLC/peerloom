package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
)

// ShellUser is an account that somebody makes on the server's shell. The rules
// are those of the form.
type ShellUser struct {
	Username, Name, Email string
	Role                  identity.Role
	Member                string // code name; empty means the exchange itself, for an operator
	PasswordHash          string
	Separate              bool // make another account although the address is known
}

// PeopleFromShell makes the account and returns the name of its member. The
// error is a sentence for whoever typed the command.
func (a *API) PeopleFromShell(ctx context.Context, u ShellUser) (member string, err error) {
	c := check{}
	in := peopleInput{Username: u.Username, Name: u.Name, Email: u.Email, Language: "en"}
	in.validate(c)
	err = c.err()
	if err == nil {
		err = a.tx(ctx, func(tx *sql.Tx) error {
			var id int64
			find := `SELECT id, name FROM members WHERE short_name = ?`
			if u.Member == "" && u.Role == identity.Operator {
				find = `SELECT id, name FROM members WHERE kind = 'internal' AND ?1 = '' ORDER BY id LIMIT 1`
			}
			if err := tx.QueryRowContext(ctx, find, u.Member).Scan(&id, &member); errors.Is(err, sql.ErrNoRows) {
				return httpx.Invalid(map[string]string{"memberId": "missing"})
			} else if err != nil {
				return err
			}
			if err := peopleCheckRole(ctx, tx, id, u.Role); err != nil {
				return err
			}
			var known sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT group_concat(username, ', ' ORDER BY username) FROM users WHERE email = ? COLLATE NOCASE`, in.Email).Scan(&known); err != nil {
				return err
			}
			if known.String != "" && !u.Separate {
				return fmt.Errorf("%s belongs to an account already: %s. Give that one another member in the interface, or pass --separate", in.Email, known.String)
			}
			var user int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO users (username, name, email, password_hash, default_member_id, prefs) VALUES (?1,?2,?3,?4,?5,json_object('language', `+settings.Language+`)) RETURNING id`,
				in.Username, in.Name, in.Email, u.PasswordHash, id).Scan(&user); err != nil {
				return taken(err, "users.username", "username")
			}
			for _, q := range []string{`INSERT INTO memberships (user_id, member_id, role) VALUES (?1, ?2, ?3)`, `INSERT INTO audit_log (action, entity, entity_id, member_id, summary, changes) VALUES ('created_from_shell', 'user', ?1, ?2, ?4, json_object('role', json_array(NULL, ?3)))`} {
				if _, err := tx.ExecContext(ctx, q, user, id, u.Role, in.Username); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if e := (*httpx.Error)(nil); errors.As(err, &e) && len(e.Fields) > 0 {
		var said []string
		for _, field := range slices.Sorted(maps.Keys(e.Fields)) {
			said = append(said, peopleShellWords(field, e.Fields[field]))
		}
		return "", errors.New(strings.Join(said, "; "))
	}
	return member, err
}

// peopleShellWords says in English what the interface says in its own texts.
func peopleShellWords(field, code string) string {
	if s := map[string]string{
		"username.username": "a username has 3 or more small letters, digits, dots, dashes and underscores", "username.taken": "this username is taken", "email.email": "--email is not a mail address",
		"memberId.missing": "no member has this code name. The page of a member shows it", "role.invalid": "--role is viewer, manager or operator",
		"role.operator_internal": "operators belong to the exchange itself. Leave --member out", "role.operator_leaving": "the member of the exchange itself has a leave date",
	}[field+"."+code]; s != "" {
		return s
	}
	return "--" + field + ": " + strings.ReplaceAll(code, "_", " ")
}
