package texts

import (
	"fmt"
	"html"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"unicode"
)

// Function is one that an exchange can use beside those of the template language.
type Function struct {
	Name string `json:"name"`
	Use  string `json:"use"` // an example
}

// Functions stand in the order in which the interface explains them.
var Functions = []Function{
	{"join", `{{join .List ", "}}`}, {"inc", `{{range $i, $x := .List}}{{inc $i}}{{end}}`}, {"add", `{{add .Number 100}}`}, {"speed", `{{speed 10000}}`}, {"pad", `{{pad 20 .Name}}`},
	{"lower", `{{lower .Name}}`}, {"upper", `{{upper .Name}}`}, {"slug", `{{slug .Name}}`}, {"trim", `{{trim .Name}}`}, {"replace", `{{replace " " "_" .Name}}`},
	{"contains", `{{if contains "test" .Name}}`}, {"hasPrefix", `{{if hasPrefix "sw" .Name}}`}, {"softwrap", `{{softwrap .List 4 ", " "" 4 0 ";"}}`},
}

// functions also holds the ones of the language that could ask for any amount of
// memory: here they stop at the limit for a whole text.
var functions = template.FuncMap{
	"join":      join,
	"softwrap":  softwrap,
	"pad":       pad,
	"lower":     strings.ToLower,
	"upper":     strings.ToUpper,
	"trim":      strings.TrimSpace,
	"contains":  func(part, s string) bool { return strings.Contains(s, part) },
	"hasPrefix": func(start, s string) bool { return strings.HasPrefix(s, start) },
	"replace": func(old, new, s string) (string, error) {
		if len(s)+strings.Count(s, old)*len(new) > maxText {
			return "", errTooMuch
		}
		return strings.ReplaceAll(s, old, new), nil
	},
	"slug":  Slug,
	"speed": Speed,
	"inc":   func(n any) (int64, error) { return add(n, 1) },
	"add":   add,

	"print":    func(a ...any) (string, error) { return format(a, fmt.Sprint) },
	"println":  func(a ...any) (string, error) { return format(a, fmt.Sprintln) },
	"printf":   printf,
	"html":     func(s string) (string, error) { return escape(s, html.EscapeString) },
	"urlquery": func(s string) (string, error) { return escape(s, url.QueryEscape) },
	"js":       func(s string) (string, error) { return escape(s, template.JSEscapeString) },
}

func escape(s string, do func(string) string) (string, error) {
	if len(s) > maxText/8 { // each character can become several
		return "", errTooMuch
	}
	return do(s), nil
}

func format(a []any, do func(...any) string) (string, error) {
	size := 0
	for _, v := range a {
		if size += length(v); size > maxText {
			return "", errTooMuch
		}
	}
	return do(a...), nil
}

func length(v any) int {
	if s, ok := v.(string); ok {
		return len(s)
	}
	return len(fmt.Sprint(v))
}

// wide finds a width that nobody needs, and one that is taken from a value.
var wide = regexp.MustCompile(`%[^a-zA-Z%]*(\d{4}|\*)`)

func printf(layout string, a ...any) (string, error) {
	if wide.MatchString(layout) {
		return "", fmt.Errorf("the width in %q is too large", layout)
	}
	// A layout can name the same value again and again.
	most := 1000
	for _, v := range a {
		most = max(most, length(v))
	}
	if n := strings.Count(layout, "%"); len(layout) > maxText || n > 0 && most > maxText/n {
		return "", errTooMuch
	}
	return format(a, func(a ...any) string { return fmt.Sprintf(layout, a...) })
}

func words(list any) ([]string, error) {
	v := reflect.ValueOf(list)
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		return nil, fmt.Errorf("needs a list, not %q", fmt.Sprint(list))
	}
	out := make([]string, v.Len())
	for i := range out {
		out[i] = fmt.Sprint(v.Index(i).Interface())
	}
	return out, nil
}

func join(list any, between string) (string, error) {
	all, err := words(list)
	if err != nil {
		return "", err
	}
	size := len(all) * len(between)
	for _, s := range all {
		size += len(s)
	}
	if size > maxText {
		return "", errTooMuch
	}
	return strings.Join(all, between), nil
}

func pad(width int, v any) (string, error) {
	if width > 1000 || width < -1000 {
		return "", fmt.Errorf("the width %d is too large", width)
	}
	return fmt.Sprintf("%-*v", width, v), nil
}

// softwrap writes a list in lines of a few items each, the way the older system
// did for prefix lists: items with a separator between them, a line end and an
// indent after each full line, and an end that stands on a line of its own when
// there is more than one line. Every item but the last of a line is filled up
// with spaces to the width, its separator included.
func softwrap(list any, perLine int, separator, lineEnd string, indent int, width int, end string) (string, error) {
	all, err := words(list)
	if err != nil {
		return "", err
	}
	if perLine < 1 || indent < 0 || indent > 1000 || width < 0 || width > 1000 {
		return "", fmt.Errorf("needs at least one item in a line and spaces from 0 to 1000")
	}
	var b strings.Builder
	for i, s := range all {
		last := i == len(all)-1
		if !last {
			s += separator
		}
		switch {
		case last:
			b.WriteString(s)
		case (i+1)%perLine == 0:
			b.WriteString(s + lineEnd + "\n" + strings.Repeat(" ", indent))
		default:
			fmt.Fprintf(&b, "%-*s", width, s)
		}
		if b.Len() > maxText {
			return "", errTooMuch
		}
	}
	if end != "" && len(all) > perLine {
		b.WriteByte('\n')
	}
	b.WriteString(end)
	return b.String(), nil
}

// Slug is a name as Nagios takes it: lower case, and a hyphen for everything
// that is no letter or digit.
func Slug(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return unicode.ToLower(r)
		}
		return '-'
	}, s)
}

// Speed writes Mbit/s the way people say it.
func Speed(mbps any) (string, error) {
	n, err := add(mbps, 0)
	if err != nil || n == 0 {
		return "", err
	}
	if n < 1000 {
		return strconv.FormatInt(n, 10) + " Mbit/s", nil
	}
	return strconv.FormatFloat(float64(n)/1000, 'f', -1, 64) + " Gbit/s", nil
}

func add(numbers ...any) (sum int64, err error) {
	for _, n := range numbers {
		switch v := reflect.ValueOf(n); {
		case v.CanInt():
			sum += v.Int()
		case v.CanUint():
			sum += int64(v.Uint())
		default:
			return 0, fmt.Errorf("needs a number, not %q", fmt.Sprint(n))
		}
	}
	return sum, nil
}
