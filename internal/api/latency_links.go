package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
	"peerloom/internal/trafficimage"
)

// LatencyLinks serves what others have linked to: the graph beside those of
// TrafficLinks, with the same manners, and the page of the older system.
func (a *API) LatencyLinks(r chi.Router) {
	handle(r, "GET", "/grapher/latency", a.latencyGraph)
	handle(r, "GET", "/statistics/latency/{id}/{protocol}", a.latencyOldPage)
}

// latencyPeriods are those of Smokeping, in seconds.
var latencyPeriods = map[string]int64{"3hours": 3 * 3600, "30hours": 30 * 3600, "10days": 10 * 86400, "1year": 365 * 86400}

const latencyBackend = "ping" // what is measured here; the other one is smokeping

func (a *API) latencyGraph(w http.ResponseWriter, r *http.Request) error {
	ctx, q, p, now := r.Context(), r.URL.Query(), platformUser(r), platformNow()
	bad := check{}
	pick := trafficPick(q, bad)
	if q.Get("type") == "rrd" { // a script would save a picture under that name
		return trafficUnsupported("There are no RRD files here. Ask for type=json, log or csv")
	}
	period, protocol := pick("period", "3hours", trafficKeys(latencyPeriods)), pick("protocol", "ipv4", map[string]string{"ipv4": "ipv4", "ipv6": "ipv6"})
	kind, category := pick("type", "png", trafficKeys(trafficGraphTypes)), pick("category", "bits", trafficKeys(trafficGraphCategories)) // the category means nothing
	if q.Get("strict") == "1" {
		if err := bad.err(); err != nil {
			return err
		}
	}
	id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
	x, set, err := a.latencyFind(ctx, p, id, map[string]int{"ipv4": 4, "ipv6": 6}[protocol])
	if errors.Is(err, identity.ErrSignedOut) {
		err = errTrafficHidden // these addresses never asked anybody to sign in
	}
	if err != nil {
		return err
	}
	window := traffic.Window{From: now.Unix() - latencyPeriods[period], To: now.Unix()}
	window.Step = traffic.StepFor(window.From, window.To, 420, now)
	list, err := a.Traffic.ReadLatency(ctx, x.series(), window)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	backend := latencyBackend
	if len(list) == 0 && x.Picture {
		backend = "smokeping"
	}
	switch {
	case backend == "smokeping" && kind != "png":
		return trafficUnsupported("Smokeping gives pictures only. Ask for type=png")
	case backend == "smokeping":
		var png []byte
		png, err = a.latencyDrawn(ctx, x, period)
		body.Write(png)
	case kind == "csv":
		err = latencyCSV(&body, list)
	case kind == "log":
		err = json.NewEncoder(&body).Encode(latencyPoints(list))
	case kind == "json":
		link := url.Values{"period": {period}, "category": {category}, "protocol": {protocol}, "id": {strconv.FormatInt(id, 10)}}
		base, urls := a.BaseURL+"/grapher/latency", map[string]string{}
		for t := range trafficGraphTypes {
			link.Set("type", t)
			urls[t] = base + "?" + link.Encode()
		}
		err = json.NewEncoder(&body).Encode(map[string]any{
			"class": "latency", "identifier": fmt.Sprintf("latency-vli%d-%s", id, protocol), "urls": urls, "base_url": base,
			"params": map[string]any{"type": kind, "category": category, "period": period, "protocol": protocol, "id": id}, "statistics": latencyStats(list, window),
			"supports": map[string]any{"protocols": map[string]string{"ipv4": "ipv4", "ipv6": "ipv6"}, "categories": trafficKeys(trafficGraphCategories), "periods": trafficKeys(latencyPeriods), "types": trafficKeys(trafficGraphTypes)},
			"backends": map[string]string{backend: backend}, "backend": backend,
		})
	default:
		var who settings.Exchange
		if who, err = settings.ReadExchange(ctx, a.DB); err != nil {
			return err
		}
		chart := latencyChart(x, who.SiteName, list, window, q.Get("lang") == "zh")
		chart.Dark, chart.Dense = q.Get("theme") == "dark", q.Get("scale") == "2"
		if kind == "svg" {
			err = chart.SVG(&body)
		} else {
			err = chart.PNG(&body)
		}
	}
	if err != nil {
		return err
	}
	return trafficGraphSend(w, kind, backend+"-"+category+"-"+period+"-"+protocol, set.open(nil) && !x.private, now, body.Bytes())
}

func latencyChart(x *LatencyAddress, site string, list []traffic.Answers, w traffic.Window, chinese bool) *trafficimage.Latency {
	const layout = "2006-01-02 15:04"
	from, to := time.Unix(w.From, 0).UTC().Format(layout), time.Unix(w.To, 0).UTC().Format(layout)
	c := &trafficimage.Latency{
		Title: x.Address + " · " + x.VLAN + " · " + site, Subtitle: fmt.Sprintf("Answers to ping from the peering LAN, %s to %s UTC, a value for %s", from, to, trafficEnglish.step[w.Step]),
		Columns: [4]string{"Fastest", "Median", "Slowest", "Lost"}, Median: "Median", Band: "Fastest to slowest answer", Lost: "Requests without an answer", Empty: "No values yet",
		From: w.From, To: w.To, Step: w.Step, Points: list,
	}
	if chinese {
		c.Subtitle = fmt.Sprintf("对等局域网内的 ping 响应，%s 至 %s（UTC），每 %s一个值", from, to, trafficChinese.step[w.Step])
		c.Columns, c.Median, c.Band, c.Lost, c.Empty = [4]string{"最快", "中位数", "最慢", "丢包"}, "中位数", "最快至最慢的响应", "没有响应的请求", "暂无数据"
	}
	return c
}

// latencyOldPage leads to the port, or to where the traffic of another member is
// shown. Whoever may see neither gets to the list of the own ports, after
// signing in, and does not learn which numbers are in use.
func (a *API) latencyOldPage(w http.ResponseWriter, r *http.Request) error {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	family := 4
	if p := chi.URLParam(r, "protocol"); p == "ipv6" || p == "6" {
		family = 6
	}
	to := "/ports"
	for _, f := range []int{family, 10 - family} { // the port is the same when only the other one is in use
		x, _, err := a.latencyFind(r.Context(), platformUser(r), id, f)
		var refused *httpx.Error
		if errors.As(err, &refused) || errors.Is(err, identity.ErrSignedOut) {
			continue
		}
		if err != nil {
			return err
		}
		if to = fmt.Sprintf("/ports/%d#latency", x.PortID); !platformUser(r).CanSee(x.MemberID) {
			to = fmt.Sprintf("/traffic/members/%d?of=port-%d#latency", x.MemberID, x.PortID)
		}
		break
	}
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}
