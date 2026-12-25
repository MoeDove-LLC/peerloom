# Registry objects, names of AS numbers, and other exchanges

This guide is about what Peerloom writes to routing registries and what it reads from others. All of it is off until somebody sets it up: Peerloom asks nobody before that.

## Objects in the RIPE database

An exchange usually has a few objects that name its members: an AS set of everybody who is connected, one of the members at the route servers, and the `aut-num` objects of its own AS numbers with an import and an export line for each member. Peerloom writes the lines about members from its records. The other lines, such as `mnt-by`, are typed once.

### Setting it up

1. In the RIPE database, sign in with an account of RIPE NCC Access that may change the objects, and create an API key for it.
2. Open **Administration > Settings > Registry objects**, switch on **Allow this server to use the RIPE database**, and enter the key. A key is stored sealed and goes to `rest.db.ripe.net` only. Peerloom takes it as RIPE shows it, or as a pair `name:secret`.
3. Open **Administration > Registry objects > Add registry object**. **Begin with** has the usual five objects. If the object exists already, enter its name and press **Take over from the registry**: its lines are filled in, except those that Peerloom writes (`members`, `import` and `export`). If one of those names a network that is no member here, such as an upstream, type it yourself; the comparison in the next step shows what would be missing. If the page says that the registry keeps some lines to itself, add those yourself.
4. Save. The page of the object shows the text that would go out and what it would change in the registry. Nothing has been sent yet.
5. Press **Send** when it is right. If the registry does not have the object yet, the button creates it. The RIPE database creates new AS sets only below an AS number, such as `AS64500:AS-MEMBERS`.

To try all this without touching real objects, choose **RIPE test database**. It has accounts, keys and objects of its own.

### What is in the text

- Members stand there by their AS set, or by their AS number if they have none. For **IPv6** that is the IPv6 set, then the other one. A set name that no registry would take, such as one that ends in a hyphen, is replaced by the AS number, and the page names the member: one bad name would keep the whole object out.
- **Connected members** have a port in service. **Members at the route servers** also have the route server session switched on, and are not suspended.
- AS numbers of the exchange's own routers are left out, and so are those you enter yourself. Two members with the same set give one line.
- Names behind a `#` keep only the letters that registries store. A name in Chinese is left out.
- **One pair for each session with a route server** is for the `aut-num` of the route servers: each line names the address of the member and that of the route server, by the same rules as the generated configuration. Routers in quarantine are not in it.

### Sending changes by itself

With **Send changes by itself, once a day** the job **Send registry objects** sends an object after it has changed. It waits for a person

- until somebody has sent the object once,
- when no member is in it,
- when two or more members and over a quarter of them are gone since the registry last took it,
- when the registry does not have the object any more.

The job then counts as failed, so the home page shows it, and the page of the object says why. "Changed" always means changed since the registry last accepted the object. Looking at it changes nothing. When the answer of the registry was lost on the way, the object counts as not sent, and goes out again. While access to the registry is switched off or has no key, nothing goes out, and the result of the job says so.

### Other registries, by mail

For registries that take objects by mail, enter their address in **Settings > Registry objects** and choose **Another registry, by mail** in the form of the object. The mail contains the object and nothing else. If you enter a password there, it becomes the first line; Peerloom never shows it, not even in the list of outgoing mail. "Accepted" means here that the mail server has taken the mail. Whether the registry has taken the object is in its answer, which goes to the address under **Answers of that registry go to**. There is one address for all objects that go by mail. When a newer text goes out, a mail with an older one that still waits or has failed is cancelled, so that it cannot arrive later and undo the change.

### On the command line

    sudo peerloom-run registry list
    sudo peerloom-run registry show AS64500:AS-MEMBERS
    sudo peerloom-run registry diff --registry AS64500:AS-MEMBERS
    sudo peerloom-run registry send AS64500:AS-MEMBERS

`show` prints only the object. `diff` ends with status 1 when there are differences; without `--registry` it compares with what the registry last accepted. `send` sends only what has changed, and refuses a list that is empty or has suddenly become short unless you add `--force`. `--create` creates the object.

## Names of AS numbers

With **Settings > Lookups > Fetch names of AS numbers every week**, Peerloom fetches a list from `https://bgp.tools/asns.csv` and shows the names in **ASN and prefix lookup**, in the paths of the looking glass, for filtered routes and in the IRR lists. bgp.tools asks for a contact address. It is sent only if you enter one. A list that cannot be read, or that has lost more than half of its names since the last time, is not used: the names stay as they were, and the job says why.

A server without access to the Internet can read the list from a file, which always takes the place of the stored names. Any file will do that has a line for each AS number, after a first line that begins with `asn,name,class,cc`:

    asn,name,class,cc
    AS64500,"Example Net",Eyeball,IE

    sudo peerloom-run registry names /root/asns.csv

## Whois

With **Settings > Lookups > Allow whois questions about prefixes**, the page **ASN and prefix lookup** has a button that asks a whois server about a prefix, `bgp.tools` unless you enter another one. The answer is kept for half a day, a failure is not. Each person may let 30 questions a minute go out.

## Addresses for scripts

They take the session of a browser or an API key, as in the older system.

| Address | Answer |
|---|---|
| `GET /api/v4/aut-num/{asn}` | four lines with number, name, class and country, or JSON with `?format=json`, which also names the member with this number. 404 with the code `asn_unknown` for a number without a name, and `as_names_off` while no names are stored |
| `GET /api/v4/prefix-whois/{prefix}[/{mask}]` | the answer of the whois server as text. 503 with the code `whois_off` while that is switched off, 502 when the server does not answer |

## Comparing with other exchanges

**Peering > Compare exchanges** shows which networks are at another exchange, at yours, or at both, and with how much capacity. Most exchanges publish the list of their members as an IX-F member export. Add one with its address; the form knows some. A file can be about several exchanges: **Read the file** shows them, and you choose one.

Peerloom reads the file when you open the comparison and the last copy is older than an hour, or when you press **Read again**. If it cannot be read, the page says why and shows the last copy, or nothing if there never was one. A redirect is followed only from `https://` to the same host; otherwise the page names the new address, and you enter it yourself. The CSV file has the website and the contacts that the other exchange publishes.
