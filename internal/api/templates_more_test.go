package api

import (
	"strings"
	"testing"

	"peerloom/internal/snmp"
	tmpl "peerloom/internal/texts"
)

// The outputs of other parts, with templates of the exchange, over their addresses.
func TestOwnOutputsOfOtherParts(t *testing.T) {
	h := templateLab(t)
	h.exec(`UPDATE switch_ports SET if_name = name; UPDATE switches SET snmp_community_enc = ? WHERE id = 1`, h.Box.Seal(snmp.CommunityPlace(1), "public"))
	for _, o := range templateOutputs {
		if _, err := tmpl.Render(o.standard(), o.sample); err != nil {
			t.Errorf("%s: %v", o.name, err)
		}
	}
	d, err := h.smokepingRead(t.Context(), 1, 4, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Targets) != 2 {
		t.Errorf("targets: %+v", d.Targets)
	}
	h.must(200, "op", "POST", "/templates", obj{"kind": "output", "target": "smokeping", "name": "ours", "body": "{{range .Targets}}{{.Element}} {{.Address}}\n{{end}}"}, nil)
	const at = "/admin/api/v4/grapher/config?backend=smokeping&vlanid=1&protocol=ipv4&template="
	if w := h.get("op", at+"ours"); w.Code != 200 || !strings.Contains(w.Body.String(), " 198.51.100.10\n") {
		t.Errorf("smokeping: %d %s", w.Code, w.Body)
	}
	if w := h.get("op", at+"other"); w.Code != 404 {
		t.Errorf("an unknown one: %d", w.Code)
	}
	h.must(200, "op", "POST", "/templates", obj{"kind": "output", "target": "user-list", "name": "radius", "body": "{{range .Users}}{{.Username}}:{{.Hash}}\n{{end}}# {{.LeftOut}}"}, nil)
	if w := h.get("op", "/admin/api/v4/user/formatted/3/radius?allow_empty=1"); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "# op") {
		t.Errorf("users: %d %s", w.Code, w.Body)
	}
	if w := h.get("op", "/admin/api/v4/user/formatted/3/tacacs?allow_empty=1"); w.Code != 404 {
		t.Errorf("an unknown one: %d", w.Code)
	}
	h.must(200, "op", "POST", "/templates", obj{"kind": "lines", "target": "mrtg-head", "name": "Tool", "enabled": true, "body": "LibAdd: /usr/lib/rrd"}, nil)
	h.must(200, "op", "POST", "/templates", obj{"kind": "lines", "target": "mrtg-foot", "name": "Own", "enabled": true, "body": "{{range .Targets}}# {{.Label}}\n{{end}}"}, nil)
	h.templateRefused("POST", "/templates", obj{"kind": "lines", "target": "mrtg-foot", "name": "Key", "enabled": false, "body": "Target[x]: 2:s3cret@192.0.2.1"}, "body", "password")
	conf, err := h.MRTGConfig(t.Context())
	head, target, foot := strings.Index(conf, "# Own lines: Tool\nLibAdd: /usr/lib/rrd\n# End of own lines\n"), strings.Index(conf, "Target["), strings.Index(conf, "# Own lines: Own\n# ")
	if err != nil || head < 0 || target < head || foot < target || strings.Index(conf, "PageFoot") > head {
		t.Errorf("MRTG: %v %d %d %d\n%s", err, head, target, foot, conf)
	}
	var p templatePreviewed
	h.must(200, "op", "POST", "/templates/preview", obj{"kind": "lines", "target": "mrtg-foot", "name": "More", "body": "# {{.Org}}"}, &p)
	if len(p.Marks) != 3 || p.Problem != nil || strings.Contains(p.Text, "public") {
		t.Errorf("preview: %+v", p)
	}
}
