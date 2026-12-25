package routerconf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Checked is what the BIRD on this server says about a configuration.
type Checked struct {
	BIRD    string `json:"bird"`    // its version, empty when none is installed that could tell
	Error   string `json:"error"`   // its own words, empty when it would load the text
	Line    int    `json:"line"`    // of the text, 0 when it names none
	Include bool   `json:"include"` // other files are named, which it did not look at
}

// birdPlaces are where BIRD is found. A service has no sbin in its path. The
// environment can name others, separated like the parts of PATH, for example one
// for each major version.
func birdPlaces() []string {
	return append(filepath.SplitList(os.Getenv("PEERLOOM_BIRD")), "bird", "/usr/sbin/bird", "/usr/local/sbin/bird")
}

var (
	birdRelease = regexp.MustCompile(`BIRD(?: version)? v?(\d+)\.(\d+)[\w.]*`)
	birdLine    = regexp.MustCompile(`(?m)^bird: .*?:(\d+)(?::\d+)? (.*)$`)
	// Statements that open files. What they name is on the router, not here, and
	// some would be written to.
	birdFiles = regexp.MustCompile(`(?m)^([ \t]*)((?:include|log|mrtdump)[ \t]*")`)
	birdNamed = regexp.MustCompile(`(?m)^[ \t]*include[ \t]*"`)
)

// Check asks the BIRD on this server, if there is one of the same major version,
// whether it would load a configuration. It reads the text and starts nothing.
func Check(ctx context.Context, want Version, conf string) (Checked, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := Checked{Include: birdNamed.MatchString(conf)}
	for _, place := range birdPlaces() {
		path, err := exec.LookPath(place)
		if err != nil {
			continue
		}
		said, err := bird(ctx, path, "", "--version")
		m := birdRelease.FindStringSubmatch(said)
		if err != nil || m == nil || m[1] != strconv.Itoa(want.Major) {
			continue
		}
		out.BIRD = strings.TrimPrefix(strings.TrimPrefix(m[0], "BIRD version "), "BIRD ")
		said, err = bird(ctx, path, birdFiles.ReplaceAllString(conf, "$1# $2"), "-p", "-c", "/dev/stdin")
		if err == nil {
			return out, nil
		}
		if failed := (*exec.ExitError)(nil); !errors.As(err, &failed) || ctx.Err() != nil {
			return out, fmt.Errorf("ask BIRD about a configuration: %w", err)
		}
		if out.Error = strings.TrimSpace(said); out.Error == "" {
			out.Error = err.Error()
		}
		if m := birdLine.FindStringSubmatch(said); m != nil {
			out.Line, _ = strconv.Atoi(m[1])
			out.Error = m[2]
		}
		return out, nil
	}
	return out, nil
}

func bird(ctx context.Context, path, in string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = strings.NewReader(in)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"} // not the key of this server
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	if libs := os.Getenv("LD_LIBRARY_PATH"); libs != "" {
		cmd.Env = append(cmd.Env, "LD_LIBRARY_PATH="+libs)
	}
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	err := cmd.Run()
	return said.String(), err
}
