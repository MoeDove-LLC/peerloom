# Installing Peerloom

This guide sets up one server with Peerloom behind a reverse proxy. To replace an older installation, follow it up to "First steps in the interface", leave out "The first operator", and go on with [upgrade.md](upgrade.md), which brings the data over instead.

Names from the interface are in **bold**. `>` separates the group in the menu, the page and the part of the page: **Administration > Settings > Exchange**.

## What it needs

A Linux server with systemd. The steps were tried on Debian 13. Peerloom is one program that brings its own web server, database (SQLite) and interface. It needs no PHP, no MySQL and no cron.

Other programs are needed only for some tasks:

| Program | Where | What for | Without it |
|---|---|---|---|
| `bgpq4` | the Peerloom server | asks the routing registries which prefixes and AS numbers members may announce | the job **Refresh IRR lists** fails and lists stay as they are. New members with IRR filtering get no routes accepted |
| BIRD 2.14 or newer, or BIRD 3, and `curl` | each route server host | runs the configuration that Peerloom generates | no route servers |
| Bird's Eye | each route server host | an HTTP API that Peerloom reads | no live status, looking glass or filtered routes |
| `sflowtool` | the machine that receives sFlow samples | finds out who peers with whom and how much traffic goes between members, see [sflow.md](sflow.md) | the peering matrix knows the route servers only, and there is no traffic between members |
| BIRD 2 or BIRD 3 | the Peerloom server, if you want | reads [lines of your own](templates.md#lines-in-the-configuration-of-routers) before they are saved | a mistake in them shows first when a router refuses the configuration |

The switches must answer SNMP version 2c with read access.

The records take little room. For traffic history, plan 2 GB for an exchange with 500 ports. If you collect samples and have 300 members, plan up to 6 GB more for the first year and 1 GB for each further one. Latency takes 0.5 GB for 1000 addresses, and the imported history of an older system 0.4 GB at first. Every [backup](backup.md#every-night) is a whole copy, so it needs as much room again.

### Network access

| From | To | Port | What for |
|---|---|---|---|
| everybody | reverse proxy | TCP 443, and 80 for the certificate | the interface and the API |
| route server hosts | reverse proxy | TCP 443 | fetching the configuration |
| sFlow collector, measuring machine | reverse proxy | TCP 443 | reporting sessions and traffic, see [sflow.md](sflow.md), and latency, see [latency.md](latency.md) |
| monitoring, name servers, Mailman, RADIUS and TACACS servers, MRTG | reverse proxy | TCP 443 | what each of them asks for or fetches with an API key |
| switches | sFlow collector | UDP 6343 | samples |
| measuring machine | addresses of members | ICMP echo | measuring latency |
| Peerloom | switches | UDP 161 | SNMP |
| Peerloom | your mail server | TCP 587, 465 or 25 | mail |
| Peerloom | the IRR sources you enter, such as `whois.radb.net` | TCP 43 | IRR lists |
| Peerloom | Bird's Eye on the route servers | as in its address | live status, looking glass |
| Peerloom | your Smokeping | as in its address | its pictures, only when its address is entered |
| Peerloom | `www.peeringdb.com` | TCP 443 | only when **Settings > PeeringDB** allows lookups: when an operator looks up a network, and once a day |
| Peerloom | `auth.peeringdb.com` | TCP 443 | only when somebody signs in with PeeringDB, once that is switched on |
| Peerloom | `observatory.manrs.org` | TCP 443 | once a day, only when **Check every day which members take part in MANRS** is on |
| Peerloom | `standards-oui.ieee.org` | TCP 443 | names of network card makers, only when switched on in **Settings > Ports**, or with the command `oui-update` |
| Peerloom | `rest.db.ripe.net`, `rest-test.db.ripe.net` | TCP 443 | only when **Settings > Registry objects** allows it, see [registry.md](registry.md) |
| Peerloom | `bgp.tools`, or what you enter in **Settings > Lookups** | TCP 443 for names, TCP 43 for whois | names of AS numbers once a week, and whois when somebody presses the button, each only when switched on |
| Peerloom | the exchanges you add in **Compare exchanges** | TCP 443 | their member lists, when somebody opens the comparison |
| Peerloom | `api.pwnedpasswords.com` | TCP 443 | only when **Refuse passwords known from data leaks** is on |
| Peerloom | `atlas.ripe.net` | TCP 443 | only once **Settings > RIPE Atlas** holds a key: which members have probes, once a week, and the measurements that an operator starts |
| Peerloom | `api.cloudflare.com` | TCP 443 | PTR records, only once a token is entered under **Reverse DNS**, see [reverse-dns.md](reverse-dns.md) |
| Peerloom | DNS | UDP and TCP 53 | names |
| route servers | your RPKI validators | as entered, often TCP 3323 | RPKI |

Nothing outside your network is asked before somebody has set it up or switched it on. If the server reaches the Internet only through a proxy, add a line such as `HTTPS_PROXY=http://proxy.example.net:3128` to the settings file below. It counts for everything on TCP 443, except hosts named in `NO_PROXY`. Whois, IRR, SNMP and mail go directly.

### What else has to run

The server itself needs only its service. The functions you use bring these with them:

| What | Where | How it runs | Rights |
|---|---|---|---|
| [backup](backup.md#every-night) | Peerloom server | `peerloom-backup.timer`, every night | the account `peerloom` |
| update of a router, see **Set-up** of the router | each route server host | `peerloom-router-update.timer`, every ten minutes | root |
| [samples](sflow.md#setting-it-up) | the machine that receives them | `peerloom-sflow.service`, always | an account that systemd makes up |
| [latency](latency.md#setting-it-up) | a machine with an address in the peering LAN | `peerloom-latency.service`, always | the same, and a setting of the kernel, `net.ipv4.ping_group_range`, that lets it send pings |
| [mailing lists](mailing-lists.md#with-mailman) | server of Mailman | cron, for example four times a day | an account that may change the lists |
| [list for tac_plus](device-logins.md#a-list-for-tac_plus) | TACACS server | cron, for example every ten minutes | root |
| [configuration of MRTG](mrtg.md#3-let-mrtg-fetch-it) | the machine with MRTG | cron, every hour | root |

## The program

There are no ready-made packages. Build the program on any machine with Go 1.27.5 or newer and Node.js 22.12 or newer (or 20.19), in the directory of the source:

    (cd web && npm ci && npx vite build)
    CGO_ENABLED=0 go build -trimpath -o peerloom ./cmd/peerloom
    ./peerloom --version

The last command prints `peerloom version` and the version, or `dev` when the source came without its git history. The interface has to be built first, because the program contains it. With `CGO_ENABLED=0` the program depends on no library, so it can be copied to a server with another distribution.

Copy `peerloom` and the directory `deploy` to the server. There, install the program and a small helper that is explained below:

    sudo install -m 755 peerloom /usr/local/bin/peerloom
    sudo install -m 755 deploy/peerloom-run /usr/local/sbin/peerloom-run
    sudo apt install bgpq4

`peerloom --version` now works on the server too.

## User, directories and settings

    sudo useradd --system --home-dir /var/lib/peerloom --shell /usr/sbin/nologin peerloom
    sudo install -d -m 700 -o peerloom -g peerloom /var/lib/peerloom
    sudo install -d -m 755 /etc/peerloom
    sudo install -m 600 deploy/peerloom.env.example /etc/peerloom/peerloom.env

`id peerloom` shows the new user. Now edit `/etc/peerloom/peerloom.env` and enter your own address in `PEERLOOM_URL`.

| Variable | Default | Meaning |
|---|---|---|
| `PEERLOOM_URL` | `http://` and the listen address | The address people use, without a path. It goes into every link in a mail. If it begins with `https://`, the browser sends the session cookie over encrypted connections only |
| `PEERLOOM_ADDR` | `127.0.0.1:8080` | Address and port the server listens on |
| `PEERLOOM_DATA` | `./data` | The data directory. Created if missing |
| `PEERLOOM_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | Networks whose `X-Forwarded-For` header is believed, always with a prefix length. Your list replaces the default. **If the proxy in front is not among them, all visitors count as one address**, and wrong passwords from one stranger keep everybody from signing in |
| `PEERLOOM_BGPQ4` | `bgpq4` | Name or absolute path of bgpq4 |
| `PEERLOOM_BIRD` | not set | Where BIRD is, if it is installed on this server outside of `PATH`, `/usr/sbin` and `/usr/local/sbin`. Several paths are separated by colons, for example one for BIRD 2 and one for BIRD 3. It only reads configurations with [own lines](templates.md#lines-in-the-configuration-of-routers) before they are saved |
| `PEERLOOM_SECRET` | not set | The key for stored passwords, 64 hexadecimal characters, for example from `openssl rand -hex 32`. When it is not set, the key is in the file `secret.key` in the data directory and made at the first start |

Three commands read a variable of their own: `peerloom import-legacy` takes the address of the older database from `PEERLOOM_LEGACY_DSN`, and `peerloom read-sflow` and `peerloom measure-latency` take their API key from `PEERLOOM_API_KEY`, unless `--key-file` names a file with it. Everything else is set in the interface.

The data directory holds:

| Name | Content |
|---|---|
| `peerloom.db` | all records |
| `traffic.db` | the traffic history |
| `files/` | uploaded documents, logos, pictures of own pages and files of cross-connects |
| `secret.key` | the key that opens stored passwords |

Files ending in `-wal` and `-shm` belong to the databases while the server runs. Never copy or delete them by themselves. [backup.md](backup.md) says how to save the directory.

**Keep a copy of `secret.key` in another place from the first day on.** Without it, SNMP communities, MD5 keys, the mail password and everybody's two-step sign-in have to be set up again.

### Commands on the server

Some tasks are done with commands. They have to run as the user `peerloom` and with the same settings as the server, or they work on another database. `peerloom-run` takes care of both:

    sudo peerloom-run --help

It lists all commands. They may be used while the server runs. If `sudo` does not find the helper, write `/usr/local/sbin/peerloom-run`. A command that says `there is no database here` was typed without the helper.

## The first operator

Skip this step if you bring data over from an older installation.

    sudo peerloom-run init --exchange "Example IX" --username ada --email ada@example.net --timezone Europe/Dublin

It prints the operator and a password that is shown only this once:

    Created operator "ada".
    Password (shown once): QZID6I7B6P2PDPPGXOMWL6PBSN

`--timezone` decides which day it is at the exchange, for joining dates, letters and cross-connects. Without it, that is the day in UTC. `--language zh` makes Chinese the language of letters, and of mail to people who have not chosen one; without it, that is English. Both can be changed later in **Administration > Settings > Exchange**.

Choose one of your own in **My account > Security** after signing in. Run the command in a terminal. From a script, it waits for a password on standard input and takes that.

The exchange itself becomes the first entry in the list of members. Operators act for it.

## The service

    sudo install -m 644 deploy/peerloom.service /etc/systemd/system/peerloom.service
    sudo systemctl daemon-reload
    sudo systemctl enable --now peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz

The answer is `{"status":"ok"}`. The options let curl wait up to ten seconds for the server to start. If it prints nothing, the server did not start, and the log says why. `sudo journalctl -u peerloom` shows a line with `listening` and your address.

The service file allows the program to write to `/var/lib/peerloom` and nowhere else, and takes away what it does not need. If you keep the data in another directory, create it like the one above, name it in `PEERLOOM_DATA`, and allow it with `sudo systemctl edit peerloom`:

    [Service]
    ReadWritePaths=/srv/peerloom

The service cannot see `/home` and `/root`, so the directory must be somewhere else.

## Reverse proxy

Peerloom speaks plain HTTP, so a proxy with a certificate goes in front. It has to do three things:

- pass on the `Host` header as the browser sent it. Peerloom compares it with the origin of a request and refuses to save anything when they differ, in browsers that do not say themselves where a request comes from
- set or extend `X-Forwarded-For`. Peerloom reads the client's address there for the sign-in history, limits and the allowed networks of API keys
- let uploads through. The largest document is 50 MB unless you change **Administration > Settings > Documents**, plus 1 MB for the form around it. Files of cross-connects are limited to 25 MB

No other header is read. Whether the site uses HTTPS is known from `PEERLOOM_URL`. The security headers (content security policy, frame options and so on) come from Peerloom. If the address begins with `https://`, they include `Strict-Transport-Security`: browsers then use only HTTPS for this name for a year. Other names of the exchange are not affected.

If the proxy runs on another machine, let Peerloom listen on an address the proxy can reach, for example `PEERLOOM_ADDR=198.51.100.5:8080`, name the proxy in `PEERLOOM_TRUSTED_PROXIES=198.51.100.4/32`, and allow only the proxy to connect to that port. Do not forget the second one: without it, the limits against guessing passwords hit everybody at once.

### nginx

nginx does not start without the certificate, so get that first. The name has to lead to this server already. With certbot and the untouched nginx of Debian:

    sudo apt install nginx certbot
    sudo certbot certonly --webroot -w /var/www/html -d ixp.example.net --deploy-hook "systemctl reload nginx"

It says where it saved the certificate. Then write `/etc/nginx/conf.d/peerloom.conf`:

    server {
        listen 80;
        listen [::]:80;
        server_name ixp.example.net;

        # certbot renews the certificate through this
        location /.well-known/acme-challenge/ {
            root /var/www/html;
        }
        location / {
            return 301 https://$host$request_uri;
        }
    }

    server {
        listen 443 ssl;
        listen [::]:443 ssl;
        server_name ixp.example.net;

        ssl_certificate     /etc/letsencrypt/live/ixp.example.net/fullchain.pem;
        ssl_certificate_key /etc/letsencrypt/live/ixp.example.net/privkey.pem;

        # the largest document and 1 MB for the form around it
        client_max_body_size 51m;

        location / {
            proxy_pass http://127.0.0.1:8080;
            proxy_http_version 1.1;
            proxy_set_header Host $host;
            proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        }
    }

Load it:

    sudo nginx -t && sudo systemctl reload nginx

`nginx -t` says `test is successful`.

If the site uses another port than 443, write `$http_host` instead of `$host`, so that the port is passed on as well.

### Caddy

After `sudo apt install caddy`, write `/etc/caddy/Caddyfile`:

    ixp.example.net {
        request_body {
            max_size 54MB
        }
        reverse_proxy 127.0.0.1:8080
    }

Caddy obtains the certificate itself, redirects HTTP to HTTPS, passes on `Host` and sets `X-Forwarded-For` without being told.

    sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy

### Check the result

    curl https://ixp.example.net/api/v4/ping

The answer names Peerloom, and `url` in it is your address. Sign in with the browser and open **My account** (your name at the bottom left) **> Security > Signed-in devices**. The address shown must be your own. If it is the address of the proxy, one visitor with wrong passwords can keep all others out. See "When something does not work".

## First steps in the interface

The order matters: each step needs the ones before it. The home page shows the most important ones as a list and ticks off what is done.

1. **Administration > Settings > Exchange**. Check **Time zone** first: it decides which day it is when members join or leave and on letters. **Language of letters and mail** counts where a person has not chosen one. Fill in the names and contacts, which members, visitors and the member export show. Your logo goes to the end of that page.
2. **Administration > Mail server**. See "Mail" below. Without it, new people cannot get their password link by mail.
3. **My account > Security**. Turn on two-step sign-in for yourself. See below.
4. **Network > Infrastructures > Add infrastructure**. One for each separate peering LAN. Mark one as **Primary**.
5. **Sites and hardware > Facilities > Add facility**, then **Racks > Add rack**.
6. **Network > Switches > Add switch**. Enter the address and the SNMP community and press **Test connection**. Peerloom shows model, software and ports before it saves anything. Without SNMP, use **Enter it by hand** and later **Add ports**. Roles can wait: a port becomes **Peering** by itself when a member gets it. Give uplinks and other ports of your own a role such as **Core** or **Management**, so that they are not offered for members.
7. **Connections > VLANs > Add VLAN**. Enter the IPv4 and IPv6 subnets and let it create the addresses. **Reserve the first** keeps some back for route servers and other equipment of the exchange. **Check** shows the result, **Create VLAN** saves it.
8. **Administration > IRR sources > Add source**, for example `whois.radb.net` with `RADB,RIPE`. Open it and press **Test** with an AS number such as 112: the answer is a number of prefixes. The first source becomes the default for members that have none of their own. **Administration > Routing settings** changes that, and the addresses of your RPKI validators belong there as well.
9. **Routing > Routers > Add routers**. It creates two route servers for IPv4 and IPv6 at once and opens **Set-up** with the commands for the route server hosts. They need an API key of an operator, from **My account > API keys**. A key lasts for one year at most. Its owner gets a mail before it ends; then put a new one into `/etc/peerloom/api-key` on each host, or the routers stay on the configuration they have. [upgrade.md](upgrade.md#one-router-at-a-time) explains what the update script does.
10. **Members > Members > Add member**. PeeringDB can fill in most of the form: switch on **Allow lookups in PeeringDB** in **Administration > Settings > PeeringDB** first, and the form gets the button **Look up in PeeringDB**.
11. **Connections > Ports > Set up port**. Choose member, switch port and VLAN; free addresses are filled in. **Review** lists what will happen, and **Set up port** does it.
12. **Members > People > Add a person**, for colleagues and for members. Members can also sign in with their accounts at PeeringDB once you have [set that up](#sign-in-with-peeringdb).
13. Set up the nightly backup, see [backup.md](backup.md#every-night).

Everything else is off or empty until you want it:

- logos of members, and [pages of your own](logos-and-pages.md)
- [notices on pages, and links in the menu](notices-and-links.md)
- the [traffic between members](sflow.md) and their [BGP sessions](bgp-sessions.md), from sFlow samples
- [latency](latency.md), and [paths measured with RIPE Atlas](ripe-atlas.md)
- [objects in the RIPE database, names of AS numbers, whois, and the comparison with other exchanges](registry.md)
- [PTR records](reverse-dns.md), [passwords for switches](device-logins.md) and [mailing lists](mailing-lists.md)
- [another shape for what other systems fetch, lines of your own for BIRD, and own words in mails](templates.md)

Some things are open to visitors from the start: the support and billing contacts of the exchange, the member directory, also as a [list for websites](logos-and-pages.md#the-list-of-members-for-your-website), the peering matrix, the looking glass of each router, documents that you mark for **Everyone**, and the member export in IX-F format with the addresses of members and the support contacts of the exchange. Contacts of members need an account. Go through **Settings > Members**, **Peering** and **Member export** if that is not what you want. Traffic graphs need an account.

## Mail

**Administration > Mail server**: enter **Server**, **Port** and **Encryption**. **STARTTLS** is usual on port 587 and **TLS** on 465. **None** is accepted only for a mail service on the same machine. After **Save**, send yourself a test message; the page answers `Message sent to ...`.

Until a mail server is set, Peerloom sends nothing and keeps nothing for later. Links for new people are shown on the screen instead, so that you can pass them on.

Afterwards every mail is listed in **Administration > Outgoing mail**, except the test message. Mail that the server does not take is tried again for two days. Then it is marked **Failed** and appears in the work queue on the home page.

Some notices to staff are on from the start: switches that stop answering, IRR updates that fail, notes on members, billing details or MAC addresses changed by a member. They go to all operators or to the billing address. When an operator shares a note with a member, the managers of that member get a mail as well. Change that in **Administration > Settings > Notifications**.

Reports about full ports, errors and unusual changes in traffic are off at first. **Traffic > Reports** shows what each one says now and sends it by mail, at once or on the day and hour you choose.

## Two-step sign-in

**My account > Security > Two-step sign-in > Turn on**. Scan the code with an authenticator app, enter the six digits, and store the recovery codes somewhere other than your phone. They are shown only once.

To require it, first turn it on for yourself, then switch on **Operators need two-step sign-in** in **Administration > Settings > Sign-in rules**. People who do not have it yet can do nothing but set it up. A sign-in with PeeringDB is the exception, see below.

The codes depend on the time. Keep the clock of the server right, for example with `systemd-timesyncd`; more than half a minute off, and codes are refused.

If somebody cannot get in any more:

    sudo peerloom-run user unlock ada
    sudo peerloom-run user set-password ada
    sudo peerloom-run user set-password ada --remove-second-factor
    sudo peerloom-run user lift-two-step-rule

The first lifts a block after wrong passwords or codes. The second prints a new password. The third also turns off two-step sign-in for that person, for a lost phone without recovery codes. The last removes the rule for all roles.

If no operator is left who could make an account, or a script has to make some:

    sudo peerloom-run user create bob --name "Bob Smith" --email bob@example.net --role operator

It prints a password. For people of a member, add `--member` with its code name and choose the role `manager` or `viewer`.

## Sign-in with PeeringDB

People can sign in with their account at PeeringDB instead of a password. It is off until you set it up, and Peerloom needs an address that starts with `https://` for it.

1. Open <https://www.peeringdb.com/oauth2/applications/> with an account that belongs to the exchange, and add an application. Choose the client type **Confidential** and the grant type **Authorization code**. The algorithm does not matter.
2. **Administration > Settings > PeeringDB** shows the redirect address to enter there. It is your address followed by `/auth/login/peeringdb/callback`.
3. Copy the client secret before you save the application. Afterwards PeeringDB shows only a hash of it, and with the hash every sign-in is refused.
4. Enter the client ID and the client secret on the same page of Peerloom, switch on **Allow sign-in with PeeringDB** and save.
5. Try it in a private window of your browser. If you get in, or read that your mail address has an account here already, the registration is right. Everything else is under [When something does not work](#when-something-does-not-work).

**No code is asked for.** Whoever signs in with PeeringDB is not asked for the code of the two-step sign-in, whether they have it on or their role requires it. With the password they need it as before. So people should protect their account at PeeringDB well, and two-step sign-in can be switched on there too.

What happens at a sign-in:

- Somebody new gets an account, with access to every full or pro bono member whose AS number PeeringDB lists for them. The member has to be active, and **Allow sign-in with PeeringDB** on its page has to be on. The setting **What people get at their first sign-in** decides between viewer and manager, or that nobody gets an account this way. Manager needs the right to change the network at PeeringDB
- Somebody whose mail address has an account already gets no second one. They sign in with their password and connect PeeringDB in **My account > Security**. They get a mail about it then, because this is a way in that a new password does not close
- Access that came from PeeringDB ends when PeeringDB no longer lists the network. If nothing is left, the account is deleted. Access given by hand stays. Roles stay too, even when somebody may no longer change the network at PeeringDB
- **Only a sign-in with PeeringDB checks this.** Somebody who also has a password or an API key here can go on using it. When such a person leaves a network, take the access away by hand
- Access that you or a manager took away does not come back, and a role that was lowered does not rise again. Both have to be given by hand. This also goes for people who have disconnected PeeringDB meanwhile, but not for those who had never connected it
- Somebody who was disconnected gets no second account. They sign in with their password and connect PeeringDB again
- Such a session ends after twelve hours at the latest, because only a new sign-in shows whether somebody still belongs to the network. When you switch the sign-in off, the sessions that are open go on until then

People who came this way have no password. For changes to their account they sign in with PeeringDB again if that was more than 15 minutes ago. They can choose a password in **My account > Security**, and need one if you switch this sign-in off: **Forgot your password?** sends them a link.

## Scheduled jobs

Nothing has to be added to cron. **Administration > Background jobs** lists all jobs with their last result, and **Run now** starts one:

| Job | When | What it does |
|---|---|---|
| **Read switches** | every 5 minutes | ports, speeds and optics over SNMP |
| **Measure traffic** | every 5 minutes | traffic counters |
| **Learn MAC addresses** | every 10 minutes | addresses seen on member ports |
| **Refresh IRR lists** | looks every 5 minutes for members that are due, by default 6 hours after their last refresh | needs `bgpq4` |
| **Outgoing mail** | every 2 minutes | mail that is still waiting |
| **Mail reports** | looks every 5 minutes for reports that are due | only those switched on in **Traffic > Reports** |
| **Accounts** | every 5 minutes | tells people about locks, and about API keys and application passwords that end soon, removes expired links |
| **Follow RIPE Atlas measurements** | every 5 minutes | only while a run is under way |
| **PTR records** | every 6 hours, and about a minute after a change | only for subnets that are switched on in **Reverse DNS** |
| **Sum up traffic** | daily at 00:15 UTC | daily values for the ranking |
| **Housekeeping** | daily at 03:04 UTC | removes records older than **Settings > Data retention** allows |
| **Cross-connect files** | daily at 03:20 UTC | removes files that nothing refers to |
| **Forget old sessions** | daily at 03:40 UTC | removes BGP sessions not seen for a long time |
| **Check PeeringDB** | daily at 04:10 UTC | which members are listed there, only when lookups are allowed in **Settings > PeeringDB** |
| **Check MANRS** | daily at 04:25 UTC | which members take part, only when switched on in **Settings > Members** |
| **Send registry objects** | daily at 05:10 UTC | only objects with **Send changes by itself, once a day** |
| **Names of AS numbers** | weekly | only when switched on in **Settings > Lookups** |
| **Read RIPE Atlas probes** | weekly | only once **Settings > RIPE Atlas** holds a key |
| **Network card makers** | weekly | only when switched on in **Settings > Ports** |

A run that was missed while the server was off is made up at the next start. A backup is not among the jobs; [backup.md](backup.md) has a timer for it.

## When something does not work

Start with these three:

    systemctl status peerloom
    sudo journalctl -u peerloom -n 50
    curl http://127.0.0.1:8080/healthz

In the interface, the home page lists what needs attention, and **Administration > Background jobs** shows why a job failed. For [samples](sflow.md), [latency](latency.md), [RIPE Atlas](ripe-atlas.md#when-something-does-not-work) and [PTR records](reverse-dns.md#when-something-does-not-work), look into their guides.

| What you see | Cause and remedy |
|---|---|
| `the secret must be 64 hexadecimal characters` in the log | what the message names, `PEERLOOM_SECRET` or the file `secret.key`, does not hold a key. Put the right one back |
| `there is a database but no key` in the log | `secret.key` is missing and a new one was made. Stop the server and put the old file back over it |
| `PEERLOOM_TRUSTED_PROXIES: ... no '/'` | an address without prefix length. Write `198.51.100.4/32` |
| `curl: (7) Failed to connect` | the server does not run, and its log says why, or `PEERLOOM_ADDR` names another address |
| `address already in use` | another program, or a second Peerloom, has the port. Choose another in `PEERLOOM_ADDR` |
| `Failed to load environment files` in `systemctl status` | `/etc/peerloom/peerloom.env` does not exist |
| after signing in, the sign-in page comes back | `PEERLOOM_URL` begins with `https://` but the page was opened over `http://`. Use the address in `PEERLOOM_URL` |
| "Cross-site request refused" when saving | the proxy does not pass on `Host` |
| every sign-in shows the address of the proxy, or API keys with allowed networks are refused | the proxy does not set `X-Forwarded-For`, or its address is missing in `PEERLOOM_TRUSTED_PROXIES` |
| an upload fails with 413 | the limit of the proxy, or of **Settings > Documents** |
| "Too many failed sign-ins" | wait a few minutes, or `sudo peerloom-run user unlock NAME` |
| "Too many requests from this address" at the first attempt | everybody seems to come from one address: the proxy is missing in `PEERLOOM_TRUSTED_PROXIES`. `user unlock` does not help against this |
| "Too many people are signing in right now" | many checks of passwords at once, by people or by somebody who guesses. It passes by itself within a minute |
| `there is no database here` from a command | it was typed without `sudo peerloom-run` in front |
| PeeringDB itself shows an error and does not lead back to Peerloom | it does not know the client ID, or the redirect address in the registration is not exactly the one in **Settings > PeeringDB** |
| "PeeringDB does not accept this site" at sign-in | the client secret is wrong, often because the hash was copied that PeeringDB shows after saving. Set a new secret there and copy it before you save |
| "PeeringDB did not answer as expected" at sign-in | often the server cannot reach `auth.peeringdb.com` on TCP port 443. The log has the reason after `PeeringDB could not be asked` |
| codes for two-step sign-in are refused | the clock of the server is wrong: `timedatectl` |
| "bgpq4 is not installed on the server" at **Refresh IRR lists** | install `bgpq4`, or name its path in `PEERLOOM_BGPQ4` |
| an IRR list is not taken over because it lost most of its entries | the registry may have a fault. If the new list is right: `sudo peerloom-run irr update --asn 64500 --accept-shrink` |
| a switch does not answer | the address, the community, the access list on the switch, or a firewall for UDP 161. `sudo peerloom-run switch poll sw1 --dry-run` reads it and stores nothing |
| a router stays on **Not connected yet** | the update script has not run on its host. See **Set-up** of the router |
| a router shows **No update for a day** | the timer on its host does not run, or its API key has ended: `sudo systemctl start peerloom-router-update` there shows the reason in `sudo journalctl -u peerloom-router-update` |
| a router shows **Update failed** | the reason is on its page. Remove it, then press **Release update lock** if the page offers that. Otherwise the router tries again by itself |
| no traffic graphs | the first value needs two readings, so wait ten minutes. **Traffic > Collection** shows what each switch answered |
