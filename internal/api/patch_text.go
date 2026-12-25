package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"peerloom/internal/loa"
)

// Letters and mail are written on the server, in the language the exchange or
// the sender picked, so their words live here and not in the interface.
var patchWords = map[string][2]string{
	"duplex":      {"duplex position", "双工位"},
	"cable.utp":   {"copper twisted pair", "双绞线"},
	"cable.smf":   {"single-mode fibre", "单模光纤"},
	"cable.mmf":   {"multimode fibre", "多模光纤"},
	"cable.other": {"other cable", "其他线缆"}, "connector.rj45": {"RJ45", "RJ45"}, "connector.sc": {"SC", "SC"}, "connector.lc": {"LC", "LC"}, "connector.mu": {"MU", "MU"}, "connector.other": {"other connector", "其他接头"},
	"state.awaiting_xconnect": {"waiting for the cross-connect", "等待跳线接入"},
	"state.connected":         {"connected", "已连通"},
	"state.awaiting_cease":    {"waiting for removal", "等待拆除"},
	"at.top":                  {"counted from the top", "从上往下数"}, "at.bottom": {"counted from the bottom", "从下往上数"},
	"at.front": {"front of the rack", "机柜正面"}, "at.rear": {"rear of the rack", "机柜背面"},
}

func patchSay(language string) func(string) string {
	return func(key string) string {
		w := patchWords[key]
		switch {
		case language == loa.Chinese || w[0] == w[1]:
			return w[1]
		case language == loa.Both:
			return w[0] + " " + w[1]
		}
		return w[0]
	}
}

// patchWhere says where in the rack a panel is, as far as that is known.
func patchWhere(p PatchPort, language string) string {
	say := patchSay(language)
	unit, open, shut, join := "rack unit %d", " (", ")", ", "
	if language == loa.Chinese {
		unit, open, shut, join = "第 %d U", "（", "）", "，"
	}
	var parts []string
	if p.uPosition != nil {
		at := fmt.Sprintf(unit, *p.uPosition)
		if p.rackFrom != "" {
			at += open + say("at."+p.rackFrom) + shut
		}
		parts = append(parts, at)
	}
	if p.mounted != "" {
		parts = append(parts, say("at."+p.mounted))
	}
	return strings.Join(parts, join)
}

var patchMailKinds = []string{"connect", "cease", "info", "letter"}

// patchPlaces are the names a template can use. A line whose names are all
// empty is left out, so templates need no conditions.
var patchPlaces = []string{"billing_ref", "cable", "cease_requested_on", "circuit_ref", "connected_on", "connector", "description", "directions", "exchange", "facility", "files", "letter_expires", "location", "member", "notes", "panel", "port", "rack",
	"reference", "state", "support_email", "support_phone", "switch_port"}

var patchPlace = regexp.MustCompile(`\{([a-z_]+)\}`)

func patchUnknownPlace(text string) string {
	for _, m := range patchPlace.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(patchPlaces, m[1]) {
			return m[1]
		}
	}
	return ""
}

func patchFill(text string, values map[string]string) string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		named, filled := false, false
		line = patchPlace.ReplaceAllStringFunc(line, func(m string) string {
			v := values[m[1:len(m)-1]]
			named, filled = true, filled || v != ""
			return v
		})
		if named && !filled {
			continue
		}
		line = strings.TrimRight(line, " ")
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue // no double gaps where lines were left out
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func (a *API) patchValues(p PatchPort, set PatchSettings, language string, files []PatchFile) map[string]string {
	say := patchSay(language)
	date := func(d *string) string {
		if d == nil {
			return ""
		}
		t, err := time.Parse(time.DateOnly, *d)
		if err != nil {
			return *d
		}
		return loa.Date(t, language)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name)
	}
	v := map[string]string{
		"billing_ref": p.ColoBillingRef, "cable": say("cable." + p.Cable), "cease_requested_on": date(p.CeaseRequestedOn), "circuit_ref": p.ColoCircuitRef, "connected_on": date(p.ConnectedOn), "connector": say("connector." + p.Connector), "description": p.Description,
		"directions": strings.TrimSpace(p.directions), "exchange": set.Exchange, "facility": p.Facility, "files": strings.Join(names, ", "), "location": patchWhere(p, language), "member": p.fullName, "notes": strings.TrimSpace(p.Notes), "panel": patchPanelName(p), "port": patchPortName(p, say),
		"rack": patchRackName(p), "reference": p.Reference, "state": say("state." + p.State), "support_email": set.SupportEmail, "support_phone": set.SupportPhone,
	}
	if p.Letter != nil {
		v["letter_expires"] = date(&p.Letter.ExpiresOn)
	}
	if p.SwitchPortID != nil {
		v["switch_port"] = p.Switch + " " + p.SwitchPort
	}
	return v
}

