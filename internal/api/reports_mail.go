package api

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/settings"
	"peerloom/internal/trafficimage"
)

// The mail about each report, in the language of the exchange. No pictures:
// most mail programs block them, and the links lead to charts.
var reportTexts = map[string]map[string]string{
	"report-full": {
		"en": `Full ports: {{.Found}}
Used to {{.Percent}}% or more in the last {{.Span}}, at the busiest five minutes:
{{range .Items}}
{{.Name}}, {{.Place}}
  {{.Use}} of {{.Capacity}}, highest {{.Rate}} {{if .In}}in{{else}}out{{end}}
{{if .Alone}}  {{.Alone}} alone: {{.AloneUse}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
And {{.More}} more.
{{end}}
The same list as it is now: {{.Page}}
There you also choose when this mail comes and what it lists.`,
		"zh": `端口将满：{{.Found}} 个
最近 {{.Span}}内，以下端口在最繁忙的五分钟里利用率达到 {{.Percent}}% 或以上：
{{range .Items}}
{{.Name}}，{{.Place}}
  容量 {{.Capacity}}，已用 {{.Use}}，{{if .In}}流入{{else}}流出{{end}}峰值 {{.Rate}}
{{if .Alone}}  其中 {{.Alone}} 单独达到 {{.AloneUse}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
另有 {{.More}} 个。
{{end}}
查看当前结果：{{.Page}}
也可以在那里设置发送时间和列出条件。`,
	},
	"report-errors": {
		"en": `Ports with errors or discards: {{.Found}}
Counted in the last {{.Span}}, most first:
{{range .Items}}
{{.Name}}, {{.Place}}
{{if .Errors}}  errors: {{.ErrorsIn}} in, {{.ErrorsOut}} out
{{end}}{{if .Discards}}  discards: {{.DiscardsIn}} in, {{.DiscardsOut}} out
{{end}}{{if .Before}}  in the {{$.Span}} before: {{.Before}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
And {{.More}} more.
{{end}}
The same list as it is now: {{.Page}}
There you also choose when this mail comes and what it lists.`,
		"zh": `出现错误帧或丢弃帧的端口：{{.Found}} 个
最近 {{.Span}}内的计数，从多到少：
{{range .Items}}
{{.Name}}，{{.Place}}
{{if .Errors}}  错误帧：流入 {{.ErrorsIn}}，流出 {{.ErrorsOut}}
{{end}}{{if .Discards}}  丢弃帧：流入 {{.DiscardsIn}}，流出 {{.DiscardsOut}}
{{end}}{{if .Before}}  此前 {{$.Span}}：{{.Before}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
另有 {{.More}} 个。
{{end}}
查看当前结果：{{.Page}}
也可以在那里设置发送时间和列出条件。`,
	},
	"report-changes": {
		"en": `Unusual changes in traffic: {{.Found}}
{{if .First}}The average from {{.First}} to {{.Day}} (UTC) is not what these members had in the weeks before:{{else}}The average of {{.Day}} (UTC) is not what these members had on the same weekday before:{{end}}
{{range .Items}}
{{.Name}}
{{range .Ways}}  {{if .In}}in{{else}}out{{end}}: {{.Now}}, usually {{.Usual}}{{if .Change}} ({{.Change}}){{end}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
And {{.More}} more.
{{end}}
The same list as it is now: {{.Page}}
There you also choose when this mail comes and what it lists.`,
		"zh": `流量异常变化：{{.Found}} 个会员
{{if .First}}{{.First}} 至 {{.Day}}（UTC），以下会员的平均流量与此前几周明显不同：{{else}}{{.Day}}（UTC），以下会员的平均流量与此前同一星期几明显不同：{{end}}
{{range .Items}}
{{.Name}}
{{range .Ways}}  {{if .In}}流入{{else}}流出{{end}}：{{.Now}}，通常 {{.Usual}}{{if .Change}}（{{.Change}}）{{end}}
{{end}}  {{.Link}}
{{end}}{{if .More}}
另有 {{.More}} 个。
{{end}}
查看当前结果：{{.Page}}
也可以在那里设置发送时间和列出条件。`,
	},
}

func reportRate(n trafficNumber) string {
	return trafficimage.Format(float64(n), float64(n), "bit/s")
}

func reportShare(percent trafficNumber) string {
	return strconv.FormatFloat(float64(percent), 'f', -1, 64) + "%"
}

