package routerconf

import (
	"fmt"
	"strings"
)

func (g *gen) server(sessions []Session) {
	g.line(`
filter to_master {
  if bgp_large_community ~ [(LOCAL_AS, 1101, *)] then reject;
  accept;
}
`)
	g.memberRules(sessions)
	g.mayAnnounce()
	for _, s := range sessions {
		if s.ASN != g.r.ASN {
			g.client(s)
		}
	}
}

func condition(peer string, r Rule) string {
	var c []string
	if r.Peer != 0 {
		c = append(c, fmt.Sprintf("%s = %d", peer, r.Peer))
	}
	if r.Prefix.IsValid() {
		c = append(c, "net = "+r.Prefix.String())
	}
	if len(c) == 0 {
		return "true"
	}
	return strings.Join(c, " && ")
}

// memberRules evaluates each member's advertise rules where the receiving peer
// is known ("peer" itself is a reserved word in BIRD 3). That keeps "first match wins" exact, which communities cannot.
func (g *gen) memberRules(sessions []Session) {
	g.line("function member_allows(int to_as) -> bool {")
	done := map[uint32]bool{}
	for _, s := range sessions {
		if len(s.Advertise) == 0 || done[s.ASN] {
			continue
		}
		done[s.ASN] = true
		g.line("  if bgp_path.first = %d then {", s.ASN)
		for _, r := range s.Advertise {
			body := "return true;"
			switch r.Action {
			case Deny:
				body = "return false;"
			case Prepend:
				body = strings.Repeat(fmt.Sprintf("bgp_path.prepend(%d); ", s.ASN), r.Times) + "return true;"
			}
			g.line("    if %s then { %s }", condition("to_as", r), body)
		}
		g.line("  }")
	}
	g.line("  return true;\n}\n")
}

// mayAnnounce decides whether one peer gets a route, from the communities the
// announcing member attached. Specific requests beat general ones.
func (g *gen) mayAnnounce() {
	g.line("function may_announce(int to_as) -> bool {\n  if source != RTS_BGP then return false;\n  if !member_allows(to_as) then return false;")
	if g.r.LargeCommunities {
		word := "if"
		for _, target := range []string{"to_as", "0"} {
			for n := 3; n >= 1; n-- {
				g.line("  %s (LOCAL_AS, %d, %s) ~ bgp_large_community then { %s}", word, 100+n, target, strings.Repeat("bgp_path.prepend(bgp_path.first); ", n))
				word = "else if"
			}
		}
		g.line(`  if (LOCAL_AS, 0, to_as) ~ bgp_large_community then return false;
  if (LOCAL_AS, 1, to_as) ~ bgp_large_community then return true;
  if (LOCAL_AS, 0, 0) ~ bgp_large_community then return false;
  if (LOCAL_AS, 1, 0) ~ bgp_large_community then return true;`)
	}
	if g.r.ASN <= 65535 {
		wide := "true"
		if g.p.StrictNobody {
			wide = "!((0, LOCAL_AS) ~ bgp_community)"
		}
		g.line(`  # Standard communities cannot name a 32-bit peer.
  if to_as > 65535 then return %s;
  if (0, to_as) ~ bgp_community then return false;
  if (LOCAL_AS, to_as) ~ bgp_community then return true;
  if (0, LOCAL_AS) ~ bgp_community then return false;`, wide)
	}
	g.line("  return true;\n}")
}

// receiveThen writes the member's rules so that the first match still wins, but
// what a rule lets through goes on to the lines of the exchange.
func (g *gen) receiveThen(rules []Rule, own string) {
	word := "if"
	for _, r := range rules {
		body := ""
		switch r.Action {
		case Deny:
			body = "reject; "
		case Prepend:
			body = strings.Repeat("bgp_path.prepend(bgp_path.first); ", r.Times)
		}
		g.line("  %s %s then { %s}", word, condition("bgp_path.first", r), body)
		word = "else if"
	}
	g.WriteString(own)
}

