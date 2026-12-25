package fdb

import (
	"context"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

type session struct{ *gosnmp.GoSNMP }

// Dial opens an SNMP v2c session. Nothing is sent before the first walk.
func Dial(ctx context.Context, t Target) (Walker, error) {
	if t.Community == "" {
		return nil, errNoCommunity
	}
	host, port := split(t.Host)
	g := &gosnmp.GoSNMP{Target: host, Port: port, Community: t.Community, Version: gosnmp.Version2c, Context: ctx, Timeout: 3 * time.Second, Retries: 1, MaxOids: 60, MaxRepetitions: 25}
	if err := g.Connect(); err != nil {
		return nil, err
	}
	return session{g}, nil
}

func (s session) Close() error { return s.Conn.Close() }

func (s session) Walk(root string, each func(string, any)) error {
	return s.BulkWalk("."+root, func(p gosnmp.SnmpPDU) error {
		if suffix, ok := strings.CutPrefix(strings.TrimPrefix(p.Name, "."), root+"."); ok {
			each(suffix, p.Value)
		}
		return nil
	})
}
