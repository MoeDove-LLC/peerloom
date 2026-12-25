package legacy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWeatherMapsAreNamed(t *testing.T) {
	const said, maybe = "The older system has a file config/ixp_tools.php", "If the older system showed weather maps"
	move := func(prepare func(*Options)) string {
		t.Helper()
		o, rep := target(t), &Report{}
		o.Files = oldInstallation(t)
		prepare(&o)
		if err := run(t.Context(), o, edgeCases(), rep); err != nil {
			t.Fatal(err)
		}
		return text(t, rep)
	}
	if out := move(func(o *Options) {
		if err := os.Mkdir(filepath.Join(o.Files, "config"), 0o700); err != nil {
			t.Fatal(err)
		}
	}); strings.Contains(out, said) || strings.Contains(out, maybe) {
		t.Errorf("there is no such file, but the report says\n%s", out)
	}
	// The guide does not ask for that directory, so nobody knows.
	if out := move(func(*Options) {}); !strings.Contains(out, maybe) || strings.Contains(out, said) {
		t.Errorf("without the directory, the report:\n%s", out)
	}
	if out := move(func(o *Options) {
		name := filepath.Join(o.Files, "config", "ixp_tools.php")
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("<?php return [];"), 0o600); err != nil {
			t.Fatal(err)
		}
	}); !strings.Contains(out, said) || !strings.Contains(out, "/weather-map/1") {
		t.Errorf("the report:\n%s", out)
	}
	if out := move(func(o *Options) { o.Files = "" }); !strings.Contains(out, maybe) || strings.Contains(out, said) {
		t.Errorf("without the files, the report:\n%s", out)
	}
}
