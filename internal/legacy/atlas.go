package legacy

import (
	"encoding/json"
	"errors"
	"strings"

	"peerloom/internal/atlas"
)

const atlasEnv = "ATLAS_MEASUREMENT_KEY"

func (im *importer) atlasProbes() error {
	seen := map[[2]int64]bool{}
	return im.each("atlas_probes", "atlas_probes", func(r *row) error {
		member, probe := r.int("cust_id"), r.int("atlas_id")
		r.int("asn") // always that of the member
		asn := im.member[member].asn
		v := cols{"member_id": member, "probe": probe, "asn": asn, "anchor": r.bool("is_anchor"), "status": r.text("status"), "last_seen_at": r.at("last_connected"), "read_at": r.created("updated_at", "created_at")}
		for family, f := range map[int]string{4: "v4", 6: "v6"} {
			v["address_"+f] = r.addr(family, "address_"+f)
			v["ip"+f] = r.bool(f+"_enabled") && v["address_"+f] != nil
		}
		r.bool("is_public") // only public ones were asked for
		switch key := [2]int64{member, probe}; {
		case !im.known("cust", member):
			return r.skip("names a missing member")
		case asn == 0:
			return r.skip("belongs to a member without an AS number")
		case probe < 1 || seen[key]:
			return r.skip("is the same probe again, or has no number")
		default:
			seen[key] = true
		}
		return im.put("atlas_probes", v)
	})
}

// atlasRuns brings the runs with their measurements. The older system kept the
// answers of RIPE Atlas but never got as far as reading them, so that happens here,
// with the addresses that members have now. What it had left open is closed:
// nobody has asked this server to go on with it.
func (im *importer) atlasRuns() error {
	type run struct {
		vlan   int64
		family int
		open   bool
		over   string
	}
	runs, books := map[int64]run{}, map[[2]int64]*atlas.Book{}
	err := im.each("atlas_runs", "atlas_runs", func(r *row) error {
		id, x := r.int("id"), run{family: int(r.int("protocol"))}
		if x.family != 4 && x.family != 6 {
			return r.skip("has no protocol")
		}
		v := cols{"id": id, "family": x.family, "vlan": unrecorded, "created_at": r.created("created_at", "scheduled_at"), "started_at": r.at("started_at"), "finished_at": r.at("completed_at")}
		v["scheduled_at"] = r.at("scheduled_at", "created_at")
		if v["scheduled_at"] == nil {
			v["scheduled_at"] = v["created_at"]
		}
		if vlan := im.link(r, "vlan_id", "vlan"); vlan != nil {
			x.vlan = vlan.(int64)
			v["vlan_id"], v["vlan"] = vlan, im.vlanName[x.vlan]
		}
		if v["finished_at"] == nil {
			x.open = true
			v["finished_at"], v["stopped_at"] = stamp(im.now), stamp(im.now)
			r.warn("was still open and is closed now")
		}
		x.over = v["finished_at"].(string)
		runs[id] = x
		return im.put("atlas_runs", v)
	})
	if err != nil {
		return err
	}
	read, seen := map[int64]bool{}, map[[3]int64]bool{} // measurements whose path could be read, and pairs
	err = im.each("atlas_measurements", "atlas_measurements", func(r *row) error {
		id, source, target := r.int("id"), r.int("cust_source"), r.int("cust_dest")
		x, known := runs[r.int("run_id")]
		said, answer := strings.ToLower(r.text("atlas_state")), r.raw("atlas_data")
		r.raw("atlas_request") // the state is all that is of use in it
		v := cols{"id": id, "run_id": r.int("run_id"), "source_id": source, "target_id": target, "atlas_id": r.positive("atlas_id"), "sent_at": r.at("atlas_create", "atlas_start"), "ended_at": r.at("atlas_stop")}
		if v["finished_at"] = v["ended_at"]; v["finished_at"] == nil {
			v["finished_at"] = x.over
		}
		switch key := [3]int64{r.int("run_id"), source, target}; {
		case !known:
			return r.skip("belongs to a run that is missing")
		case !im.known("cust", source) || !im.known("cust", target) || source == target:
			return r.skip("names a missing member")
		case seen[key]:
			return r.skip("is about the same two members again")
		default:
			seen[key] = true
		}
		switch {
		case said == "failed":
			v["state"] = "failed"
		case said == "no suitable probes":
			v["state"] = "no_probes"
		case strings.HasPrefix(said, "abandon"): // it wrote ABANDONNED
			v["state"] = "abandoned"
		case v["atlas_id"] == nil:
			v["state"] = "request_failed"
		case v["ended_at"] == nil:
			v["state"] = "cancelled"
		default:
			v["state"] = "no_result"
		}
		var inner string // a text that holds JSON, depending on the release
		if json.Unmarshal([]byte(answer), &inner) == nil && inner != "" {
			answer = inner
		}
		if found, err := atlas.Parse([]byte(answer)); err == nil {
			at := [2]int64{x.vlan, int64(x.family)}
			if books[at] == nil {
				if books[at], err = atlas.Open(im.ctx, im.tx, x.vlan, x.family); err != nil {
					return err
				}
			}
			v["state"], v["address"], v["detail"] = "done", found.To, found.Said
			v["verdict"] = books[at].Judge(found.Hops, source, target, found.To, im.member[target].name)
			b, err := json.Marshal(found.Hops)
			if err != nil {
				return err
			}
			v["hops"], read[id] = string(b), true
		} else if s := strings.TrimSpace(answer); s != "" && s != "null" && s != "{}" && !errors.Is(err, atlas.ErrNoResult) {
			r.warn("the answer of RIPE Atlas cannot be read; stored without a path")
		}
		return im.put("atlas_measurements", v)
	})
	if err != nil {
		return err
	}
	if len(read) > 0 {
		im.rep.Notes = append(im.rep.Notes, "The paths that RIPE Atlas had measured were read again, with the addresses that members have now. Where one has changed hands since, an old path can name the wrong member.")
	}
	return im.each("atlas_results", "", func(r *row) error {
		if read[r.int("measurement_id")] {
			return r.skip("read again from the answer of RIPE Atlas")
		}
		return r.skip("in a form that only the older software reads, and there is no answer of RIPE Atlas beside it")
	})
}

// atlasKey hands on the key. The older system asked for nothing by itself.
func (im *importer) atlasKey() error {
	key := im.given(atlasEnv)
	if off(key) {
		return nil
	}
	im.todo("The key for RIPE Atlas came along, so Peerloom asks there once a week which members have probes. Measurements begin only when an operator starts them. Remove the key under Settings, RIPE Atlas, if you do not want that.")
	return im.setting("atlas", map[string]string{"apiKeyEnc": im.box.Seal("settings:atlas:apiKey", key)})
}
