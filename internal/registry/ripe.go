package registry

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The two databases of the RIPE NCC. A key goes to the address it belongs to and
// nowhere else, so neither can be changed.
var ripeHosts = map[string]string{"ripe": "https://rest.db.ripe.net/RIPE/", "ripe-test": "https://rest-test.db.ripe.net/TEST/"}

const (
	ripeTimeout = 45 * time.Second // the web server ends a request after 60
	ripeLargest = 8 << 20
)

type ripeAttribute struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Comment string `json:"comment,omitempty"` // what stood behind a # in an answer
}

type ripeObject struct {
	Source struct {
		ID string `json:"id"`
	} `json:"source"`
	Attributes struct {
		Attribute []ripeAttribute `json:"attribute"`
	} `json:"attributes"`
}

type ripeBody struct {
	Objects struct {
		Object []ripeObject `json:"object"`
	} `json:"objects"`
	Messages struct {
		List []ripeMessage `json:"errormessage"`
	} `json:"errormessages,omitzero"`
}

type ripeMessage struct {
	Severity  string        `json:"severity"`
	Text      string        `json:"text"`
	Args      []ripeValue   `json:"args"`
	Attribute ripeAttribute `json:"attribute"`
}

type ripeValue struct {
	Value string `json:"value"`
}

// String fills the arguments into the text, in their order.
func (m ripeMessage) String() string {
	text, args := m.Text, m.Args
	var b strings.Builder
	for {
		i := strings.IndexByte(text, '%')
		if i < 0 || i+1 == len(text) {
			b.WriteString(text)
			break
		}
		b.WriteString(text[:i])
		switch c := text[i+1]; {
		case c == '%':
			b.WriteByte('%')
		case (c == 's' || c == 'd') && len(args) > 0:
			b.WriteString(args[0].Value)
			args = args[1:]
		default:
			b.WriteString(text[i : i+2])
		}
		text = text[i+2:]
	}
	if m.Attribute.Name != "" {
		fmt.Fprintf(&b, " (%s: %s)", m.Attribute.Name, m.Attribute.Value)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func (m ripeMessage) refuses() bool {
	return !slices.Contains([]string{"warning", "info"}, strings.ToLower(m.Severity))
}

// attributes joins continued lines, which the interface of the database does not
// know, with the line they belong to. A comment in the middle would swallow what
// follows, so it moves to the end.
func attributes(lines []string) (out []ripeAttribute) {
	for _, line := range lines {
		if m := attribute.FindStringSubmatch(line); m != nil && !strings.ContainsRune(" \t+", rune(line[0])) {
			out = append(out, ripeAttribute{Name: strings.ToLower(m[1]), Value: strings.TrimSpace(m[2])})
		} else if n := len(out) - 1; n >= 0 {
			value, comment := out[n].Value, ""
			more := strings.TrimSpace(strings.TrimPrefix(line, "+"))
			if name := out[n].Name; name != "remarks" && name != "descr" {
				var a, b string
				value, a, _ = strings.Cut(value, "#")
				more, b, _ = strings.Cut(more, "#")
				if a = strings.TrimSpace(strings.TrimSpace(a) + " " + strings.TrimSpace(b)); a != "" {
					comment = " # " + a
				}
			}
			out[n].Value = strings.TrimSpace(strings.TrimSpace(value)+" "+strings.TrimSpace(more)) + comment
		}
	}
	return out
}

func (s *Service) ripe(ctx context.Context, method string, o Object, key string, body any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ripeTimeout)
	defer cancel()
	address := ripeHosts[o.Channel] + o.Type
	if method != http.MethodPost {
		address += "/" + url.PathEscape(o.Name)
	}
	var in io.Reader
	if method == http.MethodGet {
		address += "?unfiltered&unformatted" // or it leaves out lines such as notify, and spaces inside others
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		in = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, in)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Peerloom")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Basic "+basic(key))
	}
	res, err := s.client().Do(req)
	if err != nil {
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err
		}
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, ripeLargest+1))
	if err == nil && len(raw) > ripeLargest {
		err = errors.New("the answer is too large")
	}
	return res.StatusCode, raw, err
}

