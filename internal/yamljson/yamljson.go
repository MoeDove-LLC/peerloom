// Package yamljson writes JSON as a YAML document. Automation templates read
// either form, and producing both from one value keeps them identical.
package yamljson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var plainKey = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*|[1-9][0-9]*|0)$`)

// A key that YAML 1.1 readers would take for a boolean or null needs quotes.
var reserved = map[string]bool{"y": true, "n": true, "yes": true, "no": true, "on": true, "off": true, "true": true, "false": true, "null": true}

// Convert keeps the order of keys. The input must be valid JSON.
func Convert(src []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(src))
	d.UseNumber()
	out := &bytes.Buffer{}
	out.WriteString("---")
	if err := value(d, out, 0, false); err != nil {
		return nil, fmt.Errorf("yaml: %w", err)
	}
	out.WriteString("...\n")
	return out.Bytes(), nil
}

// value writes one value after "key:" or "-". Containers go on new lines. A
// mapping inside a list starts on the line of its dash.
func value(d *json.Decoder, out *bytes.Buffer, indent int, afterDash bool) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch v := t.(type) {
	case json.Delim:
		if !d.More() {
			fmt.Fprintf(out, " %s\n", map[json.Delim]string{'{': "{}", '[': "[]"}[v])
			_, err := d.Token()
			return err
		}
		if !afterDash || v == '[' {
			out.WriteByte('\n')
		}
		for first := true; d.More(); first = false {
			if afterDash && v == '{' && first {
				out.WriteByte(' ')
			} else {
				out.WriteString(strings.Repeat(" ", indent))
			}
			if v == '[' {
				out.WriteByte('-')
				if err := value(d, out, indent+2, true); err != nil {
					return err
				}
				continue
			}
			k, err := d.Token()
			if err != nil {
				return err
			}
			key := k.(string)
			if !plainKey.MatchString(key) || reserved[strings.ToLower(key)] {
				key = quote(key)
			}
			out.WriteString(key + ":")
			if err := value(d, out, indent+2, false); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	case string:
		out.WriteString(" " + quote(v) + "\n")
	case nil:
		out.WriteString(" ~\n")
	default: // numbers and booleans read the same in both formats
		fmt.Fprintf(out, " %v\n", v)
	}
	return nil
}

// quote relies on YAML double-quoted strings being a superset of JSON strings.
func quote(s string) string {
	b := &bytes.Buffer{}
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // a string always encodes
	return strings.TrimSpace(b.String())
}
