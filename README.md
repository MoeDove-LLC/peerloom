# Peerloom

Peerloom manages an Internet exchange point: its members, their ports and addresses, the switches, the route servers, and what members see and may change themselves. It is one program with a web interface in English and Chinese, and keeps its data in SQLite files. It runs on a Linux server without PHP, MySQL or a message queue.

It can take over the data of [IXP Manager](https://github.com/inex/IXP-Manager), called "the older system" in these guides. It keeps accepting its API keys and most of the addresses that router hosts, monitoring and other scripts use; [the rest is listed](docs/removed-addresses.md).

Peerloom is a new implementation with its own code, texts and design. How the older system works, and what other systems expect from it, was learnt from its source, which is under the same licence. The two projects are not affiliated.

[中文说明](README.zh-CN.md)

## What it does

- **Members**: records, contacts, billing details, notes, documents, a public directory with logos, resellers, and an own view for each member's staff
- **Network**: infrastructures, facilities, racks, switches read over SNMP, ports and link aggregation, VLANs with their IPv4 and IPv6 addresses, MAC addresses, core links, patch panels and cross-connects with letters of authority
- **Route servers**: configuration for BIRD 2.14 and newer and BIRD 3, for route servers, route collectors and AS112, with IRR and RPKI filtering, filter rules that members set themselves, a looking glass, the state of each member's sessions, and a script that updates one of two paired routers at a time
- **Peering**: a matrix of who peers with whom, taken from sFlow samples, a peering manager with which members write to each other, and measurements with RIPE Atlas that show whether traffic between two members crosses the exchange in both directions
- **Traffic**: graphs for members, ports, switches, facilities and the exchange, measured over SNMP; the traffic between members and by IP version, estimated from sFlow samples; small charts of all members on one page; a map of the switches and core links that shows how full they are; and reports by mail about full ports, errors and unusual changes
- **Latency**: how fast the addresses of members answer to ping, measured here or by a Smokeping
- **Registries and other exchanges**: objects for the RIPE database and other routing registries, made from the member records; names of AS numbers and whois answers; and a comparison with the member lists of other exchanges
- **Pages, notices and links**: pages of the exchange, texts on the sign-in page, the home page of members and elsewhere, and links in the menu, each in English and Chinese
- **For other systems**: the IX-F member export, a list of members for the website of the exchange, an API with keys, passwords for switches and other systems over RADIUS or TACACS, subscribers for Mailman, configuration for Nagios, MRTG, Smokeping, sFlow and reverse DNS, and data for provisioning tools
- **Own templates**: another shape for what other systems fetch, own lines in the configuration of routers and of MRTG, own words in every mail. The texts of the interface itself cannot be changed
- **Reverse DNS**: PTR records for the host names of ports, kept in step at Cloudflare or fetched by name servers of your own
- **Running it**: figures for planning and reports, roles for operators and members' staff, two-step sign-in, sign-in with PeeringDB, an audit log, background jobs, mail with a record of what became of it, and a backup command

## What it does not do

Peerloom generates no configuration for BIRD 1, FRR, OpenBGPD or other router software; it only lists such routers. It asks switches over SNMP version 2c only and never changes anything on them.

Compared with the older system, these are missing: another word than "member" in the interface, a format of your own for the names of members, and the graphs of trunks that were entered by hand for MRTG.

[removed-addresses.md](docs/removed-addresses.md) has the details for scripts, and the report of the import names the settings of the older system that have no counterpart.

It is made to run on one server.

## Try it

You need Go 1.27.5 or newer, Node.js 22.12 or newer (or 20.19), and the source. Everything stays in the directory `data`, and nothing contacts another system until you set it up.

    (cd web && npm ci && npx vite build)
    go build -o bin/peerloom ./cmd/peerloom
    bin/peerloom init --exchange "Example IX" --username ada --email ada@example.net
    bin/peerloom serve

`init` prints a password that is shown only once, and `serve` a line with `listening`. Open <http://127.0.0.1:8080> and sign in as `ada`. If it runs on another machine, forward the port first: `ssh -L 8080:127.0.0.1:8080 HOST`. Continue with [First steps in the interface](docs/install.md#first-steps-in-the-interface). Without a switch at hand, add one with **Enter it by hand** and give it a few ports. To start again, stop the server and delete `data`.

## Guides

| | |
|---|---|
| [Installing](docs/install.md) | a server with a service, a reverse proxy, mail and jobs, and what to look at when something does not work |
| [Moving and updating](docs/upgrade.md) | replacing the older system step by step, moving route servers, the way back, newer versions of Peerloom |
| [Traffic history](docs/traffic-history.md) | bringing over the graphs of the older system |
| [Backup and restore](docs/backup.md) | what belongs together, the key, testing a backup |
| [Logos and own pages](docs/logos-and-pages.md) | logos of members and of the exchange, pages you write yourself, members on your website |
| [Notices and links](docs/notices-and-links.md) | what the exchange says on pages, and its links in the menu |
| [Own templates](docs/templates.md) | another shape for what other systems fetch, own lines for BIRD and MRTG, own words in mails |
| [Samples from sFlow](docs/sflow.md) | the traffic between members, and the program that reads the samples |
| [BGP sessions from sFlow](docs/bgp-sessions.md) | feeding the peering matrix |
| [Latency](docs/latency.md) | measuring how fast addresses answer, or keeping a Smokeping |
| [Maps of the network](docs/maps.md) | what the network map shows, and showing maps of other programs |
| [Paths with RIPE Atlas](docs/ripe-atlas.md) | measuring whether traffic between members crosses the exchange in both directions |
| [Registry objects, AS names, other exchanges](docs/registry.md) | objects in the RIPE database, names and whois, comparing exchanges |
| [Reverse DNS](docs/reverse-dns.md) | keeping PTR records at Cloudflare, or with name servers of your own |
| [Signing in to switches](docs/device-logins.md) | application passwords, RADIUS and TACACS |
| [Mailing lists](docs/mailing-lists.md) | who wants which list, and a script for Mailman |
| [Keeping MRTG](docs/mrtg.md) | its configuration, for exchanges that go on using it beside Peerloom |
| [Addresses that are not answered](docs/removed-addresses.md) | for everybody with scripts |
| [Conventions](docs/conventions.md) | for changing the program |

All but the last two also exist [in Chinese](docs/zh-CN).

## Building and changing it

The interface is built first, because the program contains it. Go fetches its modules by itself; no C compiler is needed with `CGO_ENABLED=0`.

    (cd web && npm ci && npx tsc --noEmit && npx vite build)
    go vet ./... && go test ./...
    CGO_ENABLED=0 go build -trimpath -o bin/peerloom ./cmd/peerloom

[conventions.md](docs/conventions.md) describes how the code is organised and which optional tests use BIRD and a MySQL server.

## Licence

Copyright (C) 2026 MoeDove LLC and the contributors to Peerloom.

Based on [IXP Manager](https://github.com/inex/IXP-Manager), Copyright (C) 2009 - 2025 Internet Neutral Exchange Association Company Limited By Guarantee. It was written anew in Go and TypeScript from 24 December 2026 on; [COPYRIGHT](COPYRIGHT) says what follows IXP Manager and what was changed.

Like IXP Manager, Peerloom is free software under the GNU General Public License, version 2 only, and comes without any warranty. See [LICENSE](LICENSE). Whoever passes it on, changed or not, has to do so under the same licence, with these notices and with the source.

The program contains libraries and fonts under licences of their own, which go together with it. They are in [THIRD-PARTY-NOTICES](THIRD-PARTY-NOTICES), and every built program shows them with `peerloom licenses` and at `/licenses.txt`.
