package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
	"peerloom/internal/trafficimage"
)

// TrafficLinks serves /grapher/{type}, which other sites and dashboards embed.
// Addresses, parameters and the shape of the answers belong to them.
//
// Wrong values quietly become the usual ones there, as they always have; with
// strict=1 they are refused instead. A combination that cannot be measured is
// an error in JSON, never a redirect.
func (a *API) TrafficLinks(r chi.Router) { handle(r, "GET", "/grapher/{type}", a.trafficGrapher) }

// trafficGraphs are the graph types and the length of the number in their name.
var trafficGraphs = map[string]struct {
	kind traffic.Kind
	name string
}{
	"ixp": {traffic.Exchange, "ixp%03d"}, "infrastructure": {traffic.Infrastructure, "infrastructure%03d"}, "location": {traffic.Facility, "location%05d"},
	"vlan": {traffic.VLAN, "vlan%05d"}, "switch": {traffic.Switch, "switch%05d"}, "corebundle": {traffic.CoreA, "cb-aggregate-%05d"},
	"physicalinterface": {traffic.Link, "pi%05d"}, "virtualinterface": {traffic.MemberPort, "vi%05d"}, "customer": {traffic.Member, "aggregate-%05d"},
	"vlaninterface": {traffic.PortVLAN, "vli%05d"},
}

// This one comes from a file of the older system, which nothing here reads. It
// answers, so that a dashboard says why it is empty. For p2p and multip2p see
// flows_links.go, for latency latency_links.go.
var trafficElsewhere = []string{"trunk"}

var trafficGraphCategories = map[string]traffic.Category{"bits": traffic.Bits, "pkts": traffic.Packets, "errs": traffic.Errors, "discs": traffic.Discards, "bcasts": traffic.Broadcasts}

// The windows are a little longer than their names say, as they always were.
var trafficGraphPeriods = map[string]int64{"day": 119_988, "week": 719_712, "month": 2_879_712, "year": 31_622_400}

var trafficGraphTypes = map[string]string{"png": "image/png", "svg": "image/svg+xml", "json": "application/json", "log": "application/json", "csv": "text/csv; charset=utf-8"}

const trafficBackend = "snmp"

func trafficKeys[V any](m map[string]V) map[string]string {
	out := map[string]string{}
	for k := range m {
		out[k] = k
	}
	return out
}

func trafficUnsupported(text string) error {
	return &httpx.Error{Status: 501, Code: "not_supported", Message: text}
}

