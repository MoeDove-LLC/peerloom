package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The reader reports traffic and sessions unless told otherwise, to the address
// of each, with the key.
func TestReadSflowFlags(t *testing.T) {
	var mu sync.Mutex
	var called []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if name := strings.TrimPrefix(r.URL.Path, "/admin/api/v4/sflow/"); !slices.Contains(called, name) {
			called = append(called, name)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("key: %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"accepted":1}`))
	}))
	defer server.Close()
	t.Setenv(sessionsKeyVariable, "secret")
	const line = "FLOW,192.0.2.250,3,9,001122334455,66778899aabb,0x0800,10,10,192.0.2.1,192.0.2.3,6,0x00,64,45012,179,0x18,85,67,512\n"
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()
	run := func(args ...string) (string, error) {
		in, out, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.WriteString(line); err != nil {
			t.Fatal(err)
		}
		out.Close()
		defer in.Close()
		os.Stdin = in
		c, text := commands(), &bytes.Buffer{}
		c.SetArgs(append([]string{"read-sflow"}, args...))
		c.SetOut(text)
		c.SetErr(text)
		err = c.ExecuteContext(t.Context())
		return text.String(), err
	}
	for flag, want := range map[string]string{"": "bgp-sessions traffic", "--no-traffic": "bgp-sessions", "--no-sessions": "traffic"} {
		called = nil
		args := []string{"--server", server.URL + "/"}
		if flag != "" {
			args = append(args, flag)
		}
		if out, err := run(args...); err != nil {
			t.Errorf("%q: %v %s", flag, err, out)
		}
		if slices.Sort(called); strings.Join(called, " ") != want {
			t.Errorf("%q calls %v, want %s", flag, called, want)
		}
	}
	out, err := run("--print")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var portion struct {
		Rows []struct{ Bytes int64 }
	}
	if err != nil || len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &portion) != nil || len(portion.Rows) != 1 || portion.Rows[0].Bytes != 85*512 {
		t.Errorf("--print: %v %q", err, out)
	}
	if _, err := run("--print", "--no-traffic", "--no-sessions"); err == nil {
		t.Error("nothing to report is no error")
	}
}