// reportWhole writes a count with commas.
func reportWhole(n trafficNumber) string {
	if math.IsNaN(float64(n)) {
		return "–"
	}
	s := strconv.FormatInt(int64(n), 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// reportLetter is the mail about a report, still without an address.
func (a *API) reportLetter(ctx context.Context, q settings.Queryer, name string, p reportPlan, res *ReportResult) (peopleLetter, error) {
	x, err := settings.ReadExchange(ctx, q)
	if err != nil {
		return peopleLetter{}, err
	}
	zh := postLang(x.Language) == "zh"
	weekly := p.span() > trafficPeriods["day"]
	span := map[bool]string{false: "24 hours", true: "24 小时"}[zh]
	if weekly {
		span = map[bool]string{false: "7 days", true: "7 天"}[zh]
	}
	data := map[string]any{"Found": res.Found, "More": max(0, res.Found-reportEntries), "Span": span, "Percent": p.Percent, "Page": a.BaseURL + "/traffic/reports?report=" + name}
	var items []map[string]any
	switch list := res.Items.(type) {
	case []TrafficUse:
		for _, v := range list[:min(len(list), reportEntries)] {
			place := strings.Join(v.Links[:min(len(v.Links), 3)], ", ")
			if len(v.Links) > 3 {
				place += " …"
			}
			e := map[string]any{"Name": postLine(v.Name), "Place": postLine(place), "Use": reportShare(v.Percent), "Capacity": reportRate(v.Capacity), "Rate": reportRate(max(v.Peak.In, v.Peak.Out)), "In": v.Peak.In >= v.Peak.Out, "Alone": "", "Link": a.BaseURL + reportLink(v.Kind, v.ID, v.Side, weekly, "")}
			if v.Busiest != "" && v.BusiestUse > v.Percent {
				e["Alone"], e["AloneUse"] = postLine(v.Busiest), reportShare(v.BusiestUse)
			}
			items = append(items, e)
		}
	case []ReportCount:
		for _, v := range list[:min(len(list), reportEntries)] {
			before := ""
			if !math.IsNaN(float64(v.Before)) {
				before = reportWhole(v.Before)
			}
			shown := func(p TrafficPair) bool { return trafficKnown(p.In)+trafficKnown(p.Out) > 0 }
			category := "errors"
			if !shown(v.Errors) {
				category = "discards"
			}
			items = append(items, map[string]any{"Name": postLine(v.Name), "Place": postLine(v.Port), "Errors": shown(v.Errors), "ErrorsIn": reportWhole(v.Errors.In), "ErrorsOut": reportWhole(v.Errors.Out),
				"Discards": shown(v.Discards), "DiscardsIn": reportWhole(v.Discards.In), "DiscardsOut": reportWhole(v.Discards.Out), "Before": before, "Link": a.BaseURL + reportLink(v.Kind, v.ID, v.Side, weekly, category)})
		}
	case []ReportChange:
		day := func(t int64) string { return time.Unix(t, 0).UTC().Format(time.DateOnly) }
		if data["Day"], data["First"] = day(res.Until-86400), ""; weekly {
			data["First"] = day(res.From)
		}
		for _, v := range list[:min(len(list), reportEntries)] {
			var ways []map[string]any
			for i, s := range []ReportShift{v.In, v.Out} {
				if !s.Unusual {
					continue
				}
				change := ""
				if by := float64(s.Change); !math.IsNaN(by) {
					change = strconv.FormatFloat(math.Round(100*by), 'f', 0, 64) + "%"
					if by > 0 {
						change = "+" + change
					}
				}
				ways = append(ways, map[string]any{"In": i == 0, "Now": reportRate(s.Now), "Usual": reportRate(s.Usual), "Change": change})
			}
			name := postLine(v.Name)
			if v.ASN > 0 {
				name += " (AS" + strconv.FormatInt(v.ASN, 10) + ")"
			}
			items = append(items, map[string]any{"Name": name, "Ways": ways, "Link": a.BaseURL + "/members/" + postID(v.MemberID) + "/traffic?period=" + map[bool]string{false: "month", true: "year"}[weekly]})
		}
	}
	data["Items"] = items
	return peopleLetter{Language: x.Language, Kind: "report-" + name, Life: 24 * time.Hour, Data: data}, nil
}
