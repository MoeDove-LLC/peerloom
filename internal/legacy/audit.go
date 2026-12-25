package legacy

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// entities gives the older system's record types the names used here.
var entities = map[string]string{"Customer": "member", "CustomerNote": "note", "CustomerTag": "tag", "CustomerToUser": "membership", "User": "user", "User2FA": "totp", "ApiKey": "api_key", "AppPassword": "app_password", "Contact": "contact", "ContactGroup": "contact_group",
	"CompanyBilling": "member", "CompanyRegisteredDetail": "member", "CustomerEquipment": "equipment", "Location": "facility", "Cabinet": "rack", "Vendor": "vendor", "Switcher": "switch", "SwitchPort": "switch_port",
	"Infrastructure": "infrastructure", "Vlan": "vlan", "NetworkInfo": "subnet", "IPv4Address": "ip_address", "IPv6Address": "ip_address", "VirtualInterface": "port", "PhysicalInterface": "port_link", "VlanInterface": "port_vlan",
	"Layer2Address": "port_mac", "SflowReceiver": "sflow_target", "CoreBundle": "core_bundle", "CoreLink": "core_link", "ConsoleServer": "console_server", "ConsoleServerConnection": "console_connection",
	"PatchPanel": "patch_panel", "PatchPanelPort": "patch_port", "PatchPanelPortFile": "patch_file", "Router": "router", "RouteServerFilter": "rs_rule", "IrrdbConfig": "irr_source",
	"DocstoreFile": "document", "DocstoreDirectory": "document_folder", "DocstoreCustomerFile": "document", "DocstoreCustomerDirectory": "document_folder"}

var humps = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// secret names fields whose values never belong in a log.
var secret = regexp.MustCompile(`(?i)pass|secret|md5|community|snmp|token|hash|key|salt|loa_code|storage_location`)

const hidden = "(hidden)"

// hide replaces secrets at any depth.
func hide(name string, v any) any {
	if v == nil || v == "" {
		return v
	}
	if secret.MatchString(name) {
		return hidden
	}
	switch x := v.(type) {
	case map[string]any:
		for k := range x {
			x[k] = hide(k, x[k])
		}
	case []any:
		for i := range x {
			x[i] = hide("", x[i])
		}
	case string:
		// Some fields hold JSON of their own.
		var inner any
		if s := strings.TrimSpace(x); (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) && json.Unmarshal([]byte(s), &inner) == nil {
			return hide("", inner)
		}
	}
	return v
}

type fields map[string]any

func (f *fields) UnmarshalJSON(b []byte) error {
	// PHP writes an empty object as [].
	if s := bytes.TrimSpace(b); len(s) == 0 || s[0] != '{' {
		return nil
	}
	return json.Unmarshal(b, (*map[string]any)(f))
}

func (im *importer) auditTrail() error {
	return im.each("log", "audit_log", func(r *row) error {
		action, ok := map[string]string{"CREATED": "create", "UPDATED": "update", "DELETED": "delete"}[strings.ToUpper(r.text("action"))]
		if !ok {
			return r.skip("records an unknown action")
		}
		model := r.text("model")
		entity := entities[model]
		if entity == "" {
			entity = first(strings.ToLower(humps.ReplaceAllString(model, "${1}_${2}")), "unknown")
		}
		var body struct{ New, Old, Changed fields }
		if s := r.text("models"); s != "" && json.Unmarshal([]byte(s), &body) != nil {
			r.warn("details of the change cannot be read; only the message was kept")
		}
		names := body.Changed
		switch action {
		case "create":
			names = body.New
		case "delete":
			names = either(body.Old, body.New)
		}
		changes := map[string][2]any{}
		for k := range names {
			if slices.Contains(bookkeeping, k) || k == "id" {
				continue
			}
			var pair [2]any
			switch action {
			case "create":
				pair[1] = hide(k, names[k])
			case "delete":
				pair[0] = hide(k, names[k])
			default:
				after, has := body.New[k]
				if !has {
					after = names[k]
				}
				pair = [2]any{hide(k, body.Old[k]), hide(k, after)}
			}
			if pair[0] != nil && pair[0] != "" || pair[1] != nil && pair[1] != "" {
				changes[k] = pair
			}
		}
		text, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		// Only a member that still exists: its number could be given to a new
		// one, who must not see this entry.
		var member any
		candidates := []any{body.New["custid"], body.New["cust_id"], body.New["customer_id"], body.Old["custid"], body.Old["cust_id"], body.Old["customer_id"]}
		if model == "Customer" {
			candidates = []any{r.text("model_id")}
		}
		for _, c := range candidates {
			if n := number(c); im.known("cust", n) {
				member = n
				break
			}
		}
		var actor any
		if n := r.int("user_id"); im.known("user", n) {
			actor = n
		}
		summary := first(r.text("message"), entity+" "+r.text("model_id"))
		return im.put("audit_log", cols{"id": r.int("id"), "at": r.created("created_at"), "actor_id": actor, "action": action, "entity": entity, "entity_id": r.positive("model_id"), "member_id": member, "summary": summary, "changes": string(text)})
	})
}

func either(a, b fields) fields {
	if len(a) > 0 {
		return a
	}
	return b
}

func number(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// preferences translates the JSON a user's settings were kept in.
func (im *importer) preferences(r *row, user int64) (string, error) {
	var old struct {
		Notes       json.RawMessage
		MailingList fields `json:"mailinglist"`
	}
	raw := r.text("prefs")
	if strings.HasPrefix(raw, "{") && json.Unmarshal([]byte(raw), &old) != nil {
		r.warn("preferences cannot be read; reset to the defaults")
		return "{}", nil
	}
	var notes struct {
		Notify   string `json:"global_notifs"`
		ReadUpTo string `json:"read_upto"`
		LastRead fields `json:"last_read"`
		Members  fields `json:"customer_watching"`
		Notes    fields `json:"note_watching"`
	}
	if bytes.HasPrefix(bytes.TrimSpace(old.Notes), []byte("{")) && json.Unmarshal(old.Notes, &notes) != nil {
		r.warn("note preferences cannot be read; reset to the defaults")
	}
	read := map[int64]time.Time{}
	if t, err := time.ParseInLocation(time.DateTime, notes.ReadUpTo, im.zone); err == nil {
		read[0] = t
	}
	for k, v := range notes.LastRead {
		if t, err := time.ParseInLocation(time.DateTime, str(v), im.zone); err == nil {
			read[number(k)] = t
		}
	}
	if len(read) > 0 {
		im.readNotes[user] = read
	}
	ids := func(f fields) []int64 {
		out := []int64{}
		for k := range f {
			if n := number(k); n > 0 {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	out := map[string]any{}
	if slices.Contains([]string{"none", "watched", "all"}, notes.Notify) {
		out["noteMail"] = notes.Notify
	}
	im.watching[user] = [2][]int64{ids(notes.Members), ids(notes.Notes)}
	for name, on := range old.MailingList {
		// Two parts of the older system wrote 1 and "1" and only one was read back.
		// Null is what a box without a tick left behind.
		im.answered(name, user, number(on) == 1 || on == true)
	}
	b, err := json.Marshal(out)
	return string(b), err
}
