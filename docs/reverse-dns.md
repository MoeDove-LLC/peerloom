# Reverse DNS

Every address on a VLAN can have a host name, entered with the port. Peerloom brings these names into the DNS in one of two ways:

- It keeps the PTR records in the reverse zones that the exchange has at Cloudflare. This guide is mostly about that.
- Name servers of your own fetch the lines for a zone file, as they did from the older system. See [With BIND instead](#with-bind-instead).

Both use the same names. A name that cannot stand in the DNS, such as one with an underscore, is left out by both.

## Setting it up at Cloudflare

1. **Add the reverse zones.** In the dashboard of Cloudflare, add a domain and enter the name of the reverse zone:

   | Addresses | Zone |
   |---|---|
   | `192.0.2.0/24` | `2.0.192.in-addr.arpa` |
   | `198.51.100.0/23` | two zones, `100.51.198.in-addr.arpa` and `101.51.198.in-addr.arpa` |
   | `2001:db8:1::/48` | `1.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa` |

   A larger zone that holds the addresses works too. The page **Administration > Reverse DNS** names the zones that are missing.
2. **Let the registry lead there.** Cloudflare shows two name servers for each zone. Enter them where the address space comes from: as a `domain` object at RIPE and APNIC, in the account at ARIN. Until then the zone is *pending* at Cloudflare, and nobody asks it. You can go on with the next steps before that, and change the delegation once all records are there.
3. **Make a token.** In the dashboard, **My Profile > API Tokens > Create Token > Create Custom Token**, or under **Manage Account** for a token that belongs to the account instead of a person:

   | | |
   |---|---|
   | Permissions | Zone, Zone, Read |
   | | Zone, DNS, Edit |
   | Zone Resources | Include, Specific zone: each reverse zone, and nothing else |

   The global API key does not work here, and could do far more than is needed.

## Setting it up in Peerloom

Open **Administration > Reverse DNS**.

1. Enter the token. It is stored encrypted and goes to `api.cloudflare.com` only. After saving, Peerloom tests it and says what is missing. The test changes nothing.
2. The table lists the subnets of all VLANs with their zones. Press **Switch on** for one. Peerloom looks at the zone and shows what would be added and what is there already. Nothing happens before you confirm. If a zone was added at Cloudflare a moment ago, press **Look for zones again** first.

Host names are entered on the page of a port, under **VLANs and addresses**. An address without one gets no record.

From then on it goes by itself. When a host name, an address or a port changes, or a member leaves, the record follows within about a minute. Every six hours everything is compared once more.

The server needs a way to `api.cloudflare.com` on TCP port 443. It uses the proxy named in `HTTPS_PROXY`, if there is one.

## What Peerloom touches, and what it never does

It looks only at PTR records for addresses in the subnets that are switched on. It changes and deletes only records that it made itself or was told to take over. The ones it made have the comment `Peerloom`.

| State | What it means |
|---|---|
| In step | the host name and the record are the same. A record that was there already is taken over as it is |
| Waiting | a change is on its way |
| Failed | the reason stands beside it |
| Conflict | somebody else keeps a record with another name for this address. It stays until you decide, for one or for all that are shown |
| Left as it is | you decided for the record of the other. If its name changes, you are asked again |
| Unknown here | a record for an address without a host name here. Peerloom never deletes it |

If somebody changes or deletes one of our records at Cloudflare, the next comparison puts it right.

**Many deletions wait for an answer.** When a run would delete more than ten records, and they are more than a fifth of those in the subnet, it does everything else and asks first. The question is on this page and on the home page.

**When you switch a subnet off**, you choose whether the records stay or go. When a VLAN is deleted or gets another subnet, its old records are removed in the same way as others.

**Two VLANs with the same addresses**, such as a peering VLAN and the one for quarantine, cannot both be switched on. Switch on the peering VLAN. If two of them get the same addresses later, the one that was switched on first goes on. The records of the other stay as they are until you switch one off or give it another subnet.

**Only one server should hold the token.** A copy of Peerloom, started from a backup to try something, takes the records for its own and sets them to its own host names. Cut such a copy off from the network, see [backup.md](backup.md#testing-a-backup).

## When something does not work

| What you see | What to do |
|---|---|
| Cloudflare does not know this token | Copy it again. It is shown only once, so make a new one if it is lost |
| The token may not see zones, or not change records | Edit the token at Cloudflare. It keeps its value |
| A zone is missing | Add it at Cloudflare, and to the zones of the token |
| The zone waits for the delegation | Enter the name servers of Cloudflare at the registry, see above. Check with `dig +trace -x 192.0.2.1` |
| The zone holds as many records as its plan allows | Free zones hold about 200. Delete records that nobody needs, or choose a larger plan for the zone. Records that are there already stay in step |
| Cloudflare asks for a pause | Nothing. The next run goes on by itself. All programs that use the same account share the limit |
| Cloudflare cannot be reached | Check the way out from the server: `curl -I https://api.cloudflare.com`. Records stay as they are meanwhile |
| This host name cannot stand in the DNS | Use letters, digits and hyphens only |
| The stored token cannot be read any more | The secret key of the server was changed. Enter the token again |

After a restore from a [backup](backup.md) the records go back to the host names of the backup. Records made since then for addresses without a name in the backup are listed as unknown and stay. Enter the host names again, and they are taken over.

On the server:

    sudo peerloom-run ptr status    # what the last comparison found
    sudo peerloom-run ptr diff      # compare now, change nothing
    sudo peerloom-run ptr sync      # bring everything in step

`diff` and `sync` end with exit status 1 when something is not in step.

## Limits

- Zones below a /24, as RFC 2317 describes them, are not supported. A smaller subnet needs the zone of the whole /24 at Cloudflare.
- Only addresses on the VLANs of the exchange get records. Routers, switches and other hosts keep those you make by hand, and Peerloom lists them as unknown.

## With BIND instead

Without Cloudflare, name servers fetch the lines for a zone from Peerloom with the API key of an operator:

    curl -fsS -H "X-IXP-Manager-API-Key: ..." https://ixp.example.net/admin/api/v4/dns/arpa/1/4/bind -o ptr.new

`1` is the number of the VLAN, from the address of its page, and `4` or `6` the IP version. The answer holds PTR records only. Include it in a zone file that has your own SOA and NS records, and count the serial number up when it has changed:

    $INCLUDE /etc/bind/ptr.inc

A template of your own can write the whole zone instead, see [templates.md](templates.md#a-whole-zone-for-reverse-dns).