func (a *API) trafficGrapher(w http.ResponseWriter, r *http.Request) error {
	ctx, q, p := r.Context(), r.URL.Query(), platformUser(r)
	name := chi.URLParam(r, "type")
	graph, ok := trafficGraphs[name]
	pair := name == "p2p" || name == "multip2p"
	if !ok && !pair {
		if slices.Contains(trafficElsewhere, name) {
			return trafficUnsupported("This kind of graph is not collected here")
		}
		return httpx.NotFound("Graph")
	}
	if q.Get("type") == "rrd" { // a script would save a picture under that name
		return trafficUnsupported("There are no RRD files here. Ask for type=json, log or csv")
	}
	bad := check{}
	pick := trafficPick(q, bad)
	period, category := pick("period", "day", trafficKeys(trafficGraphPeriods)), pick("category", "bits", trafficKeys(trafficGraphCategories))
	usual := "all"
	if name == "p2p" || name == "vlaninterface" { // as it always was
		usual = "ipv4"
	}
	kind, protocol := pick("type", "png", trafficKeys(trafficGraphTypes)), pick("protocol", usual, map[string]string{"all": "all", "ipv4": "ipv4", "ipv6": "ipv6"})
	family := map[string]int{"ipv4": 4, "ipv6": 6}[protocol]
	sampled := pair || family != 0 || graph.kind == traffic.PortVLAN
	now := platformNow()
	window := traffic.Window{From: now.Unix() - trafficGraphPeriods[period], To: now.Unix()}
	points := int64(420)
	if v := q.Get("points"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 10 && n <= 5000 {
			points = n
		} else {
			bad["points"] = "range"
		}
	}
	free := q.Has("start") || q.Has("end")
	if free {
		if other, _, err := trafficWindow(r, now); err != nil {
			var e *httpx.Error
			if !errors.As(err, &e) {
				return err
			}
			for k, code := range e.Fields {
				bad[k] = code
			}
			free = false
		} else {
			window = trafficWhole(other, int(points), now)
		}
	}
	if !free {
		window.Step = traffic.StepFor(window.From, window.To, int(points), now)
	}
	if q.Get("strict") == "1" {
		if err := bad.err(); err != nil {
			return err
		}
	}
	id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
	named := id > 0 || graph.kind == traffic.Exchange // otherwise the answer depends on who asks
	side := ""
	switch graph.kind {
	case "": // two ends instead of one number
		id = 1
	case traffic.Exchange:
		id = 1
	case traffic.Member:
		if id < 1 {
			var err error
			if id, err = a.trafficOwnMember(ctx, p); err != nil {
				return err
			}
		}
	case traffic.CoreA:
		switch side = q.Get("side"); side {
		case "":
			side = "a"
		case "b":
			graph.kind = traffic.CoreB
		case "a":
		default:
			return httpx.NotFound("Side")
		}
	case traffic.MemberPort:
		// A port with a single link is that link.
		var links, link int64
		if err := a.DB.QueryRowContext(ctx, `SELECT count(*), coalesce(min(id),0) FROM port_links WHERE port_id = ?`, id).Scan(&links, &link); err != nil {
			return err
		}
		if links == 1 && !sampled {
			name, id, graph = "physicalinterface", link, trafficGraphs["physicalinterface"]
		}
	}
	if id < 1 {
		return httpx.NotFound("Record")
	}
	var target *trafficTarget
	var err error
	numbers := map[string]int64{"id": id}
	if pair {
		if target, numbers, err = a.flowsEnds(r, name, family); err == nil {
			target.flows.days, err = a.flowsStep(ctx, &window, int(points), false, now)
		}
	} else {
		target, err = a.trafficFind(ctx, p, graph.kind, id)
	}
	if errors.Is(err, identity.ErrSignedOut) {
		err = errTrafficHidden // these addresses never asked anybody to sign in
	}
	if err != nil {
		return err
	}
	c, backend := trafficGraphCategories[category], trafficBackend
	if sampled {
		if c != traffic.Bits && c != traffic.Packets {
			return trafficUnsupported("Samples tell bits and packets only")
		}
		if !pair {
			if !slices.Contains([]traffic.Kind{traffic.VLAN, traffic.Member, traffic.MemberPort, traffic.PortVLAN}, graph.kind) {
				return trafficUnsupported("IPv4 and IPv6 are told apart for VLANs, ports and members only")
			}
			if err := a.flowsNarrow(ctx, p, target, family, 0); err != nil {
				return err
			}
		}
		backend = flowsBackend
	} else if !slices.Contains(trafficCategories(p, graph.kind), c.String()) {
		return errTrafficHidden
	}

	if window, err = a.historyWindow(ctx, target, window, free, now); err != nil {
		return err
	}
	series, err := a.trafficRead(ctx, target, c)(window)
	if err != nil {
		return err
	}
	identifier := fmt.Sprintf(graph.name, id)
	switch name {
	case "p2p":
		identifier = fmt.Sprintf("p2p-svli%05d-dvli%05d", numbers["svli"], numbers["dvli"])
	case "multip2p":
		identifier = fmt.Sprintf("multip2p-scid%05d-dcid%05d", numbers["scid"], numbers["dcid"])
	}
	if side != "" {
		identifier += "-side" + side
	}
	var body bytes.Buffer
	switch kind {
	case "log":
		err = trafficLog(&body, series)
	case "csv":
		rows := make([][6]trafficNumber, 0, len(series))
		for _, p := range series {
			rows = append(rows, [6]trafficNumber{trafficNumber(p.Time), trafficNumber(p.In), trafficNumber(p.Out), trafficNumber(p.MaxIn), trafficNumber(p.MaxOut), trafficNumber(p.Whole)})
		}
		err = trafficCSV(&body, c, rows, target.ways())
	case "json":
		params := map[string]any{"type": kind, "category": category, "period": period, "protocol": protocol}
		link := url.Values{"period": {period}, "category": {category}, "protocol": {protocol}}
		for key, n := range numbers {
			params[key] = n
			link.Set(key, strconv.FormatInt(n, 10))
		}
		protocols, categories := map[string]string{"all": "all"}, trafficKeys(trafficGraphCategories)
		if sampled {
			protocols, categories = map[string]string{"all": "all", "ipv4": "ipv4", "ipv6": "ipv6"}, map[string]string{"bits": "bits", "pkts": "pkts"}
		}
		if side != "" {
			params["side"] = side
			link.Set("side", side)
		}
		if free {
			params["period_start"], params["period_end"] = window.From, window.To
			link.Set("start", strconv.FormatInt(window.From, 10))
			link.Set("end", strconv.FormatInt(window.To, 10))
		}
		base, urls := a.BaseURL+"/grapher/"+name, map[string]string{}
		for t := range trafficGraphTypes {
			link.Set("type", t)
			urls[t] = base + "?" + link.Encode()
		}
		err = json.NewEncoder(&body).Encode(map[string]any{
			"class": name, "identifier": identifier, "urls": urls, "base_url": base, "params": params, "statistics": trafficStatistics(series),
			"supports": map[string]any{"protocols": protocols, "categories": categories, "periods": trafficKeys(trafficGraphPeriods), "types": trafficKeys(trafficGraphTypes)},
			"backends": map[string]string{backend: backend}, "backend": backend,
		})
	default:
		var chart *trafficimage.Chart
		if chart, err = a.trafficPicture(ctx, target, c, series, window, q.Get("theme") == "dark", q.Get("lang") == "zh", now); err != nil {
			return err
		}
		chart.Dense = q.Get("scale") == "2"
		if kind == "svg" {
			err = chart.SVG(&body)
		} else {
			err = chart.PNG(&body)
		}
	}
	if err != nil {
		return err
	}
	// A proxy may keep what every visitor gets from the same address.
	open := false
	if pair {
		open, err = a.flowsOpen(ctx, nil)
		if err != nil {
			return err
		}
	} else {
		_, closed := a.trafficFind(ctx, nil, graph.kind, id)
		open = closed == nil && named && slices.Contains(trafficCategories(nil, graph.kind), c.String())
	}
	open = open && !(sampled && p.CanSee(target.Member)) // that may hold private VLANs
	return trafficGraphSend(w, kind, backend+"-"+category+"-"+period+"-"+protocol, open, now, body.Bytes())
}

