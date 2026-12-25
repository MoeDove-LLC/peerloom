package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

// Working out a large block takes a while. Nobody's save may wait for a plan
// that stores nothing, and a plan is not held up by a save either.
func TestPlansOfBlocksDoNotWaitForWriters(t *testing.T) {
	h := portsLab(t)
	add := obj{"network": "198.51.100.0/29", "preview": true}
	vlan := obj{"infrastructureId": 1, "name": "New", "tag": 77, "configName": "new", "ipv4": "192.0.2.64/26", "ipv6": "2001:db8:5::/64", "pool": obj{"ipv4": true, "ipv6": "count", "ipv6Count": 10, "reserveFirst": 3, "reservedFor": "Us"}}
	tx, err := h.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var plan struct{ VLAN VLAN }
	for _, c := range []struct {
		method, path string
		body, out    any
	}{
		{"POST", "/vlans/3/addresses/add", add, nil},
		{"POST", "/vlans/1/addresses/remove", obj{"network": "192.0.2.0/28", "preview": true}, nil},
		{"POST", "/vlans/plan", vlan, &plan},
		{"GET", "/vlans/3/removal", nil, nil},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		w := h.send("op", httptest.NewRequestWithContext(ctx, c.method, c.path, portsBody(t, c.body)))
		cancel()
		if w.Code != 200 {
			t.Errorf("%s %s waits for the writer: %d %s", c.method, c.path, w.Code, w.Body)
		} else if c.out != nil {
			portsDecode(t, w.Body.Bytes(), c.out)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	// The plan and the deed show the same record.
	var made struct{ VLAN VLAN }
	h.must(201, "op", "POST", "/vlans", vlan, &made)
	made.VLAN.ID, made.VLAN.Version = 0, 0 // a plan has neither
	if plan.VLAN != made.VLAN || plan.VLAN.Pool4 != (PoolCount{62, 59}) {
		t.Errorf("planned %+v\nmade    %+v", plan.VLAN, made.VLAN)
	}
}
