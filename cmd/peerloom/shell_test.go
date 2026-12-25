package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"peerloom/internal/cli"
	"peerloom/internal/db"
	"peerloom/internal/identity"
)

// shell runs commands against a data directory of their own, with input as
// what is typed or piped in.
func shell(t *testing.T) (dir string, run func(c *cli.Command, input string, args ...string) (string, error)) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("PEERLOOM_DATA", dir)
	return dir, func(c *cli.Command, input string, args ...string) (string, error) {
		t.Helper()
		name := filepath.Join(t.TempDir(), "stdin")
		if err := os.WriteFile(name, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		stdin := os.Stdin
		os.Stdin = f
		defer func() { os.Stdin = stdin }()
		out := &bytes.Buffer{}
		c.SetArgs(args)
		c.SetOut(out)
		c.SetErr(out)
		err = c.ExecuteContext(t.Context())
		return out.String(), err
	}
}

func TestUserCreateCommand(t *testing.T) {
	dir, run := shell(t)
	if _, err := run(userCommand(), "", "create", "ada", "--name", "Ada", "--email", "ada@example.net", "--role", "operator"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("the command left %v in an empty directory", left)
	}
	_, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	id := &identity.Service{DB: d}
	if err := id.Bootstrap(t.Context(), "Test IX", "ada", "ada@example.net", "the first password", identity.Locale{Language: "zh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (2,'Example Net','examplenet','Example','full',64500)`); err != nil {
		t.Fatal(err)
	}
	out, err := run(userCommand(), "", "create", "Bob", "--name", "Bob Smith", "--email", "bob@example.org", "--member", "examplenet", "--role", "manager")
	if err != nil {
		t.Fatal(out, err)
	}
	_, password, shown := strings.Cut(strings.TrimSpace(out), "(shown once): ")
	if !shown || !strings.Contains(out, `Created "bob" as manager of Example Net.`) {
		t.Fatal(out)
	}
	if _, p, err := id.Login(t.Context(), identity.Attempt{Username: "bob", Password: password}); err != nil || p.Role != identity.Manager || p.MemberID != 2 {
		t.Errorf("sign in: %+v %v", p, err)
	}
	if out, err = run(userCommand(), "a long pass phrase\n", "create", "cleo", "--name", "Cleo", "--email", "cleo@example.net", "--role", "operator"); err != nil || strings.Contains(out, "long pass") {
		t.Fatal(out, err)
	}
	if _, p, err := id.Login(t.Context(), identity.Attempt{Username: "cleo", Password: "a long pass phrase"}); err != nil || p.Role != identity.Operator {
		t.Errorf("sign in: %+v %v", p, err)
	}
	var left string
	d.QueryRow(`SELECT (SELECT group_concat(prefs, '') FROM users WHERE id > 1) || (SELECT group_concat(action || ' ' || summary || ' ' || member_id, ', ') FROM audit_log WHERE action LIKE '%shell')`).Scan(&left)
	if left != `{"language":"zh"}{"language":"zh"}created_from_shell bob 2, created_from_shell cleo 1` {
		t.Errorf("stored: %s", left)
	}
	for want, args := range map[string][]string{
		"name the member":                  {"dora", "--name", "D", "--email", "d@example.net"},
		"no member has this code name":     {"dora", "--name", "D", "--email", "d@example.net", "--member", "nobody"},
		"belong to the exchange itself":    {"dora", "--name", "D", "--email", "d@example.net", "--member", "examplenet", "--role", "operator"},
		"is viewer, manager or operator":   {"dora", "--name", "D", "--email", "d@example.net", "--member", "examplenet", "--role", "king"},
		"is taken":                         {"bob", "--name", "D", "--email", "d@example.net", "--member", "examplenet"},
		"small letters":                    {"d o", "--name", "D", "--email", "d@example.net", "--member", "examplenet"},
		"not a mail address":               {"dora", "--name", "D", "--email", "example.net", "--member", "examplenet"},
		"belongs to an account already: b": {"dora", "--name", "D", "--email", "BOB@example.org", "--member", "examplenet"},
		"email":                            {"dora", "--name", "D", "--member", "examplenet"},
	} {
		if out, err := run(userCommand(), "", append([]string{"create"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
	if _, err := run(userCommand(), "short\n", "create", "dora", "--name", "D", "--email", "d@example.net", "--member", "examplenet"); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Errorf("a short password: %v", err)
	}
	if out, err := run(userCommand(), "", "create", "dora", "--name", "D", "--email", "bob@example.org", "--member", "examplenet", "--separate"); err != nil {
		t.Error(out, err)
	}
}

func TestRouterConfigCommand(t *testing.T) {
	dir, run := shell(t)
	if _, err := run(routerCommand(), "", "config", "rs1"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "files")); err == nil {
		t.Error("the command made a data directory")
	}
	_, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(routerCommand(), "", "config", "rs1"); err == nil || !strings.Contains(err.Error(), "no routers yet") {
		t.Errorf("without routers: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'Main','main'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan');
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (1,'rs1',1,4,'server','RS1','rs1','192.0.2.1','192.0.2.1',64999,'bird2'),(2,'old',1,4,'server','Old','old','192.0.2.2','192.0.2.2',64999,'bird1')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	out, err := run(routerCommand(), "", "config", "rs1")
	if err != nil || !strings.Contains(out, "router id 192.0.2.1;") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := run(routerCommand(), "", "config", "rs9"); err == nil || !strings.Contains(err.Error(), "There are: old, rs1") {
		t.Errorf("a wrong handle: %v", err)
	}
	if _, err := run(routerCommand(), "", "config", "old"); err == nil || !strings.Contains(err.Error(), "BIRD 2.14 or newer") {
		t.Errorf("a router with BIRD 1: %v", err)
	}
	// Looking changes nothing.
	d, err = db.Open(filepath.Join(dir, "peerloom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var touched int
	if d.QueryRow(`SELECT (SELECT count(*) FROM audit_log) + (SELECT count(*) FROM routers WHERE update_started_at IS NOT NULL OR updated_at IS NOT NULL)`).Scan(&touched); touched != 0 {
		t.Error("printing a configuration left a trace")
	}
}

func TestMailingListCommand(t *testing.T) {
	_, run := shell(t)
	if _, err := run(mailingListCommand(), "", "subscribers", "news"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	_, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := (&identity.Service{DB: d}).Bootstrap(t.Context(), "Test IX", "ada", "ada@example.net", "the first password", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	say := func(want, input string, args ...string) {
		t.Helper()
		if out, err := run(mailingListCommand(), input, args...); err != nil || out != want {
			t.Errorf("%v: %q %v, want %q", args, out, err, want)
		}
	}
	refuse := func(want string, args ...string) {
		t.Helper()
		// Whatever is printed here ends up on a list, so a failure prints nothing.
		if out, err := run(mailingListCommand(), "", args...); err == nil || out != "" || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %q %v, want %q", args, out, err, want)
		}
	}
	refuse("no mailing lists", "subscribers", "news")
	refuse("no mailing lists", "sync-script", "--mailman", "2")
	if _, err := d.Exec(`INSERT INTO mailing_lists (handle,name,address) VALUES ('news','News','news@lists.example.net')`); err != nil {
		t.Fatal(err)
	}
	refuse("not found", "subscribers", "other")
	say("", "", "subscribers", "news")
	say("subscribed: ada@example.net\nunknown: bob@example.org\n", "ada@example.net\nbob@example.org\n", "init", "news")
	say("ada@example.net\n", "", "subscribers", "news")
	say("[]\n", "", "unsubscribed", "news", "--format", "json")
	say(`{"skipped":["ada@example.net"],"subscribed":[],"unsubscribed":[],"unknown":[]}`+"\n", "ada@example.net", "init", "news", "--format=json")
	refuse("text or json", "subscribers", "news", "--format", "xml")
	refuse("needs --mailman", "sync-script")
	refuse("2 or 3", "sync-script", "--mailman", "4")
	for version, want := range map[string]string{"2": "step 'news' 'news' || status=1", "3": "step 'news' 'news@lists.example.net' || status=1"} {
		if out, err := run(mailingListCommand(), "", "sync-script", "--mailman", version); err != nil || !strings.HasPrefix(out, "#!/bin/sh\n") || !strings.Contains(out, want) {
			t.Errorf("Mailman %s: %v\n%s", version, err, out)
		}
	}
	var log string
	if err := d.QueryRow(`SELECT action || ' ' || entity || ' ' || summary || ' ' || changes FROM audit_log WHERE actor_id IS NULL AND action = 'match'`).Scan(&log); err != nil || log != `match mailing_list News {"subscribed":[null,1]}` {
		t.Errorf("the log says %q %v", log, err)
	}
}
