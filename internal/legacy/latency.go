package legacy

import (
	"net/url"
	"slices"
	"strings"
)

const (
	latencyAccess = "GRAPHER_ACCESS_LATENCY"
	graphBackends = "GRAPHER_BACKENDS"
	smokepingOn   = "GRAPHER_BACKEND_SMOKEPING_ENABLED"
	smokepingURL  = "GRAPHER_BACKEND_SMOKEPING_URL"
)

var latencyKeys = []string{latencyAccess, graphBackends, smokepingOn, smokepingURL}

// latencySettings carries over who may see the latency of members, and where the
// Smokeping is that the older system got its pictures from.
func (im *importer) latencySettings() error {
	set := map[string]string{}
	if v, ok := im.env[latencyAccess]; ok {
		if set["latency"] = map[string]string{"0": "public", "1": "viewer", "2": "manager"}[v]; set["latency"] == "" {
			set["latency"] = "own"
		}
	}
	// Two settings had to agree there. The first decided about the pictures, the
	// second about the links to them.
	if slices.Contains(im.list(graphBackends), "smokeping") || !off(im.env[smokepingOn]) {
		at := strings.TrimRight(im.env[smokepingURL], "/")
		if u, err := url.Parse(at); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(at) > 255 || u.Hostname() == "example.com" || strings.HasSuffix(u.Hostname(), ".example.com") {
			im.todo("The older system showed latency from a Smokeping, but its settings name no address that can be used. Enter one under Settings, Traffic statistics, or let Peerloom measure latency itself: docs/latency.md says how.")
		} else {
			set["smokepingUrl"] = at
			im.todo("Pictures of latency come from your Smokeping as before. If a VLAN had an address of its own in config/grapher_smokeping_overrides.php, enter it in the form of that VLAN. Peerloom can also measure latency itself: docs/latency.md says how.")
		}
	}
	if len(set) == 0 {
		return nil
	}
	return im.setting("traffic", set)
}
