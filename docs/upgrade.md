# Moving from an older installation, and updating Peerloom

The first and longest part is about replacing the older system, IXP Manager. The last section, [Updating Peerloom](#updating-peerloom), is about a newer version of Peerloom itself.

Names from the interface are in **bold**, and `>` leads from the group in the menu to the page and the part of the page. Commands with `peerloom-run` are explained in [install.md](install.md#commands-on-the-server).

## How the move goes

`peerloom import-legacy` reads the older MySQL or MariaDB database in one consistent snapshot and fills an empty Peerloom. It never writes to the older system, which can stay in use. Either everything is stored or nothing is.

So there is no need to switch in one night:

1. Prepare both sides.
2. Try the import with `--dry-run`, read the report, correct the older records, and repeat until nothing in the report surprises you.
3. Import for good. From then on, make changes only in Peerloom: what is entered in the older system afterwards does not come over, and there is no second import into a used database. Bring the traffic history over on the same day.
4. Go through the settings, then let people in.
5. Move the route servers, one at a time.
6. Keep the older system, switched off, until you are sure.

Until a router is moved, it takes its configuration from the older system, so leave that running with its scheduled tasks. A member or port that you add in Peerloom in the meantime reaches only the routers that have moved. The import itself changes nothing for members.

## Before the move

**Update the older system to its latest release.** The import knows that database layout. When tables or columns are missing, it says which and stops.

**Bring the routers to BIRD 2.14 or newer, or to BIRD 3, while the older system still generates their configuration.** Peerloom writes no configuration for BIRD 1. `bird --version` on each host shows what runs there.

**Set up the new server** with [install.md](install.md), up to "First steps in the interface". Leave out "The first operator", since your operators come with the data. Give it a temporary name such as `new.ixp.example.net`.

**Create an account that may only read** in the older database. `ixp` stands for its name, which is `DB_DATABASE` in the older `.env`:

    CREATE USER 'peerloom'@'127.0.0.1' IDENTIFIED BY 'a long password';
    GRANT SELECT ON ixp.* TO 'peerloom'@'127.0.0.1';

This is for a tunnel, which works also when the database listens only on its own machine. Open it on the new server in a second terminal, and leave it open until the import is done:

    ssh -N -L 127.0.0.1:3307:127.0.0.1:3306 old.example.net

It prints nothing. The database is now at `127.0.0.1:3307`, and sees the connection come from its own machine. To connect directly instead, create the account for the address of the new server, `'peerloom'@'198.51.100.5'`, and turn on TLS by naming the certificate authority with `--tls-ca`.

**Copy the files of the older installation** to the new server: the directory `storage`, the directory `public/logos` if members had logos, and the file `.env`, all from the top directory of the older installation. `rsync` has to be installed on both machines, and the account you use on the old one has to be allowed to read both.

    sudo install -d -m 700 /srv/old-ixp
    sudo rsync -a old.example.net:/srv/ixp/storage old.example.net:/srv/ixp/.env /srv/old-ixp/
    sudo rsync -aR old.example.net:/srv/ixp/./public/logos /srv/old-ixp/
    sudo chown -R peerloom: /srv/old-ixp

`sudo ls -A /srv/old-ixp` shows `.env`, `storage` and `public`. The `.env` file holds passwords. Peerloom uses only the settings that are named under "What does not come over". The report names others by their name, never with their value. Delete the copy after the move.

If `.env` has a line `VIEW_SKIN` with a name, your exchange has files of its own that changed the older system. Copy them as well, so that texts, links and pages can come over and the report can name each other file with what does its work here. `sudo ls -A /srv/old-ixp` then also shows `resources`:

    sudo rsync -aR old.example.net:/srv/ixp/./resources/skins /srv/old-ixp/
    sudo chown -R peerloom: /srv/old-ixp

## The trial run

Type the address of the database so that its password appears neither in the shell history nor in the list of processes:

    sudo -s
    read -rs PEERLOOM_LEGACY_DSN; export PEERLOOM_LEGACY_DSN

Paste `peerloom:a long password@tcp(127.0.0.1:3307)/ixp` and press Enter; nothing is shown. The form is `user:password@tcp(host:port)/database`, or `user:password@unix(/run/mysqld/mysqld.sock)/database` for a socket. In the same shell:

    peerloom-run import-legacy --files /srv/old-ixp --dry-run | tee /root/import-report.txt

The report begins with `Dry run, nothing was kept.` The run does everything the real one does, in a temporary directory that is deleted at the end.

`--files` names the copied directory. Without it, documents, logos and files of cross-connects are skipped, and none of the older settings come over.

`--timezone` names the time zone in which the older system wrote its times, for example `--timezone Europe/Dublin`. Leave it out if the copied `.env` sets `APP_TIMEZONE`. The report says under "Notes" which zone was used. If it says "assumed", check it: a wrong zone shifts every time by hours. The zone of the database server does not matter if you read from the server that the older system itself uses. If you load a backup of the database into another server and import from there, that server needs the same time zone as the first one. Otherwise the times of the audit log, of notes and of downloads are off by the difference.

If the run ends with `Error:` instead, nothing was kept, and the message says what to do:

| Message | Remedy |
|---|---|
| `this database cannot be imported; it lacks ...` | wrong database name, or the older system is not on its latest release |
| `nothing was imported, because these records need a decision` | the records are listed. Correct them in the older system: a VLAN tag that is no number from 1 to 4094, one address on two VLAN interfaces, two users with one username, a two-step sign-in that cannot be read |
| `none of the ... files the database names was found` | `--files` names the wrong directory |
| `does not look like the older installation` | the directory has no `storage` in it, or the copy is not complete: `app`, `files` or `docstore` should be in there |
| `the Peerloom database already holds data` | the import needs an empty one, see "Importing for good" |
| `Access denied for user` | the password, or the account was created for another address than the one the connection comes from. The message names the address the database sees. If it ends with `to database ...`, the name of the database is wrong, or `GRANT` named another one |

## Reading the report

**The table** has a line for each table of the older database. Read is always Written plus Skipped. Compare the numbers of members (`cust`), users, ports (`virtualinterface`) and addresses with what you expect.

**Skipped, and why** lists rows that did not come over, with the reason and their numbers in the older system. Usual ones are expired API keys, `everyone signs in again`, and leftovers that belong to nothing. If the reason is a missing file, look for it in the older system before you go on.

**Changed on the way** lists rows that came over with a change. Read all of them. These matter most:

- `grants exchange-wide rights through an ordinary member`: this person can do everything. Is that right?
- `route-server client without a decision on IRR filtering` and `route-server client with IRR filtering switched off`: the route servers accept every prefix from this member, as before. Switch the filter on at its port.
- `MD5 key is longer than 80 bytes`: the session is left out, see "MD5 keys" below
- `MD5 key holds a character BIRD cannot read`: no configuration can be generated for its routers until the key is changed
- `handle changed`: the router has a new handle, which its script has to use
- `shared its number with another port of the panel; moved to the end`: two ports of a patch panel had one number, so one of them has another now. Look at the panel and correct the number at the port before the next letter of authority goes out, or the letter names a place where the cable is not
- `line breaks or control characters in username were replaced by spaces`: this person signs in with the new spelling. Tell them
- `lists source addresses, which the older system ignored`: this API key now works only from there

**Columns that held data but have no counterpart** names what was entered but has no place in Peerloom. If you need it, keep the older database.

**Notes** holds facts about the whole import, such as the time zone and AS numbers that belong to several members.

**Older settings that were set and have no counterpart** names lines of the older `.env` and says what applies instead. What needs no decision, such as the older database or its cache, is not listed.

**Files of your own that changed the older system, and what does their work here** is there when `.env` names a skin. It says of each file whether it came over, and where to write again what did not.

**Route-server rules act in their written order from now on. These results change** is explained in the next section.

**To do after the import** is your list. Keep the report; it is not stored in Peerloom. "Settings, Exchange" in its texts is a part of **Administration > Settings**. "Administration, Own templates" and the like are pages of their own in that group of the menu.

## Route-server rules whose effect changes

Members can tell the route servers whom to announce their routes to, whom to accept routes from, and where to prepend. The older system promised that the first matching rule decides, but did something else: rules for announcing piled up whatever their order, prepends for receiving added up, and routers without large communities ignored rules for announcing.

Peerloom does what was promised: the first matching rule decides, in both directions and on every router. The same rules can therefore have another result. The import works out both for every pair of members on every route server and lists each difference:

    HEAnet, Peering LAN 1 IPv4, all other prefixes to PCH DNS, AS112: passed before, blocked now (rs1-lan1-ipv4)

This says: routes of HEAnet reached PCH DNS and AS112 through the router `rs1-lan1-ipv4` until now, and will not from the moment that router loads its configuration from Peerloom.

Send each member on the list its lines before you move the first router. Whoever wants the former result changes the order or the action of the rules in **Routing > Filter rules**. If the section is missing from the report, no rule changes its effect.

## Importing for good

Stop changing things in the older system. Then, in the same root shell as before:

    systemctl stop peerloom
    peerloom-run import-legacy --files /srv/old-ixp | tee /root/import-report.txt

The report begins with `Imported database`. Compare it with the last trial run.

If you imported into this server before, or created an operator with `init`, the data directory is not empty and the import refuses. Put it aside first; everything entered there is then gone from the new installation:

    mv /var/lib/peerloom /var/lib/peerloom.trial
    install -d -m 700 -o peerloom -g peerloom /var/lib/peerloom

Then run the import again.

Save `/var/lib/peerloom/secret.key` in another place now, see [backup.md](backup.md). Then start the server and close the root shell:

    systemctl start peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz
    exit

Answer: `{"status":"ok"}`.

From this moment Peerloom reads the switches over SNMP and asks the routing registries for all lists again. Both can happen next to the older system. It sends no mail yet.

Sign in with your username and password from the older system. It is refused if it has fewer than 12 characters or is easy to guess, see "Old passwords" below. In that case, or if yours is lost, or if the report says that no operator can sign in with a password, set a new one:

    sudo peerloom-run user set-password NAME

Bring the older traffic graphs over on the same day, as [traffic-history.md](traffic-history.md) says. MRTG keeps values of five minutes for two days only.

## Settings to go through first

Do this on the day of the import, before you give members the address.

| Where | Why |
|---|---|
| **Settings > Data retention** | Records older than these limits are deleted every night: 24 months for the audit log, 6 months for sign-ins and repeated downloads. If your history reaches further back, the import sets the limits to 0, which keeps everything, and the report says so. Choose how long you want, or have, to keep it |
| **Settings > Exchange** | names, contacts and time zone, if no `.env` was read. **Language of letters and mail** is English at first. Visitors and members find the support and billing contacts at `/pages/support`; write a page with the address `support` in **Own pages** if they should read something else. The logo of the exchange is not fetched from its older address: upload it at the end of the page |
| **Settings > Member export**, **Members** and **Peering** | who sees the member export, the member directory and the peering matrix without an account. What the older `.env` kept closed stays closed, with the access key and the fields, members and AS numbers it left out. **Without that file, all three are open to everybody** |
| **Routing settings > What members may use**, **Settings > Peering** and **Documents** | whether members set their own filter rules, see which of their routes are filtered, and use the looking glass, the peering manager and documents. What the older `.env` had switched off is off here, too. Filter rules, filtered routes and the looking glass were off there unless told otherwise, so they usually are after an import, and the report says so. The same goes when no `.env` was read. Once the looking glass is open, **Settings** of each router says who may use it |
| **Settings > Sign-in rules** | who has to use two-step sign-in. Taken over if your `.env` names it. If it does not, nobody has to until you switch it on, although the older system demanded it from everybody by default. People who had it keep it, with the same app. If your `.env` had switched it off, nobody was asked for a code, so older set-ups stay behind. The report names the people, who can set it up again |
| **Settings > PeeringDB** | a key or an address for PeeringDB in the `.env` comes over, and lookups are then switched on. Otherwise they are off until you allow them. Sign-in with PeeringDB stays on if your `.env` had it on, with the client ID, the client secret and the role for new people, see below |
| **Settings > PeeringDB** and **Members**: the daily checks | which members are listed in PeeringDB and take part in MANRS. The older system asked both every night. Here nobody is asked until you allow it. Until then members keep the marks they came with, and their pages say so |
| **Settings > Members**, **Members have a logo** | logos were off in the older system unless its `.env` said otherwise, and stay off then. The report counts those that came over. See [logos-and-pages.md](logos-and-pages.md) |
| **Settings > Ports** | who at a member may change its MAC addresses, see below |
| **Routing settings** | RPKI validators, prefix limits and the default source for IRR data |
| **Settings > Traffic statistics** | graphs of the exchange need an account now, unless your `.env` said otherwise. If you keep MRTG, its directory and the kind of its files, see [mrtg.md](mrtg.md), and if you keep a Smokeping, its address, see [latency.md](latency.md#keeping-a-smokeping) |
| **Registry objects** and **Settings > Registry objects** | the key for the RIPE database, and the mail address and password for a registry, come over from the `.env`. The objects themselves were files, which are not read: add each one, with **Take over from the registry** for the lines you had typed there, compare it, send it once, and then remove `rir:generate-object` from cron. See [registry.md](registry.md) |
| **Settings > Lookups** | names of AS numbers come over. The older system fetched them every week and asked `bgp.tools` about prefixes; here both are off until you switch them on. A whois server that your `.env` names comes over and stays on |
| **Settings > RIPE Atlas** | a key in the `.env` comes over, and with it Peerloom asks once a week which members have probes. Nothing is measured before an operator starts it. Remove the key if you do not want that, see [ripe-atlas.md](ripe-atlas.md) |
| **Notices and links** | texts and links that your skin had put on pages and into the menu. The texts are switched off and the links are for operators only until you have looked at them, see [notices-and-links.md](notices-and-links.md#coming-from-the-older-system) |
| **Own templates** | lines for BIRD from your own files are here, switched off. Read them, and switch on what is still right. The other files are in the report. See [templates.md](templates.md#coming-from-the-older-system) |
| **Mail server** | not taken over. It has to work before you give people the address: those whose password is refused get their link by mail. Read "New mails" below before you set it |

All of them are in the group **Administration**.

### Old passwords

Passwords come over, but a password that breaks the rules here opens no session: one with fewer than 12 characters, or one that is easy to guess, such as a name or a row of the same letters. Peerloom can only see that when somebody signs in, because it stores no readable passwords. The person reads that a new password is needed and gets a link for choosing one by mail, which works for 12 hours. So set up the mail server before members get the address.

Whoever gets no mail needs a link from you: **Members > People**, the person, **Send password link**. Without a mail server, the link is shown there, for you to pass on. On the server, `sudo peerloom-run user set-password NAME` works at any time, also for the first operator.

### Who may change MAC addresses

The older system had one switch, which let every user of a member change its MAC addresses. Peerloom knows **Nobody**, **Managers** and **Everyone with an account**. The import sets **Everyone with an account** if the switch was on, which is what it meant, and leaves **Nobody** otherwise. **Managers** is probably what you want: **Settings > Ports > Who at a member may change its MAC addresses**. How many addresses a member may have comes over as well.

### Sign-in with PeeringDB

The report says whether it is on. The connections between people and their accounts at PeeringDB come over, and so does what each of them has access to. As before, no code is asked for after a sign-in with PeeringDB.

The registration at PeeringDB stays valid if Peerloom gets the host name of the older system, because the redirect address is the same: `https://NAME/auth/login/peeringdb/callback`. With another name, add the address that **Settings > PeeringDB** shows to the registration, or nobody can sign in this way. That also goes for a trial under another name.

People who only ever signed in with PeeringDB have a password that the older system made up and never showed. Whoever needs a password, for example to change their username, chooses one with **Forgot your password?** on the sign-in page or under **My account > Security**, for which the mail server has to be set.

[install.md](install.md#sign-in-with-peeringdb) describes the rest.

### RPKI validators

The validators come from `IXP_RPKI_RTR1_HOST` and `IXP_RPKI_RTR2_HOST` in `.env`. If a router has **Check RPKI** switched on and none is known, no configuration can be generated for it. Enter them in **Routing settings > RPKI**. The routers connect to them, not the Peerloom server. While no validator answers, routes count as unknown and are not refused for RPKI.

Leave RPKI as it was during the move. Changing **Check RPKI** resets every session of the router once, because all routes have to be read again.

### MD5 keys

Linux takes MD5 keys of up to 80 bytes. With a longer one, BIRD 2 leaves the session down, and BIRD 3 crashes and takes every other session with it. Peerloom therefore writes such sessions with `disabled yes`. The page of the router and the page of the port name them. Agree on a new key with the member and enter it at the port, before you move the router.

### Signing in to switches

The older system could give a TACACS server the password with which people signed in there, and let other programs read application passwords from its database. Peerloom does neither. Before you point such a server at Peerloom:

1. Each operator makes a password in **My account > Application passwords** and marks it **For network devices**, or marks one that came over. Only `bcrypt` can be marked: the page says so where a password came over in another form.
2. Tell everybody that switches ask for this password from then on, and no longer for the one of the older system.
3. Fetch the list once by hand and compare the names. The address, the parameters and the text are the same as before. Whoever is missing is named in a comment, and an incomplete list gets status 422 instead of a file that locks people out.
4. Change the address and the key in your script, and keep a session open on one switch until you have signed in to another.

Application passwords came over with their hashes, their last day and the uses of the last 90 days, but only those of people who are operators. Programs that read them with SQL have to call an address instead. [device-logins.md](device-logins.md) has examples for RADIUS and TACACS.

### Mailing lists

Who joined which list came over from the preferences of people, and so did who did not. For each name found there, Peerloom has a list that is called by that name. The rest stood in `config/mailinglists.php`, which is not read: enter names, descriptions, addresses and archives in **Administration > Mailing lists**, and whether associate members may join. Delete lists that are no longer in use.

Then replace the script on the server of Mailman by the one from that page. The older one brought people on a list and never off it. So the first run may remove people who had said no long ago, and people who may not sign in any more. Run it with `-n` first: it names them and changes nothing. Whoever wants to join from now on does so in **My account**. See [mailing-lists.md](mailing-lists.md).

### New mails

Once a mail server is set, Peerloom sends notices that staff may not know from the older system:

| Notice | Goes to |
|---|---|
| a switch stops answering, and answers again | all operators |
| IRR updates fail, and work again | all operators |
| a colleague writes, changes or deletes a note on a member | each operator, as chosen in **My account > Mail about notes**. The choice made in the older system came over |
| a colleague shares a note with a member | the managers of that member. Switched off together with the line above |
| a member changes its billing details | the billing address of the exchange |
| a member changes MAC addresses | all operators |

Each can be switched off, or sent to another address, in **Administration > Settings > Notifications**. Addresses for alerts, billing changes, notes and MAC addresses that the older `.env` named are entered there already. Do that before you enter the mail server: until then nothing is sent or kept for later. Mail that people need, such as links for passwords and warnings about their own account or API keys, cannot be switched off there.

### Reports about traffic

The older system sent reports about ports and traffic when somebody had added its commands to cron. The import cannot see those entries, and the reports are off here at first. **Traffic > Reports** shows what each of them says now. Its **Settings** choose the day and hour at the exchange, the addresses and the limits, and no mail goes out when there is nothing to say.

| Older command | Report | What is different |
|---|---|---|
| `grapher:email-port-utilisations` | **Full ports** | the same figures as **Traffic > Port utilisation**: agreed limits below the speed count, a single full link of several counts, and core links are included. It covers a day or a week, depending on how often it comes |
| `grapher:email-ports-with-counts` | **Errors and discards** | names the port and not only the member, with the count of the time before |
| `grapher:email-traffic-deltas` | **Unusual changes** | compares with the same weekday of up to 12 weeks before, and leaves out changes below 100 Mbit/s unless you choose another limit. A member needs 4 earlier weeks of values, so the first entries come after a month. A day of which more than a tenth was not measured is not compared, because the average of the busy hours alone would look unusual |

If you would rather keep cron, replace the older commands on the new server. Without an address the report is printed:

    sudo peerloom-run report full noc@example.net --threshold 80
    sudo peerloom-run report errors noc@example.net --discards
    sudo peerloom-run report changes noc@example.net --stddev 1.5

Start `report changes` ten minutes after midnight UTC or later: it is about the last whole day in UTC, whose values are summed up then. The server waits for that by itself.

## What does not come over

- **Traffic history**, unless you bring it over in a step of its own: `peerloom import-traffic` reads the files of MRTG and of the older sFlow collector, see [traffic-history.md](traffic-history.md).
- **Traffic between members in steps shorter than a day.** The daily figures and who may see them come over. The rest begins when a collector sends samples to Peerloom, see [sflow.md](sflow.md#coming-from-the-older-system). It can run beside the older one.
- **History of latency.** It stays in your Smokeping. Peerloom shows its pictures, or measures by itself from now on, see [latency.md](latency.md).
- **Sessions.** Everybody signs in again, once.
- **Weather maps.** Enter those of `config/ixp_tools.php` again under **Administration > External maps**, see [maps.md](maps.md#coming-from-the-older-system). Peerloom also draws a map of its own.
- **Settings in `.env`** other than: the names and contacts of the exchange, time zone, RPKI validators, prefix limits, transit AS numbers, whether members may change MAC addresses and how many, numbers of LAGs, required host names, interface types read from switches, whether resellers pay for their customers (if reseller mode was on), addresses for notices, the key and address for PeeringDB, the key for RIPE Atlas, who has to use two-step sign-in, sign-in with PeeringDB, access to the RIPE database or another registry and the whois server for prefixes, directory and file format of MRTG, the address of a Smokeping, who sees graphs, latency and the traffic between members, the peering matrix, the looking glass, the member directory and the member export, what the export leaves out, how long changes of filter rules take, whether members have logos and how transparent these have to be, which functions members have, and whether application passwords were switched off. The report names others that were set and matter.
- **Pages you wrote yourself**, if there is code in them, as in most. Write them again in **Administration > Own pages** under the same address, and older links lead there. Pages without code come over with the skin, and only operators see them at first. See [logos-and-pages.md](logos-and-pages.md#pages-of-your-own).
- **Files that changed the older system** (`VIEW_SKIN`). They are programs and cannot run here. The report names each and says what does its work now, and [templates.md](templates.md#coming-from-the-older-system) shows how to write it again. It also names routers with a template of their own: compare their configuration with the one here before you move them.
- **Some switches.** The audit log and the history of sign-ins cannot be switched off, only shortened under **Settings > Data retention**. Console servers and equipment are on pages that only operators see, and have no switch.
- **Tables Peerloom has no place for**, for example ones you added yourself. The report lists each with its number of rows.
- **Expired and very short API keys**, and keys whose owner acts for no member.
- **Application passwords** that ran out more than four weeks ago, or whose owner is no operator any more.
- **When records such as switches, racks and contacts were created and last changed.** The audit log came over and says it for as far as it reaches.

Keep a copy of the older database. After the move it is the only place for all this.

## What changes for members

Something like this belongs in the announcement:

- The address stays the same, if you keep the name. Usernames and two-step sign-in stay as they are, and most passwords. Everybody has to sign in once more.
- Passwords with fewer than 12 characters, and those that are easy to guess, have to be replaced at the first sign-in. The link for it comes by mail, so the address in your account has to be right.
- Links to the sign-in page, to member pages, to documents, to graphs, to the looking glass and to the check of a cross-connect letter still work.
- Letters of authority that were not used yet stay valid. Their time counts from the day of the move.
- Rules for the route servers act in their written order. Whoever is affected has been told separately.
- Each BGP session with a route server is reset once, on the day that router moves. The dates are announced beforehand.
- The amounts of traffic between two members are an eighth of what the older pages showed. Those took bits for bytes.
- The peering manager shows who a member peers with only if a collector for sFlow reports to Peerloom, see [sflow.md](sflow.md).
- The home page and the page of a port show the state of a member's BGP sessions with the routers of the exchange, as far as those can be asked. Resellers see there who connects through them.
- Within a member, only managers can show the MD5 keys of its sessions, and the log says who looked. The older page showed them to everybody with an account of the member.
- What members could not use before, such as filter rules of their own, stays closed until you open it, see "Settings to go through first".

## What changes for scripts

Peerloom answers the addresses that router hosts, monitoring, collectors, name servers and other exchanges' tools use, with the same header `X-IXP-Manager-API-Key`. Go through your scripts for these points:

- **Addresses for operators exist only under `/admin/api/v4`.** `/api/v4/router/gen-config/...` and the like answer 404. [removed-addresses.md](removed-addresses.md) lists what is gone and what to use instead, and answers that differ.
- **Existing keys keep working**, but a key without an expiry date now ends 12 months after the import, and a new one lasts for a year at most. Its owner gets a mail beforehand, once a mail server is set. The end is shown in **My account > API keys**. Then put a new key into the script, or into `/etc/peerloom/api-key` on a router host.
- **A key belongs to one member and one role.** If its owner acts for several members, the key uses the one selected last in the older system. The report names such keys.
- **Allowed addresses count now.** The older system stored them and did not check.
- **The key goes into a header.** `?apikey=` in the address is not read.
- **A script that updates MRTG gets its next configuration from Peerloom** as soon as the address leads here. Read [mrtg.md](mrtg.md) before that day, so that MRTG goes on with its files and does not begin new ones.
- **Name servers fetch the lines for reverse DNS as before.** If your reverse zones are at Cloudflare, Peerloom can keep the records there itself, see [reverse-dns.md](reverse-dns.md).

To find the scripts, look for `/api/v4/`, `/apiv1/` and `/grapher/` in the access log of the older web server. Then try each address against the new server:

    curl -i -H "X-IXP-Manager-API-Key: KEY" https://new.ixp.example.net/admin/api/v4/router/updated

`200` and a list of routers means that key, role and address are right.

## Changing the address over

When you are satisfied, give the new server the public name of the older one. Links in mails sent earlier and on printed letters contain it.

1. Point the name in DNS to the new server and set up its certificate in the reverse proxy.
2. Set `PEERLOOM_URL` in `/etc/peerloom/peerloom.env` to the final address.
3. `sudo systemctl restart peerloom`
4. `curl https://ixp.example.net/api/v4/ping` shows the final address as `url`.

Router hosts that still run the script of the older system would now ask Peerloom for their configuration. Stop their timers or cron entries before you change the name, or move the routers first with the temporary name and correct `PEERLOOM_URL` in `/etc/peerloom/router-update.conf` on each host afterwards.

## One router at a time

Until now nothing on the route servers has changed. **Routing > Routers** says **With the older system** beside each of them, and the home page lists those that are left. Choose a quiet hour and a router whose members have a session with a second one that stays as it is. Announce it: the first configuration from Peerloom resets each session of that router once, because its tables and filters are new.

### Before you touch the host

Open the router in **Routing > Routers**.

1. **Settings**: is **Software** right, and **Version** filled in? A router that was listed with BIRD 1 has to be changed to **BIRD 2** or **BIRD 3** after the upgrade; until then it says **Kept by hand** and has no configuration. **Paired with** names the second router of the pair. Paired routers never update at the same time.
2. **Configuration**: under **Complete config** you see the number of sessions and the whole text, with the MD5 keys hidden. Every member you expect has a session. A warning about MD5 keys that are too long would be at the top of the page.
3. **Routing > IRR lists**: members with IRR filtering have fresh lists. With an empty list, the route server accepts nothing from them.

Then try the configuration on the router host without loading it. This needs an API key, which you create in **My account > API keys** as an operator, with the address of the host under **Allowed networks**. Work in a root shell (`sudo -s`), because the file holds MD5 keys:

    umask 077
    curl -fsS -H "X-IXP-Manager-API-Key: KEY" https://ixp.example.net/admin/api/v4/router/gen-config/rs2-lan1-ipv4 > /root/new.conf && bird -p -c /root/new.conf && echo fine

`fine` at the end means that this BIRD accepts it. Lines above it that say `Missing authentication option, assuming MD5` are harmless and go away once **Version** is filled in. `error: 401` means that the key is wrong, has ended, or may not be used from this host. Delete the file afterwards. The tab **Configuration** of the router now says that a newer config was fetched and not confirmed; the first run changes that.

To look at a configuration without a key and without the page taking note of it, print it on the Peerloom server: `sudo peerloom-run router config rs2-lan1-ipv4`.

### On the host

Stay in the root shell. Stop the older script for this router, and only for this one: remove its line from cron or its handle from the timer. Two scripts would load their configurations in turn.

Write down the present state:

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols > /root/before.txt
    grep -c Established /root/before.txt

Put the configuration that BIRD runs now aside, under a name that no script uses. The first line changes nothing and names the file; the second copies it, here with the path the older system usually has:

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl configure check
    cp -p /usr/local/etc/bird/bird-rs2-lan1-ipv4.conf /usr/local/etc/bird/older-rs2-lan1-ipv4.conf

The tab **Set-up** of the router holds the commands to install the update script, with your address and handle filled in: a directory, the API key in a file only root can read, the script itself, its settings, a first run and a timer. Do steps 1 to 4 now. Step 5 is the first run, and before it, check two things in `/etc/peerloom/router-update.conf`:

- `RUN_DIR` has to be the directory where the control socket of the running BIRD is, named `bird-HANDLE.ctl`. Then the script takes over the BIRD that runs. If it finds no socket there, it starts a BIRD of its own. That one cannot listen while the first has the address, so the script stops it again and reports that the new configuration did not load. Then correct `RUN_DIR`, press **Release update lock** on the page of the router and run the script again. `/run/bird` and `/var/run/bird` are the same directory on most systems.
- `CONF_DIR` should be another directory than the older script used, so that its files stay as they are.

On a host that has just got BIRD from a package, the package may run a BIRD of its own with `/etc/bird/bird.conf`. It is not needed: `sudo systemctl disable --now bird`.

If the handle was changed by the import, the names of socket and log follow the new handle. In that case stop the older BIRD of this router right before the first run.

Now step 5, the first run:

    sudo peerloom-router-update rs2-lan1-ipv4

It says `rs2-lan1-ipv4: updated`. What it does, in this order: it takes an update lock, which the paired router respects; fetches the configuration; lets BIRD check it; loads it; makes sure that BIRD keeps running; waits up to 90 seconds for the sessions that were up before; and confirms. The configuration that BIRD had before is kept beside the new one as `bird-HANDLE.conf.old`. After this first run that is the one of the older system, but only until the next change: then it is an earlier one of Peerloom. If BIRD refuses the new configuration, does not survive it, or cannot listen on its address, the old one is loaded again, the reason is shown on the page of the router, and the lock stays.

### Check the sessions

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols | grep -c Established
    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols | grep BGP | grep -v Established

The first number should be that of `before.txt`. The second command lists sessions that are down; compare them with `before.txt`, since some were down before. Then look at routes, not only at sessions:

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show route count

If a member has a session but no routes, look at its IRR list, and at **Routing > Filtered routes** if Bird's Eye runs on the host. Ask one or two members whether they see what they expect.

When all is well, do step 6 of **Set-up**, the timer. The page of the router said **With the older system** before the first run and now says **Up to date**. This proves that the router took its configuration from Peerloom, but not that the timer works: look at **Last update** again after a quarter of an hour, when it has to show a new time. Only then go on with the next router, and leave the partner of this one for another day if you can.

A second handle on the same host needs only its name added to the line `ExecStart=` of `peerloom-router-update.service`, followed by `sudo systemctl daemon-reload`.

## The way back

**A single router.** The older configuration is still on the host, and going back resets the sessions once more:

    sudo systemctl disable --now peerloom-router-update.timer
    sudo birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl 'configure "/usr/local/etc/bird/older-rs2-lan1-ipv4.conf"'

The first line is needed only if you did step 6 already. Without it, the timer would load Peerloom's configuration again within minutes, or after the next restart of the host. If the host has other routers that stay with Peerloom, take only this handle out of `ExecStart=` instead.

The second line names the copy you made before the first run. Do not use `bird-HANDLE.conf.old` for this: after the second change it holds a configuration of Peerloom. BIRD answers `Reconfigured` or `Reconfiguration in progress`. Then switch the older script on again; the older system must be reachable for it. Press **Pause updates** on the page of the router and give the reason: Peerloom cannot know that the router went back, and would go on saying that it is up to date.

When you return to Peerloom later, press **Resume updates** and run the script once with `-f`. Without it, it compares only files, finds its own unchanged and says `already current` while BIRD still runs the older configuration:

    sudo peerloom-router-update -f rs2-lan1-ipv4

Afterwards switch the timer on again: `sudo systemctl enable --now peerloom-router-update.timer`.

**Everything.** The import did not change the older system. Start its scheduled tasks again, give it back its name in DNS, and return the routers as above. It needs HTTPS under that name, even if it had none before: browsers that have opened Peerloom there use nothing else for a year. What was changed in Peerloom since the import is not in it: look through **Administration > Audit log** and enter it again by hand. This is easy after a day and hard after a month, so decide early.

## Afterwards

    sudo rm -r /srv/old-ixp

Remove the database account for reading and `/var/lib/peerloom.trial` if there is one. Set up [backups](backup.md). Turn on RPKI, if you want it and had not, one router at a time, with the same check of the sessions.

## Updating Peerloom

A new version is a new program. Its database is brought up to date at the first start, in one transaction for each step.

    sudo peerloom-run backup /var/backups/peerloom/before-update-$(date +%F)

`/var/backups/peerloom` is made in [backup.md](backup.md#making-a-backup). Go on only if the last line begins with `Backup complete`:

    sudo cp -p /usr/local/bin/peerloom /usr/local/bin/peerloom.before
    sudo install -m 755 peerloom /usr/local/bin/peerloom
    sudo systemctl restart peerloom
    curl -s --retry 60 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz

The last command answers `{"status":"ok"}`, and `peerloom --version` shows the new version. `sudo journalctl -u peerloom` has a line `database migrated` if the database was changed. The interface is away for a few seconds, or for some minutes when a version converts the traffic history and this takes several gigabytes. Route servers are not affected. Work that a job had begun is ended and made up later.

Afterwards look at the tab **Configuration** of a route server: **What the next update changes** shows whether the new version writes something else. If so, stop the timers on all route servers but one, and watch that one first.

Compare `deploy/peerloom.service` with your copy in `/etc/systemd/system`, and look into [removed-addresses.md](removed-addresses.md) if scripts use the API. The update script on the router hosts is part of the program too. The tab **Set-up** offers the present one; install it again when it has changed:

    curl -s -H "X-IXP-Manager-API-Key: KEY" https://ixp.example.net/admin/api/v4/router/update-script | diff - /usr/local/sbin/peerloom-router-update && echo same

**Back to the former version.** If the log said `database migrated`, the older program does not fit the database any more, and does not notice. Put back the program and the backup together:

    sudo install -m 755 /usr/local/bin/peerloom.before /usr/local/bin/peerloom

and follow "Restoring" in [backup.md](backup.md#restoring) with the backup from before the update. Without that line in the log, the program alone is enough.
