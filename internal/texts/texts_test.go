package texts

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type port struct {
	Name    string
	Speed   int
	Address netip.Addr
	LAG     bool
	secret  string
}

func (p port) Secret() string { return p.secret }

type inner struct{ VLAN string }

var example = struct {
	inner
	Site  string
	Ports []port
	Limit *int
	Since time.Time
	Words []string
	Data  map[string]any
}{inner: inner{"LAN"}, Site: "Test IX", Ports: []port{{"xe-0", 10000, netip.MustParseAddr("2001:db8::1"), true, "s"}, {"xe-1", 100, netip.Addr{}, false, "s"}}, Since: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Words: []string{"a", "b", "c", "d", "e"},
	Data: map[string]any{"One": 1}}

func TestRender(t *testing.T) {
	for in, want := range map[string]string{
		"plain, {no} {{/* note */}}template":        "plain, {no} template",
		"{{.Site}} {{.VLAN}} {{.Limit}}|{{.Since}}": "Test IX LAN |2026-01-02 03:04:05",
		"{{range $i, $p := .Ports}}{{inc $i}} {{.Name}} {{speed .Speed}} {{.Address}}{{if .LAG}} lag{{end}};{{end}}": "1 xe-0 10 Gbit/s 2001:db8::1 lag;2 xe-1 100 Mbit/s ;",
		`{{if gt (len .Ports) 1}}{{(index .Ports 1).Name}}{{end}} {{.Data.One}}`:                                     "xe-1 1",
		`{{join .Words ", "}}`:                                                        "a, b, c, d, e",
		`[{{softwrap .Words 2 "," "" 4 3 "];"}}`:                                      "[a, b,\n    c, d,\n    e\n];",
		`[{{softwrap .Words 9 ", " "" 4 0 "];"}}`:                                     "[a, b, c, d, e];",
		`{{slug "A. B/C 9"}} {{upper "x"}}{{lower "Y"}}`:                              "a--b-c-9 Xy",
		`{{pad 5 "ab"}}|{{replace "a" "b" "aaa"}}`:                                    "ab   |bbb",
		`{{printf "%04d %s" 7 "x"}}{{print "a" "b"}}`:                                 "0007 xab",
		`{{contains "IX" .Site}}{{hasPrefix "IX" .Site}}`:                             "truefalse",
		`{{define "line"}}<{{.}}>{{end}}{{range .Words}}{{template "line" .}}{{end}}`: "<a><b><c><d><e>",
		`{{html "<&>"}} {{urlquery "a b"}}`:                                           "&lt;&amp;&gt; a+b",
		`{{add 1 2 3}}{{range .Words}}{{if eq . "c"}}{{break}}{{end}}{{.}}{{end}}`:    "6ab",
	} {
		if got, err := Render(in, example); err != nil || got != want {
			t.Errorf("%s:\n got %q, %v\nwant %q", in, got, err, want)
		}
	}
}

