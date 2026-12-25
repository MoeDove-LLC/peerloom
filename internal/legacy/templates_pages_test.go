package legacy

import (
	"strings"
	"testing"
)

func TestSkinPages(t *testing.T) {
	o, out := moveOwnSkin(t, "VIEW_SKIN=ours", map[string]string{
		"ours/content/0/support.foil.php":  "<?php /* licence */ ?>\n<h1>How to reach us</h1>\n<p>Write to <a href=\"mailto:noc@example.net\">us</a>.</p>",
		"ours/content/1/switches.foil.php": "<p>按规则配置端口。</p>",
		"ours/content/1/mine.foil.php":     "<p><?= $t->user ?></p>",
	})
	expect(t, o.DB, "support|How to reach us||Write to [us](<mailto:noc@example.net>).||operator|0\nswitches||switches||按规则配置端口。|operator|0", `SELECT slug, title_en, title_zh, body_en, body_zh, min_role, in_menu FROM pages ORDER BY slug`)
	for _, said := range []string{"content/0/support.foil.php, content/1/switches.foil.php: taken over as pages that only operators see", "content/1/mine.foil.php: the pages under Administration, Own pages."} {
		if !strings.Contains(out, said) {
			t.Errorf("the report does not say %q:\n%s", said, out)
		}
	}
}
