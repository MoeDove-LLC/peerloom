package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A command typed without the settings of the service looks into ./data. Only
// those that set up an installation may make one there.
func TestCommandsMakeNoDataDirectory(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	t.Setenv("PEERLOOM_DATA", "")
	t.Setenv("PEERLOOM_SECRET", "")
	empty, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	stdin, args := os.Stdin, os.Args
	defer func() { os.Stdin, os.Args = stdin, args }()
	os.Stdin = empty

	run := func(args ...string) (string, error) {
		os.Args = append([]string{"peerloom"}, args...)
		c, out := commands(), &bytes.Buffer{}
		c.SetArgs(args)
		c.SetOut(out)
		c.SetErr(out)
		err := c.ExecuteContext(t.Context())
		return out.String(), err
	}
	tried := []string{"serve", "migrate", "init", "import-legacy", "read-sflow", "licenses", "measure-latency"} // the last three need no database at all
	for _, args := range [][]string{{"user", "set-password", "second op"}, {"user", "unlock", "ada"}, {"user", "lift-two-step-rule"}, {"user", "create", "ada", "--name", "Ada", "--email", "ada@example.net", "--role", "operator"}, {"router", "config", "rs1"}, {"irr", "update"}, {"switch", "poll"}, {"switch", "poll", "sw1", "--dry-run"}, {"switch", "remap", "sw1"}, {"switch", "speeds"},
		{"registry", "list"}, {"registry", "show", "AS-X"}, {"registry", "diff", "AS-X"}, {"registry", "send", "AS-X"}, {"registry", "names", "list.csv"},
		{"atlas", "probes"}, {"atlas", "runs"}, {"atlas", "start", "--vlan", "1", "--family", "4"},
		{"import-traffic", "--mrtg", "/srv/old-mrtg"},
		{"ptr", "status"}, {"ptr", "diff"}, {"ptr", "sync"},
		{"oui-update"}, {"learn-macs"}, {"mrtg-config"}, {"smokeping-config", "--vlan", "2", "--protocol", "ipv4"}, {"clean-patch-files"}, {"logos", "check"}, {"backup", filepath.Join(t.TempDir(), "copy")},
		{"mailing-list", "subscribers", "news"}, {"mailing-list", "unsubscribed", "news"}, {"mailing-list", "init", "news"}, {"mailing-list", "sync-script", "--mailman", "3"},
		{"report", "full"}, {"report", "errors"}, {"report", "changes"}} {
		out, err := run(args...)
		want := "sudo peerloom-run " + strings.Join(args, " ")
		if want = strings.Replace(want, "second op", "'second op'", 1); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%v: %s %v", args, out, err)
		}
		if left, _ := os.ReadDir(work); len(left) != 0 {
			t.Fatalf("%v made %s", args, left[0].Name())
		}
		tried = append(tried, args[0], strings.Join(args[:min(2, len(args))], " "))
	}
	// Every command has to be in the list above, also those below another.
	var walk func(...string)
	walk = func(above ...string) {
		help, err := run(append(above, "--help")...)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?m)^  ([a-z][a-z-]+)  `).FindAllStringSubmatch(help, -1) {
			name := append(slices.Clone(above), m[1])
			if !slices.Contains(tried, strings.Join(name, " ")) {
				t.Errorf("%v is not tried here", name)
			}
			walk(name...)
		}
	}
	walk()

	t.Setenv("PEERLOOM_DATA", filepath.Join(work, "elsewhere"))
	if _, err := run("user", "unlock", "ada"); err == nil || !strings.Contains(err.Error(), "PEERLOOM_DATA has to name") {
		t.Errorf("with a wrong directory: %v", err)
	}
	// A database without its key: the commands that need no key still work.
	if _, err := run("migrate"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(work, "elsewhere", "secret.key")); err != nil {
		t.Fatal(err)
	}
	if _, err := run("user", "lift-two-step-rule"); err != nil {
		t.Error(err)
	}
	if _, err := run("switch", "poll"); err == nil || !strings.Contains(err.Error(), "there is no key at") {
		t.Errorf("without a key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "elsewhere", "secret.key")); !os.IsNotExist(err) {
		t.Error("another key was made")
	}
}