// trafficGraphSend answers with a graph for other pages. A proxy may keep one that
// is open to every visitor.
func trafficGraphSend(w http.ResponseWriter, kind, name string, open bool, now time.Time, body []byte) error {
	h := w.Header()
	h.Set("Content-Type", trafficGraphTypes[kind])
	h.Set("Content-Disposition", fmt.Sprintf(`inline; filename="grapher-%s.%s"`, name, kind))
	h.Set("Expires", now.Add(5*time.Minute).Format(http.TimeFormat))
	h.Set("Cache-Control", map[bool]string{true: "public, max-age=300", false: "private, max-age=300"}[open])
	h.Set("Vary", "Cookie, Authorization, X-IXP-Manager-API-Key")
	if kind == "svg" {
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	}
	_, err := w.Write(body)
	return err
}

// trafficPick reads parameters that have a choice of values. bad notes the others,
// which count only when the caller is strict about them.
func trafficPick(q url.Values, bad check) func(key, usual string, allowed map[string]string) string {
	return func(key, usual string, allowed map[string]string) string {
		v := q.Get(key)
		if allowed[v] != "" {
			return v
		}
		if v != "" {
			bad[key] = "choice"
		}
		return usual
	}
}

// trafficOwnMember is whom a graph without a number is about: the reader's own
// member. Operators have to say, and associates have no ports.
func (a *API) trafficOwnMember(ctx context.Context, p *identity.Principal) (id int64, err error) {
	if p != nil && p.Role != identity.Operator {
		err = a.DB.QueryRowContext(ctx, `SELECT id FROM members WHERE id = ? AND kind <> 'associate'`, p.MemberID).Scan(&id)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return id, err
		}
	}
	return 0, httpx.NotFound("Member")
}

// trafficLog writes one row for each period: time, average in and out, highest
// in and out. Periods without values are left out, so readers see a gap.
func trafficLog(body *bytes.Buffer, series []traffic.Point) error {
	rows := make([][5]trafficNumber, 0, len(series))
	for _, p := range series {
		if !math.IsNaN(p.In) && !math.IsNaN(p.Out) {
			rows = append(rows, [5]trafficNumber{trafficNumber(p.Time), trafficNumber(p.In), trafficNumber(p.Out), trafficNumber(p.MaxIn), trafficNumber(p.MaxOut)})
		}
	}
	return json.NewEncoder(body).Encode(rows)
}

