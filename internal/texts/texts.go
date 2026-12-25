// Package texts renders the templates that an exchange writes itself: the shape
// of machine outputs, lines in generated configuration and the wording of mails.
// They are Go templates with a few harmless functions. They get plain values
// without methods, and they end when they take too long or write too much, so
// that a mistake in one cannot stop the server.
package texts

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
	"time"
)

const (
	MaxBody = 256 << 10 // of a template
	maxText = 16 << 20  // of what it writes, and of any value on the way
	maxMade = 256 << 20 // of all values on the way together
)

// maxTime is a variable for the tests.
var maxTime = 5 * time.Second

// Error says what is wrong with a template, in a code for the interface and in
// the words of the template language.
type Error struct {
	Code   string `json:"code"`   // unknown_field, unknown_function, circle, too_much, too_slow or wrong
	Line   int    `json:"line"`   // in the template, 0 when there is none to blame
	Name   string `json:"name"`   // of the unknown field or function
	Detail string `json:"detail"` // raw
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Detail)
	}
	return e.Detail
}

var (
	errTooMuch = errors.New("it writes more than 16 MB")
	errTooSlow = errors.New("it takes more than 5 seconds")

	position = regexp.MustCompile(`(?s)^template: [^:]*:(\d+):(?:\d+:)? ?(?:executing "[^"]*" at (<.*?>): )?(.*)$`)
	field    = regexp.MustCompile(`map has no entry for key "([^"]*)"`)
	function = regexp.MustCompile(`function "([^"]*)" not defined`)
)

func explain(err error) error {
	e := &Error{Code: "wrong", Detail: err.Error()}
	if m := position.FindStringSubmatch(e.Detail); m != nil {
		e.Line, _ = strconv.Atoi(m[1])
		if e.Detail = m[3]; m[2] != "" {
			e.Detail = m[2] + ": " + m[3]
		}
	}
	if m := field.FindStringSubmatch(e.Detail); m != nil {
		e.Code, e.Name = "unknown_field", m[1]
	} else if m := function.FindStringSubmatch(e.Detail); m != nil {
		e.Code, e.Name = "unknown_function", m[1]
	}
	if r := []rune(e.Detail); len(r) > 500 { // it can quote a value
		e.Detail = string(r[:500]) + "…"
	}
	// Where a limit was reached says nothing about where the mistake is.
	if errors.Is(err, errTooMuch) {
		*e = Error{Code: "too_much", Detail: errTooMuch.Error()}
	} else if errors.Is(err, errTooSlow) {
		*e = Error{Code: "too_slow", Detail: errTooSlow.Error()}
	}
	return e
}

// watched is called at the start of every round of a loop and of every template
// that another one uses, and stops one that would go on for ever.
const watched = "_watch"

func read(body string) (*template.Template, error) {
	t, err := template.New("text").Funcs(functions).Funcs(template.FuncMap{watched: func() string { return "" }}).Option("missingkey=error").Parse(body)
	if err != nil {
		return nil, explain(err)
	}
	if err := circle(t); err != nil {
		return nil, err
	}
	return t, nil
}

// circle refuses a template that uses itself, by way of others or not. Nothing
// here needs that, and one without an end fills the stack, which stops the whole
// server before any time limit does.
func circle(t *template.Template) error {
	const under, done = 1, 2
	state := map[string]int{}
	var visit func(name string) error
	var walk func(l *parse.ListNode) error
	walk = func(l *parse.ListNode) error {
		if l == nil {
			return nil
		}
		for _, n := range l.Nodes {
			var err error
			switch n := n.(type) {
			case *parse.TemplateNode:
				if state[n.Name] == under {
					return &Error{Code: "circle", Line: n.Line, Name: n.Name, Detail: fmt.Sprintf("the template %q uses itself", n.Name)}
				}
				err = visit(n.Name)
			case *parse.RangeNode:
				err = cmp.Or(walk(n.List), walk(n.ElseList))
			case *parse.IfNode:
				err = cmp.Or(walk(n.List), walk(n.ElseList))
			case *parse.WithNode:
				err = cmp.Or(walk(n.List), walk(n.ElseList))
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	visit = func(name string) error {
		x := t.Lookup(name)
		if state[name] == done || x == nil || x.Tree == nil {
			return nil
		}
		state[name] = under
		defer func() { state[name] = done }()
		return walk(x.Root)
	}
	return visit(t.Name())
}

// Check says whether a template can be read at all.
func Check(body string) error {
	_, err := read(body)
	return err
}

var watch = template.Must(template.New("watch").Funcs(template.FuncMap{watched: func() string { return "" }}).Parse("{{" + watched + "}}")).Root.Nodes[0]

func insert(l *parse.ListNode) {
	if l == nil {
		return
	}
	for _, n := range l.Nodes {
		switch n := n.(type) {
		case *parse.RangeNode:
			insert(n.List)
			insert(n.ElseList)
			n.List.Nodes = append([]parse.Node{watch.Copy()}, n.List.Nodes...)
		case *parse.IfNode:
			insert(n.List)
			insert(n.ElseList)
		case *parse.WithNode:
			insert(n.List)
			insert(n.ElseList)
		}
	}
}

type limited struct {
	bytes.Buffer
	late func() error
}

func (l *limited) Write(b []byte) (int, error) {
	if err := l.late(); err != nil {
		return 0, err
	}
	if l.Len()+len(b) > maxText {
		return 0, errTooMuch
	}
	return l.Buffer.Write(b)
}

// counted reports the size of every text that a function makes, so that many of
// them do not take the memory of the server.
func counted(f any, add func(size int) error) any {
	v := reflect.ValueOf(f)
	return reflect.MakeFunc(v.Type(), func(in []reflect.Value) []reflect.Value {
		call := v.Call
		if v.Type().IsVariadic() {
			call = v.CallSlice
		}
		out := call(in)
		if out[0].Kind() == reflect.String {
			if err := add(out[0].Len()); err != nil {
				panic(err) // which the template language turns into its own error
			}
		}
		return out
	}).Interface()
}

// Render fills a template with data, all of it or nothing. The data become plain
// values first, see Plain.
func Render(body string, data any) (string, error) {
	t, err := read(body)
	if err != nil {
		return "", err
	}
	end := time.Now().Add(maxTime)
	late := func() error {
		if time.Now().After(end) {
			return errTooSlow
		}
		return nil
	}
	for _, x := range t.Templates() {
		if x.Tree != nil && x.Root != nil {
			insert(x.Root)
			x.Root.Nodes = append([]parse.Node{watch.Copy()}, x.Root.Nodes...)
		}
	}
	out, own := &limited{late: late}, template.FuncMap{watched: func() (string, error) { return "", late() }}
	made := 0
	for name, f := range functions {
		own[name] = counted(f, func(size int) error {
			if made += size; made > maxMade {
				return errTooMuch
			}
			return late()
		})
	}
	if err := t.Funcs(own).Execute(out, Plain(data)); err != nil {
		return "", explain(err)
	}
	return out.String(), nil
}

// Subject renders the first line of a mail, which must stay one line.
func Subject(body string, data any) (string, error) {
	s, err := Render(body, data)
	return strings.Join(strings.Fields(s), " "), err
}