func (g *gen) client(s Session) {
	t := s.tag()
	g.line("\n# AS%d %s", s.ASN, clean(s.Name))
	hasPrefixes := false
	if s.IRR {
		hasPrefixes = g.sets(s)
	}
	stop := func(cond, why string) { g.line("  if %s then { bgp_large_community.add(%s); accept; }", cond, why) }
	note := func(what string) { g.line("  bgp_large_community.add(%s);", what) }

	// A rejected route is kept in the member's own table with its reason, so
	// the member can see it. to_master stops it going any further.
	g.line("filter in_%s {\n  # Only this router may set these; drop anything the member sent.\n  bgp_large_community.delete([(LOCAL_AS, 1000, *), (LOCAL_AS, 1001, *), (LOCAL_AS, 1101, *)]);", t)
	g.WriteString(g.own(ImportFirst, &s))
	last := g.own(ImportLast, &s)
	g.line("  if (65535, 0) ~ bgp_community then bgp_local_pref = 0;")
	if c := g.tooLong(); c != "" {
		stop(c, "BAD_TOO_LONG")
	}
	stop("net ~ MARTIANS", "BAD_MARTIAN")
	stop("bgp_path.len < 1", "BAD_PATH_EMPTY")
	stop(fmt.Sprintf("bgp_path.first != %d", s.ASN), "BAD_FIRST_AS")
	if own := g.siblings(s); own != "" {
		g.line("  if bgp_next_hop != %s then {\n    if bgp_next_hop ~ [%s] then bgp_large_community.add(SIBLING_NEXT_HOP);\n    else { bgp_large_community.add(BAD_NEXT_HOP); accept; }\n  }", s.Address, own)
	} else {
		stop(fmt.Sprintf("bgp_next_hop != %s", s.Address), "BAD_NEXT_HOP")
	}
	if tr := g.transit(s); tr != "" {
		stop("bgp_path ~ ["+tr+"]", "BAD_TRANSIT")
	}
	stop("bgp_path.len > 64", "BAD_PATH_LONG")
	if s.IRR {
		stop(fmt.Sprintf("!(bgp_path.last_nonaggregated ~ ORIGINS_%s)", t), "BAD_IRR_ORIGIN")
	}
	if g.r.RPKI && last != "" {
		// Own lines after the checks are for routes with a valid ROA as well.
		g.line(`  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_INVALID then { bgp_large_community.add(BAD_RPKI); accept; }
  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_VALID then bgp_large_community.add(RPKI_VALID);
  else {`)
		note("RPKI_UNKNOWN")
	} else if g.r.RPKI {
		// Written with if: BIRD 3 refuses a verdict after a statement in a case arm.
		g.line(`  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_INVALID then { bgp_large_community.add(BAD_RPKI); accept; }
  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_VALID then { bgp_large_community.add(RPKI_VALID); accept; }`)
		note("RPKI_UNKNOWN")
	} else {
		note("RPKI_UNCHECKED")
	}
	mode := "IRR_STRICT"
	if s.MoreSpecifics {
		mode = "IRR_LOOSE"
	}
	switch {
	case !s.IRR:
		note("IRR_UNCHECKED")
	case !hasPrefixes:
		note("BAD_IRR_PREFIX")
		note("IRR_EMPTY")
	default:
		g.line("  if net ~ PREFIXES_%s then bgp_large_community.add(IRR_VALID);\n  else { bgp_large_community.add(BAD_IRR_PREFIX); bgp_large_community.add(%s); }", t, mode)
	}
	if last != "" {
		if g.r.RPKI {
			g.line("  }")
		}
		g.line("  if bgp_large_community ~ [(LOCAL_AS, 1101, *)] then accept;\n%s", strings.TrimSuffix(last, "\n"))
	}
	g.line("  accept;\n}")

	g.line("filter out_%s {\n  bgp_large_community.delete([(LOCAL_AS, *, *)]);", t)
	if g.r.ASN <= 65535 {
		g.line("  bgp_community.delete([(LOCAL_AS, *), (0, *)]);")
	}
	own := g.own(Export, &s)
	if own != "" {
		g.receiveThen(s.Receive, own)
		s.Receive = nil
	}
	for _, r := range s.Receive {
		body := "accept;"
		switch r.Action {
		case Deny:
			body = "reject;"
		case Prepend:
			body = strings.Repeat("bgp_path.prepend(bgp_path.first); ", r.Times) + "accept;"
		}
		g.line("  if %s then { %s }", condition("bgp_path.first", r), body)
	}
	g.line("  accept;\n}")

	g.line("ipv%[1]d table t_%[2]s;\nprotocol pipe pp_%[2]s {\n  table master%[1]d;\n  peer table t_%[2]s;\n  import filter to_master;\n  export where may_announce(%[3]d);\n}", g.r.Family, t, s.ASN)
	g.line("protocol bgp pb_%s {\n  description \"AS%d - %s\";\n  local LOCAL_IP as LOCAL_AS;\n  neighbor %s as %d;\n  strict bind yes;\n  rs client;\n  connect delay time 30;", t, s.ASN, clean(s.Name), s.Address, s.ASN)
	if g.r.PassWellKnown {
		g.line("  interpret communities off;")
	}
	g.auth(s)
	g.line("  ipv%d {\n    table t_%[2]s;\n%[4]s    import limit %[3]d action restart;\n    import filter in_%[2]s;\n    export filter out_%[2]s;\n  };\n}", g.r.Family, t, s.MaxPrefixes, g.received())
}
