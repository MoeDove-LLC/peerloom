package jobs

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Result is how a run went, as a code and numbers. The interface says it in
// the reader's language, with the text platform.jobs.result.<code> or with one
// for each number, platform.jobs.result.<code>.<name>. It leaves out what is
// zero, except for the first.
type Result struct {
	Code   string  `json:"code"`
	Counts []Count `json:"counts,omitempty"`
	// Detail is raw text of a device or program, for whoever looks for the cause.
	Detail string `json:"detail,omitempty"`
}

type Count struct {
	Name string `json:"name"`
	N    int64  `json:"n"`
}

// maxDetail leaves room for the code and the numbers within maxMessage.
const maxDetail = maxMessage - 500

// String is the form in which a result is stored. Quotes, line breaks and the
// like take several characters there, so a detail full of them is cut shorter:
// a stored result that ends in the middle could not be read any more.
func (r Result) String() string {
	for most := maxDetail; ; most /= 2 {
		r.Detail = cut(r.Detail, most)
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if err := e.Encode(r); err != nil {
			return r.Code
		}
		if s := strings.TrimSpace(b.String()); utf8.RuneCountInString(s) <= maxMessage || most < 100 {
			return s
		}
	}
}

// Say returns a result in the form in which Run hands it over:
// jobs.Say("switches_polled", "polled", 42, "failed", 1).
func Say(code string, counts ...any) string { return result(code, "", counts).String() }

func result(code, detail string, counts []any) Result {
	r := Result{Code: code, Detail: detail}
	for i := 0; i+1 < len(counts); i += 2 {
		c := Count{Name: counts[i].(string)}
		switch n := counts[i+1].(type) {
		case int:
			c.N = int64(n)
		case int64:
			c.N = n
		default:
			panic(fmt.Sprintf("jobs: %v is no number", n))
		}
		r.Counts = append(r.Counts, c)
	}
	return r
}

// Problem is a failure whose cause is known. The server's log gets the text of
// Err, operators see the result.
type Problem struct {
	Result
	Err error
}

func (p *Problem) Error() string { return p.Err.Error() }
func (p *Problem) Unwrap() error { return p.Err }

// Fail names the cause of a failure. detail is raw text, such as what a device
// answered.
func Fail(code string, err error, detail string, counts ...any) error {
	return &Problem{result(code, detail, counts), err}
}

// read takes a stored result apart. Whatever is no result is raw text: the
// error of a run that failed for an unforeseen reason, or a sentence that an
// earlier version stored.
func read(message string) (*Result, string) {
	var r Result
	if !strings.HasPrefix(message, `{"code":`) || json.Unmarshal([]byte(message), &r) != nil || r.Code == "" {
		return nil, message
	}
	return &r, ""
}

func cut(s string, most int) string {
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most-1]) + "…"
}
