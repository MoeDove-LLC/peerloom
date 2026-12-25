package api

import (
	"fmt"
	"testing"
)

// Two letters are not enough: the code of a facility or an infrastructure goes
// into the member export, and "Ch" of a cut "China" is Switzerland.
func TestOnlyRealCountries(t *testing.T) {
	h := portsLab(t)
	facility := obj{"name": "New", "shortName": "new", "tag": "new", "city": "Shanghai"}
	for _, x := range []struct {
		method, path, field string
		body                func(code string) obj
	}{
		{"POST", "/facilities", "country", func(c string) obj { return portsWith(facility, obj{"country": c}) }},
		{"POST", "/infrastructures", "country", func(c string) obj { return obj{"name": "New", "shortName": "new", "primary": true, "country": c} }},
		{"PATCH", "/members/2", "company.country", func(c string) obj { return obj{"version": 1, "company": obj{"country": c}} }},
		{"PATCH", "/members/2", "billing.country", func(c string) obj { return obj{"version": 1, "billing": obj{"country": c}} }},
		{"PUT", "/settings", "exchange.country", func(c string) obj { return obj{"changes": obj{"exchange.country": c}} }},
	} {
		for _, code := range []string{"XX", "ZZ", "qq", "UK", "China"} {
			t.Run(fmt.Sprint(x.path, " ", x.field, " ", code), func(t *testing.T) {
				h.refused(x.method, x.path, x.body(code), map[string]string{x.field: "country"})
			})
		}
	}
	var f Facility
	h.must(200, "op", "POST", "/facilities", portsWith(facility, obj{"country": "cn"}), &f)
	if f.Country != "CN" {
		t.Errorf("stored %q", f.Country)
	}

	// What an older installation stored stays until somebody changes it.
	if _, err := h.DB.Exec(`UPDATE facilities SET country = 'XX' WHERE id = ?`, f.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/facilities/%d", f.ID)
	h.must(200, "op", "PUT", path, portsWith(facility, obj{"country": "XX", "city": "Pudong"}), &f)
	if f.Country != "XX" || f.City != "Pudong" {
		t.Errorf("saved %+v", f)
	}
	h.refused("PUT", path, portsWith(facility, obj{"country": "ZZ"}), map[string]string{"country": "country"})
}
