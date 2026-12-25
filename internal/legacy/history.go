package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// coversMore is why the daily figures of members and ports stay behind.
const coversMore = "a row covers 33 hours up to two at night, not a day, so its highest value may belong to the day before. import-traffic reads the exact days from the files of MRTG"

// measuredIn are the older settings that name directories with measurements.
var measuredIn = []string{"GRAPHER_BACKEND_MRTG_LOGDIR", "GRAPHER_BACKEND_SFLOW_ROOT"}

// trafficHistory says how the graphs of the older system come over. That is not
// done here, because their files are often on another machine.
func (im *importer) trafficHistory() {
	in := func(key string) string {
		if dir := im.given(key); dir != "" {
			return ", which the older system read in " + dir
		}
		return ""
	}
	im.todo("The history of traffic comes over in a step of its own, from the files of MRTG%s. Copy that directory to this server and run sudo peerloom-run import-traffic --mrtg DIRECTORY --dry-run. Do it soon: MRTG keeps values of five minutes for two days only.", in("GRAPHER_BACKEND_MRTG_LOGDIR"))
	if !off(im.env["GRAPHER_BACKEND_SFLOW_ENABLED"]) {
		im.todo("The history made from sFlow samples comes over in the same way with --sflow DIRECTORY, from the directory with ipv4 and ipv6 in it%s.", in("GRAPHER_BACKEND_SFLOW_ROOT"))
	}
}

// numbersKey is the setting that keeps the highest number of each table that came
// from the older system. Later ones were given out here, although a file of the
// older system may name them: those of records that were deleted there.
const numbersKey = "legacy.numbers"

// holdersKey keeps the member and the VLAN of every port VLAN. The files made
// from samples name nothing but the number, and by the time they are read the
// port may have been given to somebody else.
const holdersKey = "legacy.port_vlans"

// numbered are the tables whose numbers stand in the names of such files.
var numbered = []string{"infrastructures", "facilities", "switches", "vlans", "members", "ports", "port_links", "port_vlans", "core_bundles"}

func (im *importer) keepNumbers() error {
	set := map[string]int64{}
	for _, table := range numbered {
		var highest int64
		if err := im.tx.QueryRowContext(im.ctx, `SELECT coalesce(max(id), 0) FROM `+table).Scan(&highest); err != nil {
			return err
		}
		set[table] = highest
	}
	if err := im.setting(numbersKey, set); err != nil {
		return err
	}
	rs, err := im.tx.QueryContext(im.ctx, `SELECT v.id, p.member_id, v.vlan_id FROM port_vlans v JOIN ports p ON p.id = v.port_id`)
	if err != nil {
		return err
	}
	defer rs.Close()
	holders := map[int64][2]int64{}
	for rs.Next() {
		var id int64
		var h [2]int64
		if err := rs.Scan(&id, &h[0], &h[1]); err != nil {
			return err
		}
		holders[id] = h
	}
	if err := rs.Err(); err != nil {
		return err
	}
	return im.setting(holdersKey, holders)
}

// Numbers returns the highest number of each table that came from the older
// system, or nil when this database was not filled from one.
func Numbers(ctx context.Context, q queryer) (map[string]int64, error) {
	return kept[string, int64](ctx, q, numbersKey)
}

// Holders returns the member and the VLAN that each port VLAN had when it came
// over, by its number.
func Holders(ctx context.Context, q queryer) (map[int64][2]int64, error) {
	return kept[int64, [2]int64](ctx, q, holdersKey)
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func kept[K comparable, V any](ctx context.Context, q queryer, key string) (out map[K]V, err error) {
	var raw string
	err = q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(raw), &out)
	return out, err
}
