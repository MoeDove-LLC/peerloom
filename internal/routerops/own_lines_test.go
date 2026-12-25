package routerops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Lines of the exchange that are wrong cost their router the update and nothing
// else: it runs on, and so does the one beside it.
func TestScriptWithOwnLines(t *testing.T) {
	ran := false
	for _, env := range []string{"BIRD2_BIN", "BIRD3_BIN"} {
		bird := os.Getenv(env)
		if bird == "" {
			continue
		}
		ran = true
		t.Run(env, func(t *testing.T) {
			h := newHost(t)
			if env == "BIRD3_BIN" {
				h.db.Exec(`UPDATE routers SET software = 'bird3'`)
			}
			birdc := filepath.Join(filepath.Dir(bird), "birdc")
			h.settings(bird, birdc)
			show := func(handle string) string {
				o, _ := exec.Command(birdc, "-s", h.dir+"/bird-"+handle+".ctl", "show", "protocols").CombinedOutput()
				return string(o)
			}
			t.Cleanup(func() {
				for _, handle := range []string{"rs1-v4", "rs2-v4"} {
					exec.Command(birdc, "-s", h.dir+"/bird-"+handle+".ctl", "down").Run()
				}
			})
			out, code := h.run("rs1-v4", "rs2-v4")
			h.expect("without lines", out, code, 0, "rs1-v4: updated", "rs2-v4: updated")
			if _, err := h.db.Exec(`INSERT INTO templates (id,kind,target,name,body,router_id,updated_at) VALUES (1,'lines','bird-foot','Mine','protocol static own_foot { ipv4; }',1,'2026-01-01')`); err != nil {
				t.Fatal(err)
			}
			out, code = h.run("rs1-v4", "rs2-v4")
			h.expect("good lines", out, code, 0, "rs1-v4: updated", "rs2-v4: already current")
			h.db.Exec(`UPDATE templates SET name = 'Another name'`)
			out, code = h.run("rs1-v4")
			h.expect("a new name is no change", out, code, 0, "already current")

			// Peerloom notices by itself: no text leaves it, and the pair goes on.
			h.db.Exec(`UPDATE templates SET body = '{{.Router.Gone}}'; UPDATE members SET asn = 64511 WHERE id = 9`)
			out, code = h.run("rs1-v4", "rs2-v4")
			h.expect("lines that fail", out, code, 1, "rs1-v4: the configuration could not be fetched (HTTP 422)", "Another name", "rs2-v4: updated")
			h.want("the lock is free", locked, "0")
			h.want("the reason reaches the operator", `SELECT last_error_stage || (last_error LIKE '%Another name%') FROM routers WHERE id = 1`, "fetch1")

			// Only BIRD on the router notices: it keeps its text, and the pair waits.
			h.db.Exec(`UPDATE templates SET body = 'protocl static x { }'; UPDATE members SET asn = 64512 WHERE id = 9`)
			out, code = h.run("rs1-v4", "rs2-v4")
			h.expect("lines that BIRD refuses", out, code, 1, "rs1-v4: BIRD refused the configuration", "syntax error", "rs2-v4: busy")
			for handle, session := range map[string]string{"rs1-v4": "pb_0001_as64500", "rs2-v4": "pb_0001_as64511"} {
				if o := show(handle); !strings.Contains(o, session) || strings.Contains(o, "own_foot") != (handle == "rs1-v4") {
					t.Errorf("%s should run what it had:\n%s", handle, o)
				}
			}
		})
	}
	if !ran {
		t.Skip("set BIRD2_BIN or BIRD3_BIN to run the script against BIRD")
	}
}
