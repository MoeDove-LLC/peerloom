package legacy

import (
	"cmp"
	"slices"
)

import (
	"fmt"
	"time"

	"peerloom/internal/traffic"
)

// graphAccess names the older settings about who may see graphs, and what they
// are called here. The numbers they hold are the older levels of privilege.
var graphAccess = []struct{ old, name string }{
	{"GRAPHER_ACCESS_IXP", "exchange"}, {"GRAPHER_ACCESS_INFRASTRUCTURE", "infrastructures"}, {"GRAPHER_ACCESS_LOCATION", "facilities"}, {"GRAPHER_ACCESS_VLAN", "vlans"},
	{"GRAPHER_ACCESS_SWITCH", "switches"}, {"GRAPHER_ACCESS_TRUNK", "core"}, {"GRAPHER_ACCESS_CUSTOMER", "members"},
	{"GRAPHER_ACCESS_P2P", "pairs"},
}

const mrtgBefore = "GRAPHER_BACKEND_MRTG_"

// mrtg keeps the directory and the kind of files of MRTG, so that it goes on
// with them when Peerloom writes its configuration. What was not set there had
// other defaults than here.
func (im *importer) mrtg(set map[string]string) {
	if im.env == nil {
		im.todo("If you keep MRTG running, enter its directory and the kind of its files under Settings, Traffic statistics, before it takes its configuration from Peerloom. With others it begins new files.")
		return
	}
	if !slices.Contains(im.list("GRAPHER_BACKENDS"), "mrtg") {
		return
	}
	set["mrtgWorkDir"], set["mrtgFormat"] = cmp.Or(im.given(mrtgBefore+"WORKDIR"), "/tmp"), "log"
	if im.env[mrtgBefore+"DBTYPE"] == "rrd" {
		set["mrtgFormat"] = "rrd"
	}
	im.todo("Peerloom measures traffic without MRTG. If you keep MRTG running, its configuration can come from Peerloom, with the same files below %s. Compare the two configurations first, and take over lines of your own, such as trunks and what stood in your header and footer: see docs/mrtg.md.", set["mrtgWorkDir"])
}

// trafficSettings carries over who may see which traffic. What the older
// configuration leaves to its default is not opened to everybody here.
func (im *importer) trafficSettings() error {
	set, silent := map[string]string{}, false
	for _, g := range graphAccess {
		v, ok := im.env[g.old]
		if !ok {
			silent = silent || g.name != "members" && g.name != "pairs"
			continue
		}
		strictest := "operator"
		if g.name == "members" || g.name == "pairs" {
			strictest = "own"
		}
		who := map[string]string{"0": "public", "1": "viewer", "2": "manager"}[v]
		if who == "" { // 3, and everything the older system could not read as a number
			who = strictest
		}
		set[g.name] = who
	}
	im.trafficHistory()
	if !off(im.env[sampling]) {
		im.todo("The older system measured the traffic between members from sFlow samples. Peerloom does too, once a collector sends them: run peerloom read-sflow on the machine that receives the samples, as docs/sflow.md says. It can run beside the older collector.")
	}
	if im.env != nil && silent {
		im.todo("The older system showed traffic graphs of the exchange to everyone unless told otherwise. Where its configuration says nothing, the defaults of Peerloom apply, which need an account. Check them under Settings, Traffic statistics.")
	}
	im.mrtg(set)
	if len(set) == 0 {
		return nil
	}
	return im.setting("traffic", set)
}

// sampling is the switch of the older system for everything made from sFlow.
const sampling = "GRAPHER_BACKEND_SFLOW_ENABLED"

// flowDays takes over what members exchanged with each other on each day. The
// older table holds bits, and a row for each side of a pair.
func (im *importer) flowDays() error {
	if im.flows == nil {
		return nil
	}
	members := map[int]map[int64]traffic.Subject{}
	for _, family := range []int{4, 6} {
		all, err := traffic.ResolveAll(im.ctx, im.tx, traffic.Member.InFamily(family))
		if err != nil {
			return err
		}
		members[family] = all
	}
	first, last := "", ""
	err := im.each("p2p_daily_stats", "traffic.db", func(r *row) error {
		r.raw("created_at", "updated_at") // when a job ran; the day says everything
		of, with := r.int("cust_id"), r.int("peer_id")
		day, _ := r.day("day").(string)
		at, err := time.Parse(time.DateOnly, day)
		switch {
		case err != nil:
			return r.skip("has no day")
		case !im.known("cust", of) || !im.known("cust", with):
			return r.skip("names a member that is gone")
		case of == with:
			return r.skip("is about the member itself")
		}
		for _, family := range []int{4, 6} {
			get := func(what string) int64 { return max(r.int(fmt.Sprintf("ipv%d_%s", family, what)), 0) / 8 }
			d := traffic.FlowDay{End: at.Unix() + 86400, Of: members[family][of], With: members[family][with], In: get("total_in"), Out: get("total_out"), MaxIn: get("max_in"), MaxOut: get("max_out")}
			if d.In+d.Out == 0 {
				continue
			}
			if err := im.flows.Add(im.ctx, d); err != nil {
				return err
			}
		}
		if first == "" || day < first {
			first = day
		}
		last = max(last, day)
		return nil
	})
	if err == nil && first != "" {
		im.rep.Notes = append(im.rep.Notes, fmt.Sprintf("The traffic between members came over for the days from %s to %s. A day of the older system began at midnight there, one of Peerloom begins at midnight UTC. The older pages showed totals eight times too high; Peerloom shows what was measured.", first, last))
	}
	return err
}
