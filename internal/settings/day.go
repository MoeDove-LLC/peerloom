package settings

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // so that a server without its own copy knows every zone

	"modernc.org/sqlite"
)

// What day it is depends on where one stands. The exchange has one answer, in
// the time zone of its settings, and everything that compares or stores a
// calendar date takes it from here: joining and leaving, cross-connect dates
// and letters. Times of events stay in UTC.
//
// Go code calls Day with its own clock. Queries use Today, or DayAt with a
// parameter that holds a time such as 2026-03-01T11:30:00Z.

// Today is an SQL expression for the exchange's current date.
var Today = DayAt(`'now'`)

// DayAt is an SQL expression for the exchange's date at a moment, which is an
// expression too. It is worked out once for a whole query.
func DayAt(moment string) string {
	return `(SELECT exchange_day((SELECT value FROM settings WHERE key = 'exchange'), ` + moment + `))`
}

// Day returns the exchange's date at a moment.
func Day(ctx context.Context, q Queryer, now time.Time) (string, error) {
	z, err := Zone(ctx, q)
	return now.In(z).Format(time.DateOnly), err
}

// Zone returns the exchange's time zone, UTC until somebody chooses one.
func Zone(ctx context.Context, q Queryer) (*time.Location, error) {
	stored, err := row(ctx, q, "exchange")
	if err != nil {
		return time.UTC, err
	}
	var name string
	json.Unmarshal(stored["timeZone"], &name) // absent counts as empty
	return zone(name), nil
}

var zones sync.Map // name to *time.Location, because loading reads a file

// zone falls back to UTC. Only a name that was removed from the time zone
// database gets that far, and it must not keep everybody from signing in.
func zone(name string) *time.Location {
	if z, ok := zones.Load(name); ok {
		return z.(*time.Location)
	}
	z, err := time.LoadLocation(name)
	if err != nil {
		z = time.UTC
	}
	zones.Store(name, z)
	return z
}

// KnownZone refuses "Local", which means something else on each server.
func KnownZone(name string) bool {
	_, err := time.LoadLocation(name)
	return err == nil && name != "" && !strings.EqualFold(name, "local")
}

func init() {
	sqlite.MustRegisterScalarFunction("exchange_day", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		var set map[string]json.RawMessage
		if raw, _ := args[0].(string); raw != "" {
			if err := json.Unmarshal([]byte(raw), &set); err != nil {
				return nil, fmt.Errorf("settings exchange: %w", err)
			}
		}
		var name string
		json.Unmarshal(set["timeZone"], &name) // as in Zone
		now := time.Now()
		if s, _ := args[1].(string); s != "now" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return nil, fmt.Errorf("exchange_day needs a time in UTC: %w", err)
			}
			now = t
		}
		return now.In(zone(name)).Format(time.DateOnly), nil
	})
}
