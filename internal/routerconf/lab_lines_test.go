package routerconf

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestOwnLinesWithLiveSessions checks what lines of the exchange do to routes.
func TestOwnLinesWithLiveSessions(t *testing.T) {
	ran := false
	for env, v := range map[string]Version{"BIRD2_BIN": {2, 17}, "BIRD3_BIN": {3, 1}} {
		bird := os.Getenv(env)
		if os.Getenv("PEERLOOM_LAB") == "" || bird == "" {
			continue
		}
		ran = true
		t.Run(env, func(t *testing.T) { t.Parallel(); liveLines(t, bird, v) })
	}
	if !ran {
		t.Skip("set PEERLOOM_LAB=1 and BIRD2_BIN or BIRD3_BIN to run live BGP sessions")
	}
}

func liveLines(t *testing.T, bird string, v Version) {
	net := func(block, n int) string {
		return fmt.Sprintf("{{if eq .Router.Family 4}}%s{{else}}%s{{end}}", labPrefix(4, block, n), labPrefix(6, block, n))
	}
	l := &lab{t: t, dir: t.TempDir(), bird: bird, control: filepath.Join(filepath.Dir(bird), "birdc")}
	add := func(place Place, kind, asn, body string) {
		l.own += fmt.Sprintf("INSERT INTO templates (kind,target,name,body,router_kind,asn,updated_at) VALUES ('lines','%s','%s','%s','%s',%s,'2026-01-01');\n", place, place, body, kind, asn)
	}
	add(Head, "server", "NULL", "function own_mark(int n) -> bool { bgp_large_community.add((LOCAL_AS, 2000, n)); return true; }\nprotocol static own_net { ipv{{.Router.Family}}; route "+net(labD, 9)+" blackhole; }")
	add(ImportFirst, "server", "200000", "if net = "+net(labB, 2)+" then reject;\nif net = "+net(labB, 3)+" then bgp_community.add((0, 64999));")
	add(ImportLast, "server", "NULL", "own_mark({{.Session.ID}});\nif net = "+net(labB, 4)+" then reject;")
	add(Export, "server", "1213", "if bgp_path.first = 64999 then reject;")
	add(Export, "server", "64999", "if net = "+net(labB, 5)+" then reject;")
	add(ImportFirst, "collector", "200000", "if net = "+net(labB, 1)+" then accept;")
	add(ImportLast, "collector", "NULL", "bgp_large_community.add((LOCAL_AS, 2000, 1));")
	l.configs(v)
	l.member(10, 1213, "k3y;}#of A", []int{8, 9}, func(f int) [][2]string { return [][2]string{{labPrefix(f, labA, 1), ""}} })
	l.member(20, 200000, "", []int{8, 9, 6}, func(f int) (out [][2]string) {
		for n := range 7 {
			out = append(out, [2]string{labPrefix(f, labB, n+1), ""})
		}
		out[5][1] = "bgp_path.prepend(174);" // leaks a transit network
		return out
	})
	l.member(30, 64999, labLongest, []int{8, 9}, func(f int) [][2]string { return [][2]string{{labPrefix(f, labC, 1), ""}} })
	l.write("roas", "1\n"+labPrefix(4, labB, 7)+" 16 200000\n"+labPrefix(6, labB, 7)+" 32 200000\n")
	l.start()

	all := func(f, block int, ns ...int) (out []string) {
		for _, n := range ns {
			out = append(out, labPrefix(f, block, n))
		}
		return out
	}
	for _, f := range []int{4, 6} {
		for member, want := range map[int][]string{
			10: all(f, labB, 1, 3, 5, 7),                    // nothing of C, and nothing of the static route
			20: append(all(f, labA, 1), all(f, labC, 1)...), // who has no lines gets everything
			30: all(f, labB, 7),                             // 1 its own rule refuses, 2 to 5 the lines, 6 the checks
		} {
			slices.Sort(want)
			l.wait(fmt.Sprintf("IPv%d routes of member %d", f, member), 60*time.Second, func() string {
				got := slices.Sorted(maps.Keys(l.routes(fmt.Sprintf("m%d", member), fmt.Sprintf("to8_v%d", f))))
				if !slices.Equal(got, want) {
					return fmt.Sprintf("got %v, want %v", got, want)
				}
				return ""
			})
		}
		at := l.routes(fmt.Sprintf("server8-v%d", f), "pb_0020_as200000")
		for n, marked := range map[int]bool{1: true, 3: true, 5: true, 6: false, 7: true} { // 7 has a valid ROA, 6 was refused before
			if text := at[labPrefix(f, labB, n)]; text == "" || strings.Contains(text, "(65501, 2000, 20)") != marked {
				t.Errorf("IPv%d route %d at the route server, marked should be %v: %s", f, n, marked, text)
			}
		}
		if !strings.Contains(at[labPrefix(f, labB, 7)], "(65501, 1000, 1)") {
			t.Errorf("IPv%d: the valid ROA is not noted: %s", f, at[labPrefix(f, labB, 7)])
		}
		for _, n := range []int{2, 4} {
			if text := at[labPrefix(f, labB, n)]; text != "" {
				t.Errorf("IPv%d route %d was refused by lines: %s", f, n, text)
			}
		}
		noted := l.routes(fmt.Sprintf("collector9-v%d", f), fmt.Sprintf("pb_as200000_vli20_ipv%d", f))
		if one, two := noted[labPrefix(f, labB, 1)], noted[labPrefix(f, labB, 2)]; one == "" || strings.Contains(one, "(65502, ") || !strings.Contains(two, "(65502, 2000, 1)") || !strings.Contains(two, "(65502, 1000, ") {
			t.Errorf("IPv%d at the collector: %s\n%s", f, one, two)
		}
	}
}