// client follows no redirect: neither the key nor an object is meant for anybody
// but the host that was asked.
func (s *Service) client() *http.Client {
	return &http.Client{Transport: s.HTTP, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// basic is the key as the RIPE NCC shows it, or made from a pair of name and
// secret.
func basic(key string) string {
	if fields := strings.Fields(key); len(fields) == 2 && strings.EqualFold(fields[0], "basic") {
		return fields[1]
	}
	if strings.Contains(key, ":") {
		return base64.StdEncoding.EncodeToString([]byte(key))
	}
	return key
}

// verdict reads the answer to a change. Only one in the form of the database
// that holds no error counts as accepted.
func verdict(status int, raw []byte) (result, answer string) {
	var body ripeBody
	err := json.Unmarshal(raw, &body)
	refused := false
	var said []string
	for _, m := range body.Messages.List {
		refused = refused || m.refuses()
		if text := m.String(); text != "" {
			said = append(said, m.Severity+": "+text)
		}
	}
	answer = short(strings.Join(said, "\n"), 20_000)
	good := status >= 200 && status < 300
	switch {
	case status == http.StatusNotFound && err == nil:
		return "missing", answer
	case err == nil && refused, err == nil && !good && answer != "":
		return "refused", answer
	case err == nil && good && len(body.Objects.Object) > 0:
		return "accepted", answer
	}
	return "failed", strings.TrimSpace(fmt.Sprintf("%d %s\n%s", status, http.StatusText(status), clip(string(raw), 500)))
}

func clip(s string, most int) string {
	return short(strings.Join(strings.Fields(strings.ToValidUTF8(s, "?")), " "), most)
}

func short(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

// Theirs is an object as the registry has it.
type Theirs struct {
	Found    bool
	Lines    []string
	Filtered bool // the registry keeps some lines to itself, such as notify
}

// Fetch asks the RIPE database for an object. Nothing is sent but its name.
func (s *Service) Fetch(ctx context.Context, o Object) (t Theirs, err error) {
	status, raw, err := s.ripe(ctx, http.MethodGet, o, "", nil)
	if err != nil {
		return t, &Trouble{Code: "registry_unreachable", Detail: err.Error()}
	}
	var body ripeBody
	bad := json.Unmarshal(raw, &body)
	if status == http.StatusNotFound && bad == nil {
		return t, nil
	}
	if bad != nil || status != http.StatusOK || len(body.Objects.Object) == 0 {
		_, answer := verdict(status, raw)
		return t, &Trouble{Code: "registry_unreadable", Detail: answer}
	}
	t.Found = true
	for _, a := range body.Objects.Object[0].Attributes.Attribute {
		if a.Comment != "" { // some answers have it in the value
			a.Value += " # " + a.Comment
		}
		if value, comment, _ := strings.Cut(a.Value, "#"); a.Name == "source" && strings.EqualFold(strings.TrimSpace(comment), "filtered") {
			t.Filtered, a.Value = true, value
		}
		if a.Name == "created" || a.Name == "last-modified" {
			continue // the registry writes them itself
		}
		for _, a := range attributes(strings.Split(a.Name+":"+strings.ReplaceAll(a.Value, "\n", "\n+"), "\n")) {
			t.Lines = append(t.Lines, attributeLine(a.Name, a.Value))
		}
	}
	return t, nil
}

// against compares what the registry has with a text that would replace it.
func (t Theirs) against(text Text) []Line {
	var ours []string
	for _, a := range attributes(text.Lines) {
		if t.Filtered && a.Name == "notify" {
			continue // it does not show its own either
		}
		if other := attributeLine(a.Name, a.Value+"-NONAUTH"); a.Name == "source" && slices.Contains(t.Lines, other) {
			a.Value += "-NONAUTH" // of an AS number from another region; the registry writes that itself
		}
		ours = append(ours, attributeLine(a.Name, a.Value))
	}
	theirs := slices.DeleteFunc(slices.Clone(t.Lines), func(line string) bool {
		// The registry adds the status of an AS number by itself.
		return strings.HasPrefix(line, "status:") && !slices.ContainsFunc(ours, func(s string) bool { return strings.HasPrefix(s, "status:") })
	})
	return Diff(theirs, ours)
}

// Parts are the lines of an existing object around those about members, to begin
// a record with.
func (t Theirs) Parts() (before, after string) {
	var parts [2][]string
	at := 0
	for i, line := range t.Lines {
		name, _, _ := strings.Cut(line, ":")
		switch name {
		case "members", "import", "export", "mp-import", "mp-export":
			at = 1
			continue
		case "source":
			continue
		}
		if i > 0 { // the first line is the name
			parts[at] = append(parts[at], line)
		}
	}
	return strings.Join(parts[0], "\n"), strings.Join(parts[1], "\n")
}
