package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"peerloom/internal/identity"
)

// The page of the API keys lists addresses with the person's own numbers. Each
// of them has to work with a key of that person, and no other key has to.
func TestListedKeyUsesWork(t *testing.T) {
	d, id, h := testExchange(t)
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'peering');
		INSERT INTO ports (id,member_id) VALUES (4,2),(5,3); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V'); INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'sw1','sw1.example.net'); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (7,4,1),(8,5,1);
		INSERT INTO app_passwords (user_id,description,kind,hash,devices,expires_at,created_at) VALUES (1,'x','bcrypt','$2a$10$x',1,'2099-01-01T00:00:00Z','2026-01-01T00:00:00Z'); INSERT INTO mailing_lists (handle,name) VALUES ('news','News'); INSERT INTO as_names (asn,name) VALUES (64500,'Example Net')`); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, header, value string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(header, value)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for user, want := range map[string][]string{"both": {"check", "traffic", "macs", "addMac", "months", "members", "asName"}, "op": {"check", "allTraffic", "monitoring", "sflow", "appPasswords", "tacacs", "mailingList", "months", "members", "asName"}} {
		if _, err := d.Exec(`INSERT OR REPLACE INTO settings (key,value) VALUES ('ports','{"memberMacs":"managers"}')`); err != nil {
			t.Fatal(err)
		}
		token, _, err := id.Login(t.Context(), identity.Attempt{Username: user, Password: "test password one", IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		cookie := (&http.Cookie{Name: "peerloom", Value: token}).String()
		var made struct{ Key string }
		if w := send("POST", "/api/account/keys", "Cookie", cookie, `{"description":"x","lastDay":"`+tomorrow()+`","networks":[]}`); json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Key == "" {
			t.Fatalf("%s: no key: %s", user, w.Body)
		}
		var list struct {
			Items []struct{ For, Method, Path, About string }
		}
		if w := send("GET", "/api/account/keys/uses", "Cookie", cookie, ""); json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatal(w.Body)
		}
		var got []string
		for _, x := range list.Items {
			got = append(got, x.For)
			body, status := "", 200
			if x.For == "addMac" {
				body, status = `{"mac":"3c:49:37:00:00:01"}`, 201
			}
			if w := send(x.Method, x.Path, "X-IXP-Manager-API-Key", made.Key, body); w.Code != status {
				t.Errorf("%s: %s %s: %d %s", user, x.Method, x.Path, w.Code, w.Body)
			}
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: listed %v, want %v", user, got, want)
		}
		// The addresses behind the pages say that it is not the key that is wrong.
		if w := send("GET", "/api/ports", "Authorization", "Bearer "+made.Key, ""); w.Code != 403 || !strings.Contains(w.Body.String(), `"key_not_here"`) {
			t.Errorf("%s: on a page address: %d %s", user, w.Code, w.Body)
		}
	}
}

func tomorrow() string { return time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly) }