// trafficStatistics counts totals in the unit of the rates: bits for bits.
func trafficStatistics(series []traffic.Point) map[string]any {
	st, at := traffic.Summarise(series), func(t int64) any {
		if t == 0 {
			return nil
		}
		return t
	}
	if st == nil {
		st = &traffic.Stats{}
	}
	known := func(v float64) trafficNumber {
		if math.IsNaN(v) {
			return 0
		}
		return trafficNumber(v)
	}
	return map[string]any{
		"totalin": known(math.Floor(st.TotalIn)), "totalout": known(math.Floor(st.TotalOut)), "curin": known(st.CurrentIn), "curout": known(st.CurrentOut),
		"averagein": known(st.AverageIn), "averageout": known(st.AverageOut), "maxin": known(st.MaxIn), "maxout": known(st.MaxOut), "maxinat": at(st.MaxInAt), "maxoutat": at(st.MaxOutAt),
	}
}

// The words of a picture. It stands in other people's pages, which cannot
// translate it, so ?lang= says which ones to use.
type trafficWords struct {
	in, out, empty string
	columns        [4]string
	category       map[traffic.Category]string
	subtitle       string // what, from, to, step
	step           map[int64]string
	received, sent string // from and to a partner
	estimate       string
	apart          string // between two things in a line
}

var trafficEnglish = trafficWords{
	in: "In (towards the exchange)", out: "Out (towards the port)", empty: "No values yet", columns: [4]string{"Highest", "Average", "95th percentile", "Latest"},
	category: map[traffic.Category]string{traffic.Bits: "Traffic", traffic.Packets: "Packets", traffic.Broadcasts: "Broadcasts", traffic.Errors: "Errors", traffic.Discards: "Discards"},
	subtitle: "%s, %s to %s UTC, average of %s", step: map[int64]string{300: "5 minutes", 1800: "30 minutes", 7200: "2 hours", 86400: "a day"},
	received: "Received from %s", sent: "Sent to %s", estimate: "estimated from samples", apart: ", ",
}

var trafficChinese = trafficWords{
	in: "流入（到交换中心）", out: "流出（到端口）", empty: "暂无数据", columns: [4]string{"峰值", "平均", "第 95 百分位", "最新"},
	category: map[traffic.Category]string{traffic.Bits: "流量", traffic.Packets: "数据包", traffic.Broadcasts: "广播包", traffic.Errors: "错误帧", traffic.Discards: "丢弃帧"},
	subtitle: "%s，%s 至 %s（UTC），每点为 %s平均值", step: map[int64]string{300: "5 分钟", 1800: "30 分钟", 7200: "2 小时", 86400: "1 天"},
	received: "接收自 %s", sent: "发送至 %s", estimate: "由采样估算", apart: "，",
}

func (a *API) trafficPicture(ctx context.Context, t *trafficTarget, c traffic.Category, series []traffic.Point, w traffic.Window, dark, chinese bool, now time.Time) (*trafficimage.Chart, error) {
	who, err := settings.ReadExchange(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	in, out, _, err := traffic.Percentile(a.trafficRead(ctx, t, c), t.fine(), w, series, 95, now)
	if err != nil {
		return nil, err
	}
	words := trafficEnglish
	if chinese {
		words = trafficChinese
	}
	chart := &trafficimage.Chart{
		Title: who.SiteName, In: words.in, Out: words.out, Columns: words.columns, Empty: words.empty,
		From: w.From, To: w.To, Step: w.Step, Points: series, Percentile: [2]float64{in, out}, Unit: "/s", Dark: dark,
	}
	if t.Name != "" {
		chart.Title = t.Name + " · " + who.SiteName
	}
	if c == traffic.Bits {
		chart.Unit = "bit/s"
	}
	what := words.category[c]
	if t.flows != nil {
		if t.flows.view != nil {
			chart.Title = t.Detail + " – " + chart.Title
			chart.In, chart.Out = fmt.Sprintf(words.received, t.Name), fmt.Sprintf(words.sent, t.Name)
		}
		if t.flows.family != 0 {
			what += fmt.Sprintf(" IPv%d", t.flows.family)
		}
		what += words.apart + words.estimate
	}
	const layout = "2006-01-02 15:04"
	chart.Subtitle = fmt.Sprintf(words.subtitle, what, time.Unix(w.From, 0).UTC().Format(layout), time.Unix(w.To, 0).UTC().Format(layout), words.step[w.Step])
	return chart, nil
}