// What people do wrong comes back with the line and a code that has words.
func TestErrors(t *testing.T) {
	twice := `{{define "t30"}}x{{end}}{{template "t0"}}` // without a circle, and a thousand million texts
	for i := range 30 {
		twice += fmt.Sprintf(`{{define "t%d"}}{{template "t%d"}}{{template "t%[2]d"}}{{end}}`, i, i+1)
	}
	for in, want := range map[string]Error{
		"one\ntwo {{.Nmae}}":                               {Code: "unknown_field", Line: 2, Name: "Nmae"},
		"{{range .Ports}}\n{{.secret}}{{end}}":             {Code: "unknown_field", Line: 2, Name: "secret"},
		"{{range .Ports}}\n{{.Secret}}{{end}}":             {Code: "unknown_field", Line: 2, Name: "Secret"}, // a method is none of a template's business
		"{{if .Nope}}{{end}}":                              {Code: "unknown_field", Line: 1, Name: "Nope"},
		"\n\n{{exec \"ls\"}}":                              {Code: "unknown_function", Line: 3, Name: "exec"},
		"{{if .Site}}":                                     {Code: "wrong", Line: 1},
		"{{index .Words 9}}":                               {Code: "wrong", Line: 1},
		`{{printf "%99999d" 1}}`:                           {Code: "wrong", Line: 1},
		`{{printf "%*d" 99999999 1}}`:                      {Code: "wrong", Line: 1},
		`{{join .Site ","}}`:                               {Code: "wrong", Line: 1},
		"{{range 100000000000}}{{end}}":                    {Code: "too_slow"},
		"{{range 1000000}}{{$.Site}}{{pad 1000 1}}{{end}}": {Code: "too_much"},
		`{{$x := "xxxxxxxxxxxxxxxx"}}{{range 100}}{{$x = print $x $x}}{{end}}`:                                       {Code: "too_much"},
		`{{$x := "aaaaaaaaaaaaaaaa"}}{{range 100}}{{$x = replace "a" $x $x}}{{end}}`:                                 {Code: "too_much"},
		`{{$x := "\\\\\\\\"}}{{range 100}}{{$x = js $x}}{{end}}`:                                                     {Code: "too_much"},
		`{{define "a"}}{{template "b"}}{{template "b"}}{{end}}{{define "b"}}{{template "a"}}{{end}}{{template "a"}}`: {Code: "circle", Line: 1, Name: "a"},
		// Each round fills more of the stack than the language counts, and a full stack ends the program.
		`{{define "a"}}` + strings.Repeat("{{if 1}}", 60) + "\n{{with 1}}{{template \"a\"}}{{end}}" + strings.Repeat("{{end}}", 60) + `{{end}}{{template "a"}}`: {Code: "circle", Line: 2, Name: "a"},
		// A layout that names a large value again and again, and many large values.
		`{{$x := "a"}}{{range 23}}{{$x = print $x $x}}{{end}}{{$l := "%[1]s"}}{{range 9}}{{$l = print $l $l}}{{end}}{{len (printf $l $x)}}`: {Code: "too_much"},
		`{{$l := "%[1]v"}}{{range 21}}{{$l = print $l $l}}{{end}}{{len (printf $l .Words)}}`:                                                {Code: "too_much"},
		`{{$x := "a"}}{{range 23}}{{$x = print $x $x}}{{end}}` + strings.Repeat(`{{$y := print $x "b"}}`, 100):                              {Code: "too_much"},
		twice: {Code: "too_slow"},
		`{{define "a"}}{{range 100000}}{{end}}{{end}}{{range 100000}}{{template "a"}}{{end}}`: {Code: "too_slow"},
	} {
		short := in
		if len(short) > 60 {
			short = short[:60]
		}
		defer func(d time.Duration) { maxTime = d }(maxTime)
		if want.Code == "too_slow" {
			maxTime = 200 * time.Millisecond
		} else {
			maxTime = time.Minute
		}
		start := time.Now()
		got, err := Render(in, example)
		var e *Error
		if !errors.As(err, &e) || got != "" {
			t.Errorf("%s: %q, %v", short, got, err)
			continue
		}
		if e.Code != want.Code || want.Line != 0 && e.Line != want.Line || e.Name != want.Name || e.Detail == "" {
			t.Errorf("%s: %+v", short, *e)
		}
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("%s: took %s", short, took)
		}
	}
	if err := Check("{{end}}"); err == nil {
		t.Error("a stray end passes")
	}
	if err := Check("{{.Anything}}"); err != nil {
		t.Error(err)
	}
}

func TestFields(t *testing.T) {
	var show func([]Field) string
	show = func(all []Field) string {
		var out []string
		for _, f := range all {
			s := f.Name + ":" + f.Kind
			if f.Example != "" {
				s += "=" + f.Example
			}
			if len(f.Fields) > 0 {
				s += "(" + show(f.Fields) + ")"
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	}
	want := "VLAN:text=LAN Site:text=Test IX Ports:list(Name:text=xe-0 Speed:number=10000 Address:text=2001:db8::1 LAG:switch=true) Limit:number=0 Since:text=2026-01-02 03:04:05 Words:list=a Data:group(One:number=1)"
	if got := show(Fields(example)); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// An empty list still says what its entries would have.
	empty := example
	empty.Ports = nil
	if got := show(Fields(empty)); !strings.Contains(got, "Ports:list(Name:text Speed:number=0 Address:text LAG:switch=false)") {
		t.Error(got)
	}
	data := map[string]any{"List": []string{"a", "b"}, "Number": 5, "Name": "A test"}
	for _, f := range Functions {
		use := f.Use
		if strings.HasPrefix(use, "{{if") {
			use += "x{{end}}"
		}
		if got, err := Render(use, data); functions[f.Name] == nil || !strings.Contains(f.Use, f.Name) || err != nil || got == "" && f.Name != "hasPrefix" {
			t.Errorf("%s: %q, %v", f.Name, got, err)
		}
	}
}
