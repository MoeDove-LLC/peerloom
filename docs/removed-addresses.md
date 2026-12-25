# Addresses that Peerloom does not answer

Peerloom keeps the addresses that router hosts, monitoring, collectors, name servers and other exchanges' tools fetch from an existing installation. The addresses below are not among them. Look through your scripts for them before you switch; `internal/server/testdata/access.txt` lists every address that does exist.

They answer 404. Those under `/admin/api/v4` do so only with a valid key of an operator; without one they answer 401, like every address there, whether it exists or not. Ask for one with a description of what reads it, and it can be added.

## Removed

| Address | What it gave | Use instead |
|---|---|---|
| `GET /api/v4/lg/{handle}/status`, `GET /api/v4/lg/{handle}/bgp-summary` | state of a router, for scripts | the API that runs on the router itself, which these addresses passed on, or the looking glass in the interface |
| `GET /api/v4/ixpmanager-users/ixf-ids` | exchanges listed on another project's website | nothing |
| `GET /admin/api/v4/dns/arpa/{vlan}/{protocol}/bind-full` | a whole zone with example name servers, unusable as it was | `.../bind`, included by a zone file with your own SOA and NS records, or [a template of your own](templates.md#a-whole-zone-for-reverse-dns) with this name |
| `GET /admin/api/v4/customer/query-peeringdb/asn/{asn}` | lookup for the form of a new member | the same form in the interface |

These were helpers of the former interface. They changed something or needed its form token, so scripts with an API key could not use them:

- `POST /api/v4/ixps/store`, `DELETE /api/v4/ixps/{id}`: use `POST /api/v4/vlan-interfaces/{id}/l2-addresses` and `DELETE /api/v4/vlan-interfaces/{id}/l2-addresses/{mac}`, which also take an API key
- `POST /api/v4/customer/by-vlan-and-protocol`, `POST /api/v4/irrdb-prefix/by-customer-and-protocol`, `POST /api/v4/utils/markdown`
- `/api/v4/customer-note/*`, `/admin/api/v4/customer-note/*`
- `POST /admin/api/v4/patch-panel/{id}/free-port`, `POST /admin/api/v4/patch-panel/{id}/free-duplex-port`
- `GET /admin/api/v4/docstore/file/info/{id}`, `GET /admin/api/v4/docstorec/file/info/{id}`
- `GET /admin/api/v4/validation/result/{id}`, `POST /admin/api/v4/store`

Addresses for operators exist only under `/admin/api/v4`. The older form without `/admin`, for example `/api/v4/router/gen-config/{handle}`, is not answered: change the base address in your scripts.

## Pages

Links to pages of the older interface lead to the present ones where there is a counterpart: the looking glass (`/lg` and everything below it, which the older member export named), graphs (`/statistics/...`), traffic between two members (`/statistics/p2p-table`, `/statistics/p2p-totals/...`, `/statistics/p2p-per-vlan/...`, `/statistics/p2ps/...` and `/statistics/p2p/...`, with their day, period, protocol and category), documents (`/docstore/...`, `/docstorec/{member}`), the member directory (`/customer/details`, `/customer/detail/{id}`), the overview of a member (`/customer/overview/{id}`), `/dashboard`, `/profile`, `/username`, `/logout`, `/2fa/...`, `/api-key/list`, `/admin/app-password/...`, `/user/...`, `/rs-filtering/{member}`, `/rs-filter/...`, `/filtered-prefixes/{member}`, `/irrdb/customer/{member}/...`, `/customer-logo/manage/{member}`, `/switch/configuration` and `/admin/utils/ixf-compare`. `/public-content/{page}`, `/content/{role}/{page}` and `/static/{page}` lead to `/pages/{page}`, where you can [write the page again](logos-and-pages.md#pages-of-your-own); `support` shows the contacts of the exchange until then. `/weather-map/{id}` leads to the external map with that number, once you have entered it again, see [maps.md](maps.md). Members, switches, VLANs and folders kept their numbers. The redirects are temporary ones, so that browsers forget them if you go back to the older system.

These have none. They answer 404, and the interface shows its "not found" page:

- `/content/members/{role}/{page}`, except for `/content/members/0/list.json`: lists of members that an exchange wrote for itself

Other pages of operators have new addresses that are not listed here. Open them from the menu and keep new bookmarks.

## Graphs that do not exist here

`/grapher/trunk`, and `type=rrd` for any graph, answer 501. `type=json`, `log` and `csv` give the values. A core link has taken the place of a trunk: `/grapher/corebundle`.

## Answers that differ on purpose

- `/api/v4/aut-num/{asn}` writes `Class   :` where the older system wrote `Class:  :`, and takes `AS64500` as well as `64500`. It answers 404 and `/api/v4/prefix-whois/...` answers 503 until an operator has switched on names and whois, see [registry.md](registry.md).
- `/api/v4/public/content/members/0/list.json` was a template that each exchange had to write. It is built in now, with [the fields of the known one](logos-and-pages.md#the-list-of-members-for-your-website). If yours had others, compare them.
- `/admin/api/v4/grapher/config` and `/admin/api/v4/grapher/mrtg-config` give the configuration for MRTG with the same names and directories. In a browser with a session the SNMP communities are hidden, with an API key they are there. [mrtg.md](mrtg.md) says how to change over and what differs.
- `/api/v4/statistics/overall-by-month` counts its months in UTC, always names six of them, and gives 0 for a month without values. Who gets an answer is what **Settings > Traffic statistics** says about the whole exchange. `/api/v4/public/statistics/overall-by-month` answers only while that is open to everyone.
- The graph addresses reach back as far as they always did: `period=day` is 33 hours, `week` 8 days and 8 hours, `month` 33 days and 8 hours, `year` 366 days. The pages show 24 hours, 7, 30 and 365 days, so their totals are smaller. To compare the two, give both the same `start` and `end`.
- `/grapher/latency` answers from the values that Peerloom measured itself. Where there are none, it passes on the picture of a Smokeping, and 502 when that gives none. `/admin/api/v4/grapher/config?backend=smokeping` lists connected ports of members that are active now, like the configuration for Nagios.
- `/grapher/p2p`, `/grapher/multip2p` and `/grapher/vlaninterface` answer from samples, see [sflow.md](sflow.md), and so does `protocol=ipv4` or `ipv6` for VLANs, ports and members. For other graphs it answers 501, because switches count both together. "In" means what it always meant: for `p2p` and `multip2p` what the first side received from the second, for all others what the exchange received. `/grapher/vlan` without `protocol` is what the switches count, no longer IPv4 alone. The older system took protocol `all` for `p2p` as IPv4; here it is both.
- `/api/v4/ping` names the software `Peerloom` with the version and date of Peerloom itself, and is written on one line. `/api/v4/test` starts with `Peerloom API`. The other names, values and status codes are the same. Compare the fields, not the text.
- `/admin/api/v4/router/gen-config/{handle}` hides the MD5 keys when it is opened in a browser with a session. With an API key they are there.
- `/admin/api/v4/user/formatted` and `/admin/api/v4/user/json` never carry the password with which people sign in. What they carry is the hash of the application password that a person has marked for network devices. A list that would be empty, or in which somebody named is missing, gets status 422 unless `allow_empty=1` is given. `user/json` has a fixed set of fields. In a browser with a session the hashes are hidden, like the MD5 keys. See [device-logins.md](device-logins.md).
- `/admin/api/v4/mailing-list/...` names only people who may sign in and whose member has not left, and the others under `unsubscribed`, where the older system never named anybody. The forms with `/json` answer with JSON. See [mailing-lists.md](mailing-lists.md).
- `/auth/login`, `/auth/lost-username` and `/auth/lost-password` lead to the present pages, and `/auth/login/peeringdb` still starts a sign-in with PeeringDB. `/auth/logout` and `/logout` lead to the sign-in page, but do not sign anybody out: that takes the button in the interface.
