package routerconf

import "fmt"

// collector keeps every route and records everything that is wrong with it, so
// one route may carry several reasons. Nothing is ever announced.
func (g *gen) collector(sessions []Session) {
	for _, s := range sessions {
		if s.ASN == g.r.ASN {
			continue
		}
		t := s.tag()
		g.line("\n# AS%d %s", s.ASN, clean(s.Name))
		irr := s.RSClient && s.IRR && !s.IsServer
		hasPrefixes := false
		if irr {
			hasPrefixes = g.sets(s)
		}
		add := func(cond, what string) { g.line("  if %s then bgp_large_community.add(%s);", cond, what) }
		g.line("filter in_%s {\n  bgp_large_community.delete([(LOCAL_AS, 1000, *), (LOCAL_AS, 1001, *), (LOCAL_AS, 1101, *)]);", t)
		if s.IsServer {
			g.line("  bgp_large_community.add(FROM_SERVER);\n  accept;\n}")
		} else {
			g.WriteString(g.own(ImportFirst, &s))
			if c := g.tooLong(); c != "" {
				add(c, "BAD_TOO_LONG")
			}
			add("net ~ MARTIANS", "BAD_MARTIAN")
			g.line("  if bgp_path.len < 1 then { bgp_large_community.add(BAD_PATH_EMPTY); accept; }")
			add(fmt.Sprintf("bgp_path.first != %d", s.ASN), "BAD_FIRST_AS")
			if own := g.siblings(s); own != "" {
				g.line("  if bgp_next_hop != %s then {\n    if bgp_next_hop ~ [%s] then bgp_large_community.add(SIBLING_NEXT_HOP);\n    else bgp_large_community.add(BAD_NEXT_HOP);\n  }", s.Address, own)
			} else {
				add(fmt.Sprintf("bgp_next_hop != %s", s.Address), "BAD_NEXT_HOP")
			}
			if tr := g.transit(s); tr != "" {
				add("bgp_path ~ ["+tr+"]", "BAD_TRANSIT")
			}
			add("bgp_path.len > 64", "BAD_PATH_LONG")
			if irr {
				add(fmt.Sprintf("!(bgp_path.last_nonaggregated ~ ORIGINS_%s)", t), "BAD_IRR_ORIGIN")
			}
			if g.r.RPKI {
				g.line(`  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_INVALID then bgp_large_community.add(BAD_RPKI);
  else if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_VALID then bgp_large_community.add(RPKI_VALID);
  else bgp_large_community.add(RPKI_UNKNOWN);`)
			} else {
				g.line("  bgp_large_community.add(RPKI_UNCHECKED);")
			}
			mode := "IRR_STRICT"
			if s.MoreSpecifics {
				mode = "IRR_LOOSE"
			}
			switch {
			case !irr:
				g.line("  bgp_large_community.add(IRR_UNCHECKED);")
			case !hasPrefixes:
				g.line("  bgp_large_community.add(BAD_IRR_PREFIX);\n  bgp_large_community.add(IRR_EMPTY);")
			default:
				g.line("  if net ~ PREFIXES_%s then bgp_large_community.add(IRR_VALID);\n  else {\n    if RPKI_VALID ~ bgp_large_community then bgp_large_community.add(IRR_ONLY_RPKI);\n    else bgp_large_community.add(BAD_IRR_PREFIX);\n    bgp_large_community.add(%s);\n  }", t, mode)
			}
			g.WriteString(g.own(ImportLast, &s))
			g.line("  accept;\n}")
		}
		g.peer(s, "  strict bind yes;\n")
		keep := g.received()
		if s.IsServer {
			keep = ""
		}
		// A collector must not drop a session over volume, only report it.
		g.line("  ipv%d {\n%s    import limit %d action warn;\n    import filter in_%s;\n    export none;\n  };\n}", g.r.Family, keep, s.MaxPrefixes, t)
	}
}

func (g *gen) peer(s Session, extra string) {
	g.line("protocol bgp pb_as%d_vli%d_ipv%d {\n  description \"AS%[1]d - %[4]s\";\n  local LOCAL_IP as LOCAL_AS;\n  neighbor %[5]s as %[1]d;\n%[6]s", s.ASN, s.ID, g.r.Family, clean(s.Name), s.Address, extra)
	g.auth(s)
}

// as112 answers misdirected reverse-DNS queries, so it announces its own fixed
// prefixes and installs what it learns to reach the members.
func (g *gen) as112(sessions []Session) {
	routes := []string{"192.31.196.0/24", "192.175.48.0/24"}
	if g.r.Family == 6 {
		routes = []string{"2001:4:112::/48", "2620:4f:8000::/48"}
	}
	g.line("\nprotocol static static_as112 {\n  ipv%d;", g.r.Family)
	for _, r := range routes {
		g.line("  route %s blackhole;", r)
	}
	g.line("}\nprotocol kernel {\n  scan time 120;\n  ipv%d { import none; export where proto != \"static_as112\"; };\n}\n\nfilter in_members {", g.r.Family)
	if c := g.tooLong(); c != "" {
		g.line("  if %s then reject;", c)
	}
	g.line("  if net ~ MARTIANS || bgp_path.len < 1 || bgp_path.len > 64 then reject;")
	if g.r.RPKI {
		g.line("  if roa_check(t_roa, net, bgp_path.last_nonaggregated) = ROA_INVALID then reject;")
	}
	g.line("  accept;\n}")
	for _, s := range sessions {
		if s.ASN == g.r.ASN {
			continue
		}
		g.line("")
		if s.IsServer {
			g.peer(s, "  strict bind yes;\n  enforce first as off;")
			g.line("  ipv%d { import all; export where proto = \"static_as112\"; };\n}", g.r.Family)
			continue
		}
		g.peer(s, "  strict bind yes;\n  enforce first as on;")
		g.line("  ipv%d {\n%s    import limit %d action restart;\n    import filter in_members;\n    export where proto = \"static_as112\";\n  };\n}", g.r.Family, g.received(), s.MaxPrefixes)
	}
}
