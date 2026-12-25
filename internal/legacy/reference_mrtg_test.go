package legacy

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"peerloom/internal/api"
)

// referenceMRTG compares the configuration for MRTG, line by line, with the
// file that the older system wrote from the same data.
func referenceMRTG(t *testing.T, o Options, file string) {
	old, err := os.ReadFile(file)
	if err != nil {
		t.Skip(err)
	}
	if _, err := o.DB.ExecContext(t.Context(), `INSERT OR REPLACE INTO settings (key,value) VALUES ('exchange','{"orgName":"IXP"}'), ('traffic','{"mrtgWorkDir":"/tmp","mrtgFormat":"log"}')`); err != nil {
		t.Fatal(err)
	}
	text, err := (&api.API{DB: o.DB, Box: o.Box}).MRTGConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Comments and the foot of the pages may differ.
	lines := func(s string) []string {
		s = regexp.MustCompile(`(?m)^#.*\n|^PageFoot\[_\]:(.*\n +.*)*\n`).ReplaceAllString(s, "")
		return slices.DeleteFunc(strings.Split(s, "\n"), func(s string) bool { return s == "" })
	}
	got, want := lines(text), lines(string(old))
	if len(got) != len(want) || len(want) < 1000 {
		t.Fatalf("%d lines, want %d", len(got), len(want))
	}
	// The older system added both sides of a core link up for each of them.
	side := regexp.MustCompile(`^(MaxBytes\[cb-aggregate-\d+-side[ab]-\w+\]:  )(\d+)$`)
	for i := range want {
		if m := side.FindStringSubmatch(want[i]); m != nil {
			n, _ := strconv.Atoi(m[2])
			want[i] = m[1] + strconv.Itoa(n/2)
		}
		if got[i] != want[i] {
			t.Errorf("line %d\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}
