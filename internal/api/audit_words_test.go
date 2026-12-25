package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The log keeps records as the program holds them: fields by their names in
// the code and choices as codes. Whatever any test here has logged must have
// words in both languages. A new field gets a text in platform.auditField, a
// new code a group in web/src/pages/platform/audit-codes.ts, and a field that
// takes what people type a place in auditTyped.
func TestMain(m *testing.M) {
	seen := auditWords{fields: map[string]string{}, codes: map[[2]string]string{}}
	auditSeen = seen.look
	templateSeen = mailFields.look
	code := m.Run()
	if wrong := mailFields.wrong(); len(wrong) > 0 {
		fmt.Printf("--- FAIL: templateMails has other fields than the mails\n    %s\n", strings.Join(wrong, "\n    "))
		code = max(code, 1)
	}
	if missing := seen.missing(); len(missing) > 0 {
		fmt.Printf("--- FAIL: the activity log has no words for\n    %s\n", strings.Join(missing, "\n    "))
		code = max(code, 1)
	}
	os.Exit(code)
}

// auditTyped are fields whose values look like codes and are not: people or
// devices choose the words, or nobody does, as with the identifier of a key.
var auditTyped = strings.Fields(`accessKey clientId address body coloCircuitRef coloReference configName description handle hostname invitedBy label lagName lagPrefix lastError lockPair name names notes pair pauseReason peerName privateNotes reason
	server sha256 shortName slug stateReason switch switchPort tag text title username vlan contact_group.kind error graphTitle nocEmail subject identifier`)

type auditWords struct {
	sync.Mutex
	fields map[string]string    // and a record that has the field
	codes  map[[2]string]string // field and value
}

func (w *auditWords) look(entity string, records ...any) {
	w.Lock()
	defer w.Unlock()
	for _, r := range records {
		if r == nil {
			continue
		}
		w.shape(entity, reflect.TypeOf(r))
		var v any
		if raw, err := json.Marshal(r); err == nil && json.Unmarshal(raw, &v) == nil {
			w.content(entity, "", v)
		}
	}
}

// shape finds the fields that are empty this time as well.
func (w *auditWords) shape(entity string, t reflect.Type) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t.Implements(reflect.TypeFor[json.Marshaler]()) {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || !f.IsExported() && !f.Anonymous {
			continue
		}
		if name == "" && !f.Anonymous {
			name = f.Name
		}
		if name != "" {
			w.fields[name] = entity
		}
		// What a switch reported, for example, is left out of its record.
		if options != "omitempty" {
			w.shape(entity, f.Type)
		}
	}
}

var auditCode = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[_ -][a-z0-9]+)*$`)

func (w *auditWords) content(entity, field string, v any) {
	switch v := v.(type) {
	case string:
		if field != "identifier" && auditCode.MatchString(v) { // that of an API key is random, and now and then has the form of a code
			w.codes[[2]string{field, v}] = entity
		}
	case []any:
		for _, x := range v {
			w.content(entity, field, x)
		}
	case map[string]any:
		for k, x := range v {
			w.fields[k] = entity
			w.content(entity, k, x)
		}
	}
}

// missing repeats what audit-words.ts and audit-codes.ts do to find a text.
func (w *auditWords) missing() (out []string) {
	bare := func(s string) string { return regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(strings.ToLower(s), "") }
	last := func(s string) string { return s[strings.LastIndexAny(s, " .")+1:] }
	source, err := os.ReadFile("../../web/src/pages/platform/audit-codes.ts")
	if err != nil {
		return []string{err.Error()}
	}
	groups := map[string][]string{}
	for _, m := range regexp.MustCompile(`(\w+): \[('[^\]]+')\]`).FindAllStringSubmatch(string(source), -1) {
		groups[m[1]] = strings.Split(strings.Trim(m[2], "'"), "', '")
	}
	for _, language := range []string{"en", "zh"} {
		all, names := map[string]string{}, map[string]bool{}
		for _, area := range []string{"members", "network", "patch", "peering", "people", "platform", "ports", "post", "registry", "reports", "routing", "content", "templates", "maps"} {
			said, err := areaTexts(area, language)
			if err != nil {
				return []string{err.Error()}
			}
			maps.Copy(all, said)
		}
		for key := range all {
			for _, group := range []string{"platform.auditField.", "members.field."} {
				if f, ok := strings.CutPrefix(key, group); ok {
					names[bare(f)] = true
				}
			}
		}
		for f, entity := range w.fields {
			known := func(f string) bool {
				return names[bare(f)] || all["platform.setting."+f] != "" || all["ports.settings."+f] != ""
			}
			// "Ethernet1 role" of many ports at once, and "info.en" of the texts of letters.
			if !known(f) && !(strings.Contains(f, " ") && known(last(f))) && all["patch.mail.kind."+strings.TrimSuffix(f, "."+last(f))] == "" {
				out = append(out, fmt.Sprintf("%s: the field %q of %s", language, f, entity))
			}
		}
		for c, entity := range w.codes {
			field, value := c[0], strings.ReplaceAll(c[1], " ", "_")
			keys := append(slices.Clone(groups[bare(field)]), groups[bare(last(field))]...)
			for i, k := range keys {
				if !strings.Contains(k, "*") {
					k += ".*"
				}
				keys[i] = strings.Replace(k, "*", value, 1)
			}
			if strings.Contains(field, ".") {
				keys = append(keys, "platform.settings.audience."+value)
			}
			name := strings.ToLower(last(field)[:1]) + last(field)[1:]
			if !slices.ContainsFunc(keys, func(k string) bool { return all[k] != "" }) && !slices.Contains(auditTyped, name) && !slices.Contains(auditTyped, entity+"."+name) {
				out = append(out, fmt.Sprintf("%s: %q in the field %q of %s", language, c[1], field, entity))
			}
		}
	}
	slices.Sort(out)
	return out
}
