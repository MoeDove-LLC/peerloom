package loa

import (
	"strings"
	"time"
)

// Languages a letter can be written in. Both prints English, then Chinese.
const (
	English = "en"
	Chinese = "zh"
	Both    = "both"
)

// Every fixed text of the letter, in English and Chinese.
var words = map[string][2]string{
	"title":     {"Letter of authority", "授权书"},
	"reference": {"Reference", "编号"},
	"issued":    {"Issued", "签发日期"},
	"expires":   {"Valid until", "有效期至"},
	"for":       {"Issued to", "授权对象"},
	"grant": {
		"{exchange} authorises {member}, and any contractor {member} appoints, to order one cross-connect to the position described here. The position is run by {exchange}.",
		"{exchange} 授权 {member} 及其委托的施工方，订购一条接到下列位置的跳线。该位置由 {exchange} 管理。",
	},
	"where":    {"Where the cable goes", "接入位置"},
	"facility": {"Facility", "机房"},
	"rack":     {"Rack", "机柜"},
	"panel":    {"Patch panel", "配线架"},
	"port":     {"Port", "端口"},
	"cable":    {"Cable and connector", "线缆与接头"},
	"before":   {"Before you plug in", "接线前请确认"},
	"stop": {
		"The position must be empty. If a cable is already there, or you see light on the port, stop and call us first.",
		"该位置应当为空。如果已经插有线缆，或者端口有光，请先停止操作并联系我们。",
	},
	"report": {
		"When the cable is in, send us your cross-connect number and the test results.",
		"接好之后，请把跳线编号和测试结果发给我们。",
	},
	// Without a number or an address to call, the one who passed the letter on
	// has to help. No name here: a long one would push the code to a second page.
	"stopAlone": {
		"The position must be empty. If a cable is already there, or you see light on the port, stop and ask whoever gave you this letter.",
		"该位置应当为空。如果已经插有线缆，或者端口有光，请先停止操作，并联系把授权书交给你的人。",
	},
	"reportAlone": {
		"When the cable is in, give them the cross-connect number and the test results.",
		"接好之后，请把跳线编号和测试结果告诉对方。",
	},
	"contact": {"Contact", "联系方式"},
	"terms":   {"Conditions", "使用条件"},
	"termsText": {
		"This letter covers the first installation of one cross-connect and ends on {expires}.\n{member} pays for the work, for the cross-connect and for its removal. {exchange} accepts no charges.\n{member} has the cross-connect removed before its service with {exchange} ends.",
		"本授权书仅用于首次安装一条跳线，有效期至 {expires}。\n安装、使用和拆除跳线的费用均由 {member} 承担，{exchange} 不承担任何费用。\n{member} 应在与 {exchange} 的服务终止之前拆除跳线。",
	},
	"verify": {"Check that this letter is still valid", "核验授权书是否有效"},
	"verifyText": {
		"Scan the code or open the address. Do not start work unless the page says the letter is valid.",
		"扫描二维码或打开下方网址。只有页面显示授权书有效时，才可以施工。",
	},
	"sample": {"SAMPLE, NOT VALID", "样张，无效"},
	"page":   {"Page", "页码"},
}

// before is what to do at the position, and whom to tell.
func (l Letter) before() []string {
	if l.Phone == "" && l.Email == "" {
		return append(l.long("stopAlone"), l.long("reportAlone")...)
	}
	return append(l.long("stop"), l.long("report")...)
}

// Date writes a day so that nobody can swap day and month.
func Date(t time.Time, language string) string {
	switch language {
	case English:
		return t.Format("2 January 2006")
	case Chinese:
		return t.Format("2006年1月2日")
	}
	return t.Format(time.DateOnly)
}

func (l Letter) fill(s string) string {
	return strings.NewReplacer("{exchange}", l.Exchange, "{member}", l.Member, "{reference}", l.Reference, "{expires}", Date(l.Expires, l.Language)).Replace(s)
}

// say returns a short text on one line, long returns one text per language.
func (l Letter) say(key string) string {
	if l.Language == Both {
		return words[key][0] + "  " + words[key][1]
	}
	return l.long(key)[0]
}

func (l Letter) long(key string) []string {
	en, zh := l.fill(words[key][0]), l.fill(words[key][1])
	switch l.Language {
	case Chinese:
		return []string{zh}
	case Both:
		return []string{en, zh}
	}
	return []string{en}
}
