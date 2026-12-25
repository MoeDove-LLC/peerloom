# Own templates

An exchange can change three things without changing the program: the shape of the answers that monitoring, name servers and other systems fetch, the configuration of its routers and of MRTG by lines of its own, and the words of the mails. All of it is under **Administration > Own templates**.

The built-in texts stay in the program. They get better with every update, and yours stay as they are: change only what you need.

Nothing is stored that does not work. Every template is tried with the data of your exchange before it is saved, and the preview below the editor shows the result while you write.

## For machines

| Output | Address below `/admin/api/v4` |
|---|---|
| Nagios: members | `/nagios/customers/{vlan}/{protocol}/{template}` |
| Nagios: switches | `/nagios/switches/{infra}/{template}` |
| Nagios: BIRD daemons | `/nagios/birdseye-daemons/{template}` and `/nagios/birdseye-daemons/{template}/{vlan}` |
| Nagios: BGP sessions | `/nagios/birdseye-bgp-sessions/{vlan}/{protocol}/{type}/{template}` |
| Reverse DNS | `/dns/arpa/{vlan}/{protocol}/{template}` |
| Users for TACACS | `/user/formatted/{priv}/{template}`, see [device-logins.md](device-logins.md#a-list-for-tac_plus) |
| Smokeping targets | `/grapher/config?backend=smokeping&vlanid={vlan}&protocol={protocol}&template={template}`, see [latency.md](latency.md#keeping-a-smokeping) |
| Users for TACACS, see [device-logins.md](device-logins.md) | `/user/formatted/{priv}/{template}` |
| Smokeping targets, see [latency.md](latency.md) | `/grapher/config?backend=smokeping&vlanid={vlan}&protocol={protocol}&template={template}` |

Put values in place of the braces:

| | |
|---|---|
| `{vlan}`, `{infra}` | the number of the VLAN or infrastructure, as in the address of its page |
| `{protocol}` | `4` or `6`, for Smokeping `ipv4` or `ipv6` |
| `{type}` | `1` for route servers, `2` for collectors, `3` for AS112, `99` for other routers |
| `{priv}` | `3` for operators |

`{template}` in the address chooses the template. `default` is the built-in one, for reverse DNS `bind`. Yours get a name of lower-case letters, digits and hyphens, and there can be as many as you like: one for Nagios and one for Icinga, for example.

You begin with a copy of the built-in text. The preview shows a VLAN or an infrastructure that you choose. In that of the users, nobody's hash is shown.

- A name that does not exist is answered with 404.
- A template that fails later, perhaps because an update changed a field, is answered with 500 and a sentence that says what is wrong, never with a part of a file. Let scripts use `curl --fail`, and the file they have stays. The page marks such a template.
- JSON, YAML and the member export have no templates.

### A whole zone for reverse DNS

The built-in text writes the `PTR` lines only, for a zone file of yours that includes them. This one writes all of it:

    $TTL 86400
    @ IN SOA ns0.example.net. hostmaster.example.net. ( {{.Serial}} 43200 7200 1209600 7200 )
      IN NS ns0.example.net.
      IN NS ns1.example.net.
    {{range .Records}}{{if .Usable}}{{.Arpa}} IN PTR {{.Hostname}}.
    {{end}}{{end}}

`.Usable` is false for a host name that BIND would refuse, and one such line would stop the whole zone.

## Lines in the configuration of routers

Peerloom writes the whole configuration of a router, and you add lines at five places. For exchanges that keep MRTG there are two more, **MRTG, at the head** and **MRTG, at the end**, see [mrtg.md](mrtg.md#lines-of-your-own).

| Place | On | What it is for |
|---|---|---|
| Before the sessions | all | functions, static routes, neighbours that are no members, `include` |
| Import, before the checks | route servers, collectors | for each session of a member: set communities for a member that cannot, refuse something |
| Import, after the checks | route servers, collectors | for each session, on route servers only for routes that passed |
| Export to a member | route servers | for each session, after the member's own rules |
| At the end | all | more protocols, for example for monitoring |

Lines apply to all routers, to one kind, or to one router, and those for sessions can be for one AS number. A function that you define before the sessions can be used at all other places.

**In a filter, `accept` and `reject` end it.** `return` belongs to functions and is refused in one. Before the checks, `accept` lets a route in that no check has seen: on a route server it is announced to the members. The preview warns of that, and the page of the router says that it carries such lines.

The preview shows the configuration of one router with your lines marked. If BIRD is installed on the Peerloom server in the same major version as on the router, it reads the result as well, and lines that it refuses are not saved. It starts nothing and opens no other files, so a file named with `include` is not looked at. BIRD is found by its name or in `/usr/sbin` and `/usr/local/sbin`; for other places set `PEERLOOM_BIRD`.

Lines can be saved without being in use, and are not tried then. Lines that others need, such as a function, cannot be deleted, moved or switched off before those, as far as BIRD on this server can tell.

Without BIRD on this server only the router checks the configuration. When it refuses one, it goes on with the one it has, and its pair waits until somebody has looked.

If lines fail later, the router gets no configuration, keeps the one it has, and reports the failure, which appears on the home page like any other. Routers without these lines go on. The page of a router names the lines it carries, and a router or VLAN that lines name cannot be deleted before them.

**Do not write keys into lines.** They would stand in the audit log, so Peerloom refuses them, in remarks as well. Put the neighbour into a file on the router, and name the file:

    include "/etc/bird/{{.Router.Handle}}-local.conf";

Some examples:

    # Import, before the checks, for one AS number: do not announce its routes to AS64500
    bgp_community.add((0, 64500));

    # Export to a member, for one AS number: it does not want routes of AS64500
    if bgp_path.first = 64500 then reject;

    # At the end, for IPv4 route collectors: a session that hands all routes to a monitoring system
    protocol bgp monitoring_station {
      local LOCAL_IP as LOCAL_AS;
      neighbor 192.0.2.99 as 64512;
      ipv4 { import none; export all; };
    }

## Lines in the configuration of MRTG

Exchanges that [keep MRTG](mrtg.md) can add lines at two more places: **MRTG, at the head** for its settings and **MRTG, at the end** for targets of their own, such as trunks. The preview shows the whole file with the lines marked and the SNMP communities hidden.

## Mails

Every mail has a built-in text in English and in Chinese. A text of yours replaces it in its language. **Back to the built-in text** deletes yours.

- A letter with a link that works once, such as an invitation, must contain the link. Peerloom refuses a text without it.
- If a text of yours fails when a mail is due, the built-in one is sent, because somebody is waiting for it. The page marks the text.
- The **welcome mail** gets the connections of the member with everything it has to set up: for each VLAN the addresses, and the route servers, collectors and AS112 routers with name, address and AS number. MD5 keys are never put into mails; the text says where the member finds them. It is still shown to you before it is sent.
- The mails about cross-connects have their own texts under **Patch panels > Letters and mail**.

## How templates are written

They are [Go templates](https://pkg.go.dev/text/template). What stands between two braces is replaced, everything else is written as it is:

| | |
|---|---|
| `{{.Site}}` | the value of a field |
| `{{if .Ping}}…{{else}}…{{end}}` | only when a field is set |
| `{{if eq .Tag 10}}…{{end}}` | only when it has this value. `ne`, `lt`, `gt`, `and`, `or` and `not` work the same way |
| `{{range .Ports}}…{{end}}` | once for each entry of a list |
| `{{$.Site}}` | inside a list, a field from outside it |
| `{{/* … */}}` | a remark |
| `{{- .Site -}}` | a hyphen removes the space and line breaks on its side |

Beside the editor stand all fields of the template with the values of the preview, and the functions there are. Press a field to put it into the text.

A template can read what it is given and nothing else: no files, no database, no other server. Passwords and MD5 keys are not among the fields. It may take 5 seconds and write 16 MB, and a part of it that is named with `define` cannot use itself.

## Coming from the older system

There, an exchange replaced whole files of the program by a "skin". Its files are PHP and cannot run here. If you copy `resources/skins` along with the other files, the report of the import names each one and says what does its work here. Lines for BIRD that hold no program are taken over, switched off, so that you can read them first.

These needs are the usual ones:

| In the older system | Here |
|---|---|
| own first mail with a new account | **Mails**, New account |
| own welcome mail, with addresses and peers for each VLAN | **Mails**, Welcome |
| letter of authority with letterhead, address, validity and duties | **Patch panels > Letters and mail** |
| own words and signature in the mails about cross-connects | **Patch panels > Letters and mail** |
| marking the routes of the exchange's own route servers at the collector | built in. For other routes, lines before the checks |
| an `include` on AS112 servers for local neighbours | lines before the sessions |
| lines for one AS number on import or export | lines at these places |
| own variants for Nagios, DNS, TACACS or Smokeping | **For machines**, under the same name |
| `custom-header`, `custom-footer` and `trunks` for MRTG | the lines for MRTG |

Two things are different. A BIRD function ended with `return true;`, but these lines stand in a filter, which ends with `accept;`. And names such as `routeraddress` do not exist: look at the configuration in the preview for those that do, for example `LOCAL_AS` and `LOCAL_IP`.
