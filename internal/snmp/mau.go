package snmp

import (
	"strconv"
	"strings"

	"github.com/gosnmp/gosnmp"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func clip(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if r := []rune(s); len(r) > 255 {
		return string(r[:255])
	}
	return s
}

// AdminStates and OperStates name the IF-MIB numbers kept in switch_ports.
var (
	AdminStates = []string{1: "up", "down", "testing"}
	OperStates  = []string{1: "up", "down", "testing", "unknown", "dormant", "notPresent", "lowerLayerDown"}
)

// RFC 4836 textual conventions.
var (
	mauStates = []string{1: "other", "unknown", "operational", "standby", "shutdown", "reset"}
	mauMedia  = []string{1: "other", "unknown", "available", "notAvailable", "remoteFault", "invalidSignal", "remoteJabber", "remoteLinkLoss",
		"remoteTest", "offline", "autoNegError", "pmdLinkFault"}
	mauJacks = []string{1: "other", "rj45", "rj45S", "db9", "bnc", "fAUI", "mAUI", "fiberSC", "fiberMIC", "fiberST", "telco", "mtrj", "hssdc", "fiberLC", "cx4"}
)

func named(names []string, v gosnmp.SnmpPDU) string {
	n, ok := number(v)
	if !ok {
		return ""
	}
	if n > 0 && n < int64(len(names)) {
		return names[n]
	}
	return itoa(n)
}

// mauTypes lists dot3MauType 1 to 78 from IANA-MAU-MIB.
var mauTypes = strings.Split("AUI,10BASE5,FOIRL,10BASE2,10BASE-T,10BASE-FP,10BASE-FB,10BASE-FL,10BROAD36,10BASE-T HD,10BASE-T FD,10BASE-FL HD,10BASE-FL FD,"+
	"100BASE-T4,100BASE-TX HD,100BASE-TX FD,100BASE-FX HD,100BASE-FX FD,100BASE-T2 HD,100BASE-T2 FD,"+
	"1000BASE-X HD,1000BASE-X FD,1000BASE-LX HD,1000BASE-LX FD,1000BASE-SX HD,1000BASE-SX FD,1000BASE-CX HD,1000BASE-CX FD,1000BASE-T HD,1000BASE-T FD,"+
	"10GBASE-X,10GBASE-LX4,10GBASE-R,10GBASE-ER,10GBASE-LR,10GBASE-SR,10GBASE-W,10GBASE-EW,10GBASE-LW,10GBASE-SW,10GBASE-CX4,2BASE-TL,10PASS-TS,"+
	"100BASE-BX10D,100BASE-BX10U,100BASE-LX10,1000BASE-BX10D,1000BASE-BX10U,1000BASE-LX10,1000BASE-PX10D,1000BASE-PX10U,1000BASE-PX20D,1000BASE-PX20U,"+
	"10GBASE-T,10GBASE-LRM,1000BASE-KX,10GBASE-KX4,10GBASE-KR,10/1GBASE-PRX-D1,10/1GBASE-PRX-D2,10/1GBASE-PRX-D3,10/1GBASE-PRX-U1,10/1GBASE-PRX-U2,10/1GBASE-PRX-U3,"+
	"10GBASE-PR-D1,10GBASE-PR-D2,10GBASE-PR-D3,10GBASE-PR-U1,10GBASE-PR-U3,40GBASE-KR4,40GBASE-CR4,40GBASE-SR4,40GBASE-FR,40GBASE-LR4,"+
	"100GBASE-CR10,100GBASE-SR10,100GBASE-LR4,100GBASE-ER4", ",")

// mauType names a media type. An unknown one keeps its number, so nothing is
// guessed; an empty result means the socket holds no module.
func mauType(oid string) string {
	if oid = strings.Trim(oid, "."); oid == "" || strings.Trim(oid, "0.") == "" {
		return ""
	}
	last, ours := strings.CutPrefix(oid, "1.3.6.1.2.1.26.4.")
	if n, err := strconv.Atoi(last); ours && err == nil {
		if n >= 1 && n <= len(mauTypes) {
			return mauTypes[n-1]
		}
		return "MAU type " + last
	}
	return oid
}
