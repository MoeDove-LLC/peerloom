package texts

import (
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"time"
)

// Plain turns data into maps, lists, text, numbers and switches. Whatever a
// template can reach then is a value: a map answers for unknown names with an
// error, and nothing has a method that could be called. What a record holds
// nothing in, such as an empty number, is empty text.
func Plain(v any) any { return plain(reflect.ValueOf(v)) }

func plain(v reflect.Value) any {
	if !v.IsValid() {
		return ""
	}
	if s, ok := written(v); ok {
		return s
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return ""
		}
		return plain(v.Elem())
	case reflect.Struct:
		out := map[string]any{}
		fields(v, func(name string, x reflect.Value) { out[name] = plain(x) })
		return out
	case reflect.Map:
		out := map[string]any{}
		for _, k := range v.MapKeys() {
			out[fmt.Sprint(k.Interface())] = plain(v.MapIndex(k))
		}
		return out
	case reflect.Slice, reflect.Array:
		out := make([]any, v.Len())
		for i := range out {
			out[i] = plain(v.Index(i))
		}
		return out
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return v.Bool()
	}
	switch {
	case v.CanInt():
		return v.Int()
	case v.CanUint():
		return int64(v.Uint())
	case v.CanFloat():
		return v.Float()
	}
	return "" // a function or a channel has no value to show
}

// written are records that stand for one word.
func written(v reflect.Value) (string, bool) {
	if v.Kind() != reflect.Struct || !v.CanInterface() {
		return "", false
	}
	switch x := v.Interface().(type) {
	case time.Time:
		return x.UTC().Format(time.DateTime), true
	case netip.Addr:
		if !x.IsValid() {
			return "", true
		}
		return x.String(), true
	case netip.Prefix:
		if !x.IsValid() {
			return "", true
		}
		return x.String(), true
	}
	return "", false
}

// fields calls do for every field with a capital, those of a record inside
// another one included.
func fields(v reflect.Value, do func(string, reflect.Value)) {
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			fields(v.Field(i), do)
		} else if f.IsExported() {
			do(f.Name, v.Field(i))
		}
	}
}

// Field is one name that a template can use.
type Field struct {
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`              // text, number, switch, list or group
	Example string  `json:"example,omitempty"` // empty for lists and groups
	Fields  []Field `json:"fields,omitempty"`  // of a group, or of each entry of a list
}

// Fields lists the names in data, in the order of the program, each with the
// value it has there. Of a list the first entry is the example.
func Fields(data any) []Field { return listed(reflect.ValueOf(data), 0) }

func listed(v reflect.Value, depth int) (out []Field) {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		v = v.Elem()
	}
	if !v.IsValid() || depth > 6 {
		return nil
	}
	switch v.Kind() {
	case reflect.Struct:
		fields(v, func(name string, x reflect.Value) { out = append(out, describe(name, x, depth)) })
	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int {
			if fmt.Sprint(a) < fmt.Sprint(b) {
				return -1
			}
			return 1
		})
		for _, k := range keys {
			out = append(out, describe(fmt.Sprint(k), v.MapIndex(k), depth))
		}
	}
	return out
}

func describe(name string, v reflect.Value, depth int) Field {
	for v.IsValid() && v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	f := Field{Name: name, Kind: "text"}
	if !v.IsValid() {
		return f
	}
	t := v.Type()
	if t.Kind() == reflect.Pointer {
		if t = t.Elem(); v.IsNil() {
			v = reflect.Zero(t)
		} else {
			v = v.Elem()
		}
	}
	if s, ok := written(v); ok {
		f.Example = s
		return f
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		f.Kind, f.Fields = "group", listed(v, depth+1)
		return f
	case reflect.Slice, reflect.Array:
		f.Kind = "list"
		one := reflect.Zero(t.Elem())
		if v.Len() > 0 {
			one = v.Index(0)
		}
		for one.IsValid() && (one.Kind() == reflect.Pointer || one.Kind() == reflect.Interface) {
			one = one.Elem()
		}
		if _, word := written(one); one.IsValid() && !word && (one.Kind() == reflect.Struct || one.Kind() == reflect.Map) {
			f.Fields = listed(one, depth+1)
		} else if v.Len() > 0 {
			f.Example = short(fmt.Sprint(plain(one)))
		}
		return f
	case reflect.Bool:
		f.Kind = "switch"
	case reflect.String:
	default:
		f.Kind = "number"
	}
	switch x := plain(v).(type) {
	case float64:
		f.Example = strconv.FormatFloat(x, 'f', -1, 64)
	default:
		f.Example = short(fmt.Sprint(x))
	}
	return f
}

func short(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}
