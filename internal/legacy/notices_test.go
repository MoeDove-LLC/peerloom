package legacy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moveSkin imports the fixture with the files of a skin called "own".
func moveSkin(t *testing.T, env string, skin map[string]string) (Options, string) {
	t.Helper()
	o, rep := target(t), &Report{}
	o.Files = oldInstallation(t)
	for name, body := range skin {
		p := filepath.Join(o.Files, "resources/skins/own", name+".foil.php")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(o.Files, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	return o, text(t, rep)
}

const noticesNow = `SELECT place, text_en, text_zh, shown FROM notices WHERE text_en || text_zh <> '' ORDER BY id`

// What an exchange had written on pages comes along for somebody to look at.
func TestNoticesOfASkin(t *testing.T) {
	o, out := moveSkin(t, "VIEW_SKIN=own", map[string]string{
		"dashboard/dashboard-info":         "<?php /** the notice of the exchange */ ?>\n<div class=\"alert alert-info\"><b>New:</b> see the <a href='https://ix.example/fees?a=1&amp;b=2'>fees</a>.</div>\n",
		"rs-filter/introduction":           "<p>修改在十分钟内生效</p>",
		"layer2-address/customer-edit-msg": "<p>Hello <?= $this->ee( $name ) ?></p>",
		"layouts/footer-content":           "<footer>\n<p>&copy; Example IX</p>\n<p>Company 1</p></footer>",
		"layouts/header-documentation":     `<li><a href="#" class="dropdown-toggle">Documentation</a><a class="dropdown-item" href="https://ix.example/wiki"><i class="fa fa-book"></i> Our <em>wiki</em></a><a href="<?= route( 'x' ) ?>">Rules</a><a href="/content/1/switches">Switches</a></li>`,
		"layouts/staff-links":              `<a href="javascript:alert(1)">No</a><a href='http://wiki.ix.example:8080/'>同事维基</a>`,
	})
	expect(t, o.DB, "home|**New:** see the [fees](<https://ix.example/fees?a=1&b=2>).||0\nrules||修改在十分钟内生效|0\nfooter|© Example IX Company 1||0", noticesNow)
	expect(t, o.DB, "Our wiki||https://ix.example/wiki|operator|1\nSwitches||/content/1/switches|operator|2\n|同事维基|http://wiki.ix.example:8080/|operator|3", `SELECT label_en, label_zh, url, min_role, position FROM menu_links ORDER BY id`)
	for _, want := range []string{
		`Texts from the skin "own" came over and are switched off: Home page of members, Route server rules, Footer.`, `came over: 3. Only operators see them`, `whose name or address cannot be used here: Rules, No. Add them again`, `hold a program and were left out: layer2-address/customer-edit-msg.`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q:\n%s", want, out)
		}
	}
}

// When rules take effect was a setting that members read, so it stays on.
func TestDelayOfTheRulesStaysVisible(t *testing.T) {
	const delay = "IXP_FE_RS_FILTERS_TIME_TO_LIVE=\"Changes are <b>live</b> within 10 minutes_\"\n"
	o, out := moveSkin(t, delay, nil)
	expect(t, o.DB, `rules|Changes are **live** within 10 minutes\_||1`, noticesNow)
	if !strings.Contains(out, "stands above those rules here as well") || strings.Contains(out, "TIME_TO_LIVE") {
		t.Errorf("the report:\n%s", out)
	}
	o, _ = moveSkin(t, delay+"VIEW_SKIN=own", map[string]string{"rs-filter/introduction": "Ask us"})
	expect(t, o.DB, "rules|Changes are **live** within 10 minutes\\_\n\nAsk us||0", noticesNow)

	for _, env := range []string{"VIEW_SKIN=placeholder", "VIEW_SKIN=", "IXP_FE_RS_FILTERS_TIME_TO_LIVE=null", "APP_TIMEZONE=UTC"} {
		o, out := moveSkin(t, env, nil)
		if expect(t, o.DB, "", noticesNow); strings.Contains(out, "Notices and links") {
			t.Errorf("%s: %s", env, out)
		}
	}
	if o, out := moveSkin(t, "VIEW_SKIN=elsewhere", nil); strings.Count(out, `"elsewhere", but resources/skins/elsewhere was not found below `+o.Files) != 1 {
		t.Errorf("a skin without its files: %s", out)
	}
	o, out = moveSkin(t, "VIEW_SKIN=own", map[string]string{"layouts/footer-content": strings.Repeat("long ", 100)})
	if expect(t, o.DB, "", noticesNow); !strings.Contains(out, "resources/skins/own/layouts/footer-content.foil.php is too long") {
		t.Errorf("a long footer: %s", out)
	}
}

// A footer here is one line, and a skin can hold files that nobody can read.
func TestNoticesOfAnOddSkin(t *testing.T) {
	o, out := moveSkin(t, "VIEW_SKIN=own", map[string]string{
		"layouts/footer-content":         "<h5>Example IX</h5><ul><li>Street 1</li><li><a href='/content/0/support'>Support</a></li></ul>One<br>two \\ - x",
		"layouts/staff-links.foil.php/x": "a directory in the place of a file",
		"dashboard/x":                    "",
	})
	expect(t, o.DB, "footer|Example IX Street 1 [Support](</content/0/support>) One two \\\\ - x||0", noticesNow)
	if !strings.Contains(out, "layouts/staff-links.foil.php could not be read") {
		t.Errorf("the report:\n%s", out)
	}
	o, rep := target(t), &Report{}
	o.Files = oldInstallation(t)
	dir := filepath.Join(o.Files, "resources/skins/own/dashboard")
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.Symlink("/etc/passwd", filepath.Join(dir, "dashboard-info.foil.php")), os.WriteFile(filepath.Join(o.Files, ".env"), []byte("VIEW_SKIN=own"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), o, edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	if expect(t, o.DB, "", noticesNow); !strings.Contains(text(t, rep), "dashboard/dashboard-info.foil.php could not be read") {
		t.Errorf("the report:\n%s", text(t, rep))
	}
}

func TestMarkdownOf(t *testing.T) {
	for raw, want := range map[string]string{
		"<h2>Fees</h2><p>One<br/>two</p>\n\n<ul>\n <li>a <strong> b </strong>c</li>\n <li> </li><li><a href=\"mailto:noc@ix.example\">us</a></li></ul>end": "## Fees\n\nOne\\\ntwo\n\n- a  **b** c\n\n- [us](<mailto:noc@ix.example>)\n\nend",
		"a * b _c_ [d] &lt;e&gt; `f` \\":                                                    "a \\* b \\_c\\_ \\[d\\] \\<e> \\`f\\` \\\\",
		"<script>alert(1)</script><style>p{}</style><!-- <p>no</p> -->yes":                  "yes",
		`<a href="javascript:alert(1)">no</a> <a>none</a> <a href="/.//evil.example">x</a>`: "no none x",
		"<b><i class=\"icon\"></i></b><b><a href=/docs>in</a>side</b></b><i>open":           "**[in](</docs>)side**open",
	} {
		if got := markdownOf(raw); got != want {
			t.Errorf("%q\n got: %q\nwant: %q", raw, got, want)
		}
	}
}