const patchPositionEN = `Reference: {reference}
Facility: {facility}
Rack: {rack}
Patch panel: {panel}
Port: {port}
Cable: {cable}, {connector}
Facility cross-connect number: {circuit_ref}
`

const patchPositionZH = `编号：{reference}
机房：{facility}
机柜：{rack}
配线架：{panel}
端口：{port}
线缆：{cable}，{connector}
机房跳线编号：{circuit_ref}
`

const patchClosingEN = `
For facility staff, position in the rack: {location}
{directions}

{exchange}
{support_email}
{support_phone}`

const patchClosingZH = `
供机房人员参考，配线架位置：{location}
{directions}

{exchange}
{support_email}
{support_phone}`

// patchTemplates is the standard text of each kind of mail.
var patchTemplates = map[string]PatchTemplate{
	"connect.en": {"Order your cross-connect to {exchange}: {reference}", `Hello,

A port on our patch panel is ready for {member}. Please order a cross-connect from your equipment to this position:

` + patchPositionEN + `Our switch port: {switch_port}

Your facility will ask for the attached letter of authority. It is valid until {letter_expires}.

When the cable is in, reply with the facility's cross-connect number and the test results. We then bring up your port.
` + patchClosingEN},
	"connect.zh": {"请订购到 {exchange} 的跳线：{reference}", `你好：

我们已在配线架上为 {member} 准备好端口。请向机房订购一条跳线，从你们的设备接到以下位置：

` + patchPositionZH + `我们的交换机端口：{switch_port}

机房会要求提供附件中的授权书，有效期至 {letter_expires}。

跳线接好后，请回复机房的跳线编号和测试结果，我们随后开通端口。
` + patchClosingZH},
	"cease.en": {"Remove the cross-connect {reference} to {exchange}", `Hello,

The connection of {member} to {exchange} is ending. Please ask your facility to remove this cross-connect, and tell us when it is done:

` + patchPositionEN + `Facility billing number: {billing_ref}
Connected on: {connected_on}

The facility goes on charging you until the cross-connect has been removed.

Attached: {files}
Notes: {notes}
` + patchClosingEN},
	"cease.zh": {"请拆除到 {exchange} 的跳线：{reference}", `你好：

{member} 与 {exchange} 的连接即将终止。请通知机房拆除以下跳线，完成后告知我们：

` + patchPositionZH + `机房计费编号：{billing_ref}
连通日期：{connected_on}

在跳线拆除之前，机房会继续向你们收费。

附件：{files}
备注：{notes}
` + patchClosingZH},
	"info.en": {"Your cross-connect {reference} to {exchange}", `Hello,

Here are the details of the cross-connect of {member}:

` + patchPositionEN + `State: {state}
Connected on: {connected_on}
Removal requested on: {cease_requested_on}
Description: {description}

Attached: {files}
Notes: {notes}
` + patchClosingEN},
	"info.zh": {"到 {exchange} 的跳线信息：{reference}", `你好：

以下是 {member} 的跳线信息：

` + patchPositionZH + `状态：{state}
连通日期：{connected_on}
申请拆除日期：{cease_requested_on}
说明：{description}

附件：{files}
备注：{notes}
` + patchClosingZH},
	"letter.en": {"Letter of authority for {reference}", `Hello,

Attached is the letter of authority that lets {member} order this cross-connect. It is valid until {letter_expires}.

` + patchPositionEN + patchClosingEN},
	"letter.zh": {"{reference} 的授权书", `你好：

附件是授权书，{member} 可凭此订购以下跳线，有效期至 {letter_expires}。

` + patchPositionZH + patchClosingZH},
}
