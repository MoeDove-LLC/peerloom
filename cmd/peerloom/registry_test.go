package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"peerloom/internal/crypt"
)

func TestRegistryCommand(t *testing.T) {
	dir, run := shell(t)
	if _, err := run(registryCommand(), "", "list"); err == nil || !strings.Contains(err.Error(), "no database here") {
		t.Errorf("without a database: %v", err)
	}
	cfg, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	box, err := crypt.NewBox(cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run(registryCommand(), "", "list"); err != nil || !strings.Contains(out, "no objects yet") {
		t.Errorf("%s %v", out, err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,as_set_v4) VALUES (2,'Example Net','ex','Ex','full',64500,'AS-EXAMPLE'),(3,'Other','ot','Ot','full',64501,'AS-?');
		INSERT INTO ports (id,member_id) VALUES (1,2),(2,3); INSERT INTO port_links (port_id,state) VALUES (1,'connected'),(2,'connected');
		INSERT INTO registry_objects (id,kind,name,channel,source,before,members) VALUES (1,'as-set','AS-SET-IX','ripe','RIPE','descr: Members','connected'),(2,'as-set','AS-SET-IX','mail','RADB','','none');
		INSERT INTO registry_sends (object_id,target,at,way,result,body,entries) VALUES (1,'ripe RIPE as-set AS-SET-IX','2026-01-01T00:00:00Z','job','accepted','as-set: AS-SET-IX' || char(10) || 'descr: Members' || char(10) || 'members: AS64509' || char(10) || 'source: RIPE' || char(10),1)`); err != nil {
		t.Fatal(err)
	}
	// Only the object goes to standard output, so that it can be used as a file.
	c := registryCommand()
	out, notes := &strings.Builder{}, &strings.Builder{}
	c.SetArgs([]string{"show", "RIPE::as-set-ix"})
	c.SetOut(out)
	c.SetErr(notes)
	if err := c.ExecuteContext(t.Context()); err != nil || out.String() != "as-set:         AS-SET-IX\ndescr:          Members\nmembers:        AS-EXAMPLE\nmembers:        AS64501\nsource:         RIPE\n" || !strings.Contains(notes.String(), `Other: "AS-?" is no name of a set`) {
		t.Errorf("%v\n%s\n%s", err, out, notes)
	}
	if out, err := run(registryCommand(), "", "list"); err != nil || !strings.Contains(out, "changed") || !strings.Contains(out, "never sent") {
		t.Errorf("%s %v", out, err)
	}
	if out, err := run(registryCommand(), "", "diff", "RIPE::AS-SET-IX"); err == nil || !strings.Contains(out, "- members: AS64509\n+ members:        AS-EXAMPLE\n") {
		t.Errorf("%s %v", out, err)
	}
	for want, args := range map[string][]string{
		"for several registries":        {"show", "AS-SET-IX"},
		"There are: AS-SET-IX":          {"show", "AS-NONE"},
		"is not switched on":            {"send", "RIPE::AS-SET-IX"},
		"is not switched on under":      {"diff", "--registry", "RIPE::AS-SET-IX"},
		"no mail address of a registry": {"send", "RADB::AS-SET-IX"},
		"nothing was accepted":          {"diff", "RADB::AS-SET-IX"},
		"cannot be read":                {"diff", "--registry", "RADB::AS-SET-IX"},
		"name a file, or use":           {"names"},
	} {
		if out, err := run(registryCommand(), "", args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
	// A list that has lost its members needs --force, also from a timer.
	if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('registry', json_object('ripe', json('true'), 'ripeKeyEnc', ?)); `, box.Seal("settings:registry:ripeKey", "k")); err != nil {
		t.Fatal(err)
	}
	d.Exec(`UPDATE port_links SET state = 'disabled'`)
	if _, err := run(registryCommand(), "", "send", "RIPE::AS-SET-IX"); err == nil || !strings.Contains(err.Error(), "the list has 0 members, and had 1") {
		t.Errorf("an empty list: %v", err)
	}
	// The same goes for one that nobody has sent yet: the registry may have a full one.
	d.Exec(`DELETE FROM registry_sends`)
	if _, err := run(registryCommand(), "", "send", "RIPE::AS-SET-IX"); err == nil || !strings.Contains(err.Error(), "the list has no members") {
		t.Errorf("an empty list that was never sent: %v", err)
	}

	file := filepath.Join(dir, "asns.csv")
	os.WriteFile(file, []byte("asn,name,class,cc\nAS15169,Google,Content,US\nAS1\n"), 0o600)
	if out, err := run(registryCommand(), "", "names", file); err != nil || !strings.Contains(out, "Stored 1 names, left out 1 lines") {
		t.Errorf("%s %v", out, err)
	}
	os.WriteFile(file, []byte("something else"), 0o600)
	if _, err := run(registryCommand(), "", "names", file); err == nil || !strings.Contains(err.Error(), "the stored names are unchanged") {
		t.Errorf("another file: %v", err)
	}
	var name string
	if d.QueryRow(`SELECT name FROM as_names`).Scan(&name); name != "Google" {
		t.Errorf("stored: %q", name)
	}
}
