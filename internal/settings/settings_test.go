package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/httpx"
)

func TestCatalogue(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Catalogue {
		for _, f := range s.Fields {
			if seen[f.Key] || !strings.HasPrefix(f.Key, s.ID+".") {
				t.Errorf("%s: repeated or in the wrong section", f.Key)
			}
			seen[f.Key] = true
			if f.Kind == Secret {
				if f.Default != nil {
					t.Errorf("%s: a secret has a default", f.Key)
				}
				continue
			}
			b, _ := json.Marshal(f.Default)
			if v, code := f.check(b); code != "" {
				t.Errorf("%s: its own default %s is refused: %v %s", f.Key, b, v, code)
			}
		}
	}
}

// The page puts a heading above the directory of MRTG. Whatever came after its
// two fields would read as if it were about MRTG as well.
func TestMRTGComesLast(t *testing.T) {
	for _, s := range Catalogue {
		if n := len(s.Fields); s.ID == "traffic" && (s.Fields[n-2].Key != "traffic.mrtgWorkDir" || s.Fields[n-1].Key != "traffic.mrtgFormat") {
			t.Errorf("the last fields are %s and %s", s.Fields[n-2].Key, s.Fields[n-1].Key)
		}
	}
}

func TestSaveAndRead(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	d.Exec(`INSERT INTO users (id,username,email) VALUES (1,'op','o@example.net'); INSERT INTO settings (key,value) VALUES ('ixf','{"fromNewerVersion":1}')`)
	box, _ := crypt.NewBox(bytes.Repeat([]byte{3}, 32))
	save := func(body string) (map[string]any, map[string]any, error) {
		t.Helper()
		var in map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		tx, err := d.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		before, after, err := Save(ctx, tx, box, 1, in)
		if err == nil {
			err = tx.Commit()
		}
		return before, after, err
	}
	type ixf struct {
		Public   bool
		HideAsns []uint32
		HideTags []string
	}
	var got ixf
	if err := Read(ctx, d, "ixf", &got); err != nil || !got.Public || got.HideAsns == nil {
		t.Errorf("defaults: %+v %v", got, err)
	}
	before, after, err := save(`{"ixf.public":false,"ixf.accessKey":"open sesame","ixf.hideAsns":[65550,13335,13335],"ixf.hideTags":[" quiet ",""]}`)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := json.Marshal([]any{before, after})
	if strings.Contains(string(log), "sesame") || strings.Contains(string(log), "v1:") || after["ixf.accessKey"] != "changed" || before["ixf.public"] != true {
		t.Errorf("audit description: %s", log)
	}
	if err := Read(ctx, d, "ixf", &got); err != nil || got.Public || len(got.HideAsns) != 2 || got.HideAsns[0] != 13335 || got.HideTags[0] != "quiet" {
		t.Errorf("stored: %+v %v", got, err)
	}
	if s, err := OpenSecret(ctx, d, box, "ixf.accessKey"); s != "open sesame" || err != nil {
		t.Errorf("secret: %q %v", s, err)
	}
	var raw string
	d.QueryRow(`SELECT value FROM settings WHERE key = 'ixf'`).Scan(&raw)
	if strings.Contains(raw, "sesame") || !strings.Contains(raw, "fromNewerVersion") {
		t.Errorf("stored row: %s", raw)
	}
	all, err := All(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := json.Marshal(all)
	if strings.Contains(string(page), "sesame") || strings.Contains(string(page), "v1:") || !strings.Contains(string(page), `"key":"ixf.accessKey","kind":"secret","default":null,"min":0,"max":255,"value":null,"set":true`) || !strings.Contains(string(page), `"updatedBy":"op"`) {
		t.Errorf("settings page: %s", page)
	}
	if _, after, err = save(`{"ixf.accessKey":null,"ixf.public":null}`); err != nil || after["ixf.accessKey"] != "not set" || after["ixf.public"] != true {
		t.Errorf("reset: %v %v", after, err)
	}
	if s, _ := OpenSecret(ctx, d, box, "ixf.accessKey"); s != "" {
		t.Errorf("the secret was not cleared")
	}

	var peering struct{ MatrixAccess string }
	if _, _, err = save(`{"peering.matrixAccess":"viewer"}`); err != nil || Read(ctx, d, "peering", &peering) != nil || peering.MatrixAccess != "viewer" {
		t.Errorf("one of several values: %+v %v", peering, err)
	}

	bad := map[string]string{
		`{"exchange.supportEmail":"noc@bayix"}`: "email_domain", `{"exchange.website":"www"}`: "url", `{"exchange.website":"http:/www.ix.example"}`: "url", `{"exchange.website":"mailto:noc@ix.example"}`: "url",
		`{"ixf.nope":1}`: "unknown", `{"nope":1}`: "unknown", `{"ixf.public":"yes"}`: "type", `{"documents.maxMegabytes":0}`: "range", `{"documents.maxMegabytes":1.5}`: "type",
		`{"exchange.supportEmail":"a@b, c@d"}`: "email", `{"exchange.website":"javascript:alert(1)"}`: "url", `{"exchange.country":"Ireland"}`: "country", `{"exchange.country":"zz"}`: "country",
		`{"exchange.city":"a\nb"}`: "characters", `{"exchange.siteName":"` + strings.Repeat("x", 101) + `"}`: "too_long", `{"ixf.accessKey":""}`: "required",
		`{"ixf.hideMemberKeys":["asnum"]}`: "choice", `{"ixf.hideAsns":[0]}`: "asn", `{"ixf.hideAsns":["13335"]}`: "asn",
		`{"traffic.members":"operator"}`: "choice", `{"traffic.exchange":["public"]}`: "type", `{"traffic.exchange":""}`: "choice", `{"network.interfaceTypes":[0]}`: "range", `{"network.interfaceTypes":["six"]}`: "type", `{"network.interfaceTypes":[2000]}`: "range", `{"routing.maxLen4":24}`: "unknown",
		`{"peering.matrixAccess":"everybody"}`: "choice", `{"peering.matrixAccess":["public"]}`: "type", `{"peering.lookbackDays":0}`: "range",
		`{"notify.alertsTo":["a@b.example","nobody"]}`: "email", `{"notify.alertsTo":["Ann <a@b.example>"]}`: "email", `{"notify.alertsTo":"a@b.example"}`: "type", `{"security.leakUrl":"ftp://example.net/"}`: "url", `{"retention.mailDays":1}`: "range",
	}
	for body, want := range bad {
		_, _, err := save(body)
		var e *httpx.Error
		if !errors.As(err, &e) || e.Status != 422 {
			t.Errorf("%s: %v", body, err)
			continue
		}
		for _, code := range e.Fields {
			if code != want {
				t.Errorf("%s: %s want %s", body, code, want)
			}
		}
	}
	if _, _, err := save(`{"exchange.city":"Cork","exchange.country":"zz1"}`); err == nil {
		t.Error("a half-valid change was accepted")
	}
	var n int
	if d.QueryRow(`SELECT count(*) FROM settings WHERE key = 'exchange'`).Scan(&n); n != 0 {
		t.Error("a refused change was partly stored")
	}
	var x Exchange
	if _, _, err = save(`{"exchange.website":"www.ix.example","exchange.supportEmail":"noc@ix.example"}`); err != nil || Read(ctx, d, "exchange", &x) != nil || x.Website != "https://www.ix.example" {
		t.Errorf("a web address without its scheme: %+v %v", x, err)
	}

	// Other modules decode these rows themselves, so the names and the place of
	// the sealed key are fixed.
	if _, _, err := save(`{"members.publicDirectory":false,"network.interfaceTypes":[161,6,6],"peeringdb.url":"https://pdb.example/api","peeringdb.apiKey":"k-123"}`); err != nil {
		t.Fatal(err)
	}
	var notify struct {
		Welcome  bool
		AlertsTo []string
	}
	if _, _, err := save(`{"notify.alertsTo":[" noc@example.net ","","b@example.net"]}`); err != nil {
		t.Fatal(err)
	}
	if err := Read(ctx, d, "notify", &notify); err != nil || !notify.Welcome || len(notify.AlertsTo) != 2 || notify.AlertsTo[0] == " noc@example.net " {
		t.Errorf("addresses: %+v %v", notify, err)
	}
	var members, network, sealed string
	if err := d.QueryRow(`SELECT (SELECT value FROM settings WHERE key = 'members'), (SELECT value FROM settings WHERE key = 'network'), json_extract(value, '$.apiKeyEnc') FROM settings WHERE key = 'peeringdb'`).Scan(&members, &network, &sealed); err != nil {
		t.Fatal(err)
	}
	if members != `{"publicDirectory":false}` || network != `{"interfaceTypes":[6,161]}` {
		t.Errorf("rows: %s %s", members, network)
	}
	if key, err := box.Open("settings:peeringdb:apiKey", sealed); err != nil || key != "k-123" {
		t.Errorf("PeeringDB key: %q %v", key, err)
	}
}
