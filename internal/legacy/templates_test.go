package legacy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moveOwnSkin imports the fixture with these files in a skin of the older system.
func moveOwnSkin(t *testing.T, env string, files map[string]string) (Options, string) {
	t.Helper()
	o, rep := target(t), &Report{}
	o.Files = oldInstallation(t)
	if err := os.WriteFile(filepath.Join(o.Files, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		mode := os.FileMode(0o600)
		if body == "closed" {
			mode = 0
		}
		name = filepath.Join(o.Files, "resources/skins", name)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	if files != nil { // a link to a place that was not copied
		if err := os.Symlink("/srv/elsewhere/as43", filepath.Join(o.Files, "resources/skins/ours/api/v4/router/server/bird2/f_import_as43.foil.php")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	return o, text(t, rep)
}

func TestOwnSkin(t *testing.T) {
	const licence = "<?php\n/*\n * Copyright (C) somebody\n */\n?>\n"
	o, out := moveOwnSkin(t, "VIEW_SKIN=ours", map[string]string{
		"ours/api/v4/router/server/bird2/f_import_as64500.foil.php":      licence + "\n    # do not announce to one of them\n    bgp_community.add((0,64501));\r\n",
		"ours/api/v4/router/server/bird2-2025/f_import_as64500.foil.php": licence + "\n    # do not announce to one of them\n    bgp_community.add((0,64501));\n",
		"ours/api/v4/router/server/bird2/f_export_as64500.foil.php":      "if (bgp_path.first = 64501 ) then reject;",
		"ours/api/v4/router/collector/bird2/import-pre-extra.foil.php":   "<?php if( $t->int['autsys'] == 1 ): ?>\nreturn true;\n<?php endif; ?>\n",
		"ours/api/v4/router/as112/bird/custom-neighbors.foil.php":        "include \"/usr/local/etc/bird/<?= $t->router->handle ?>-local.conf\";\n",
		"ours/api/v4/router/as112/bird2/footer.foil.php":                 licence + "\n# protocol bgp x { }\n",
		"ours/api/v4/router/server/bird2/footer.foil.php":                "protocol bgp monitor {\n  password \"hunter2\";\n}\n",
		"ours/api/v4/router/collector/bird2/footer.foil.php":             "protocol bgp monitor {\n",
		"ours/api/v4/router/server/bird2/header.foil.php":                "log syslog all;",
		"ours/api/v4/nagios/customers/icinga.foil.php":                   "x",
		"ours/api/v4/dns/bind-full.foil.php":                             "x",
		"ours/customer/emails/welcome-email.blade.php":                   "Welcome {{ $c->name }}",
		"ours/user/emails/welcome.blade.php":                             "x",
		"ours/patch-panel-port/loa.foil.php":                             "x",
		"ours/content/0/support.foil.php":                                "<?= $t->hours ?>",
		"ours/switches/list.foil.php":                                    "x",
		"ours/api/v4/router/server/bird2/f_import_as42.foil.php":         "closed",
		"ours/.gitignore": "*",
		"example/api/v4/router/server/bird2/f_import_as64999.foil.php": "reject;",
	})
	expect(t, o.DB, strings.Join([]string{
		"bird-head|as112|-|as112/bird/custom-neighbors|include \"/usr/local/etc/bird/{{.Router.Handle}}-local.conf\";\n|0",
		"bird-export|server|64500|server/bird2/f_export_as64500|if (bgp_path.first = 64501 ) then reject;\n|0",
		"bird-import-first|server|64500|server/bird2/f_import_as64500|# do not announce to one of them\n    bgp_community.add((0,64501));\n|0",
	}, "\n"), `SELECT target, router_kind, asn, name, body, enabled FROM templates ORDER BY id`)
	for _, said := range []string{
		"Files of your own that changed the older system, and what does their work here\n  - From resources/skins/ours.\n",
		"api/v4/router/as112/bird/custom-neighbors.foil.php, api/v4/router/server/bird2/f_export_as64500.foil.php, api/v4/router/server/bird2/f_import_as64500.foil.php, api/v4/router/server/bird2-2025/f_import_as64500.foil.php: taken over as lines of your own, switched off",
		"api/v4/router/server/bird2-2025/f_import_as64500.foil.php: the older system never read these files",
		"api/v4/router/collector/bird2/import-pre-extra.foil.php: these lines are made by a program. Write them again under Administration, Own templates",
		"api/v4/router/as112/bird2/footer.foil.php: nothing: there are only comments in it",
		"api/v4/router/server/bird2/footer.foil.php: these lines hold a password.",
		"api/v4/router/collector/bird2/footer.foil.php: these lines are no complete statements of BIRD.",
		"api/v4/router/server/bird2/header.foil.php: the configuration of routers, which Peerloom writes itself.",
		"api/v4/nagios/customers/icinga.foil.php: a template of your own for Nagios: members",
		"api/v4/dns/bind-full.foil.php: a template of your own for reverse DNS",
		"customer/emails/welcome-email.blade.php: the welcome mail",
		"user/emails/welcome.blade.php: the mails about accounts",
		"patch-panel-port/loa.foil.php: the mails and letters about cross-connects",
		"content/0/support.foil.php: the pages under Administration, Own pages.",
		"api/v4/router/server/bird2/f_import_as42.foil.php, api/v4/router/server/bird2/f_import_as43.foil.php: could not be read.",
		"switches/list.foil.php: nothing: the pages themselves cannot be changed here",
		"Lines for the configuration of routers came over from the skin \"ours\" and are switched off: 3.",
	} {
		if !strings.Contains(out, said) {
			t.Errorf("the report does not say %q:\n%s", said, out)
		}
	}
	for _, never := range []string{"hunter2", "gitignore", "64999"} {
		if strings.Contains(out, never) {
			t.Errorf("the report says %q", never)
		}
	}
}

func TestSkinThatWasNotCopied(t *testing.T) {
	o, out := moveOwnSkin(t, "VIEW_SKIN=ours", nil)
	if !strings.Contains(out, "files of its own from the skin \"ours\", but resources/skins/ours was not found below") {
		t.Errorf("report:\n%s", out)
	}
	expect(t, o.DB, "0", `SELECT count(*) FROM templates`)
	// The older system came with an empty one of this name, and a name leads nowhere else.
	for _, env := range []string{"", "VIEW_SKIN=placeholder", "VIEW_SKIN="} {
		if _, out := moveOwnSkin(t, env, map[string]string{"placeholder/x.foil.php": "x"}); strings.Contains(out, "skin") {
			t.Errorf("%q:\n%s", env, out)
		}
	}
	if _, out := moveOwnSkin(t, "VIEW_SKIN=../../storage", nil); !strings.Contains(out, "resources/skins/storage was not found") {
		t.Errorf("a name with a path:\n%s", out)
	}
}
