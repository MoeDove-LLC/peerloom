package peerloom

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// Every module in the program is named with its licence. The build of the
// interface looks after its own packages.
func TestEveryModuleIsNamed(t *testing.T) {
	list := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", "{{with .Module}}{{if .Version}}{{.Path}} {{.Version}}{{end}}{{end}}", "./cmd/peerloom")
	list.Env = append(os.Environ(), "GOOS=linux", "CGO_ENABLED=0")
	out, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for name := range strings.FieldsSeq(strings.ReplaceAll(string(out), " ", "@")) {
		used[strings.Replace(name, "@", " ", 1)] = true
	}
	if len(used) < 10 {
		t.Fatalf("only %d modules", len(used))
	}
	const again = `run "node write-notices.ts" in web`
	for name := range used {
		if !strings.Contains(others, "\n  "+name+"\n") {
			t.Errorf("%s is missing in THIRD-PARTY-NOTICES; %s", name, again)
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^  (\S+ v\S+)\n    https://proxy\.golang\.org/`).FindAllStringSubmatch(others, -1) {
		if !used[m[1]] {
			t.Errorf("%s is no part of the program any more; %s", m[1], again)
		}
	}
	// It does not go together with version 2 of the GPL.
	if strings.Contains(others, "Apache License") {
		t.Error("something here is under the Apache License")
	}
	for _, want := range []string{"Copyright (C) 2009 - 2025 Internet Neutral Exchange Association", "WITHOUT ANY\nWARRANTY", "GNU GENERAL PUBLIC LICENSE", "Mozilla Public License", "SIL OPEN FONT LICENSE", "  react 1", "https://proxy.golang.org/github.com/go-sql-driver/mysql/@v/"} {
		if !strings.Contains(Licenses(), want) {
			t.Errorf("%q is not in the text", want)
		}
	}
}
