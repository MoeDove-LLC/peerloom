package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"peerloom/internal/rrd/rrdtest"
	"peerloom/internal/traffic"
)

func TestImportTrafficCommand(t *testing.T) {
	dir, run := shell(t)
	_, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	old := t.TempDir()
	if _, err := run(importTrafficCommand(), ""); err == nil || !strings.Contains(err.Error(), "--mrtg or --sflow") {
		t.Errorf("without a directory: %v", err)
	}
	if out, err := run(importTrafficCommand(), "", "--mrtg", old); err == nil || !strings.Contains(err.Error(), "not filled by import-legacy") || out != "" {
		t.Errorf("into a database that was set up by hand: %v %s", err, out)
	}
	if err := os.Remove(filepath.Join(dir, "traffic.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES ('legacy.numbers', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(old, "ixp"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := rrdtest.New(time.Now().Add(-time.Hour).Unix(), [2]string{"ds0", "ds1"}, rrdtest.MRTG, func(_, _ int64) (in, out, maxIn, maxOut float64) { return 1, 2, 3, 4 })
	if err := os.WriteFile(filepath.Join(old, "ixp", "ixp001-bits.rrd"), f.Binary(rrdtest.AMD64), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(importTrafficCommand(), "", "--mrtg", old, "--dry-run")
	if err != nil || !strings.HasPrefix(out, "Dry run, nothing was kept. Read 1 file of MRTG in "+old) {
		t.Errorf("%v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "traffic.db")); err == nil {
		t.Error("the dry run made a file for measurements")
	}
	if out, err = run(importTrafficCommand(), "", "--mrtg", old); err != nil || !strings.HasPrefix(out, "Read 1 file ") {
		t.Errorf("%v %s", err, out)
	}
	if out, err = run(importTrafficCommand(), "", "--mrtg", filepath.Join(old, "ixp")); err == nil || !strings.Contains(err.Error(), "there are no files of MRTG in") || out != "" {
		t.Errorf("a wrong directory: %v %s", err, out)
	}
	s, err := traffic.OpenBeside(t.Context(), filepath.Join(dir, "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, _, err := s.PastSeries(t.Context()); err != nil || n != 1 {
		t.Errorf("%d series, %v", n, err)
	}

	// Beside a running server, a damaged file stays where it is.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "traffic.db")
	if err := os.WriteFile(name, []byte(strings.Repeat("no database ", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(importTrafficCommand(), "", "--mrtg", old); err == nil || !strings.Contains(err.Error(), "the traffic history is damaged. Restart the server") {
		t.Errorf("a damaged file: %v", err)
	}
	if b, err := os.ReadFile(name); err != nil || !strings.HasPrefix(string(b), "no database") {
		t.Error("the damaged file was moved")
	}
}
