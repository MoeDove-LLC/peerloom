# Traffic and BGP sessions from sFlow samples

Switches count what goes through a port, but not where it goes. With sFlow they also send a copy of the head of one frame in a few thousand. From these samples Peerloom works out

- the traffic between any two members, with IPv4 and IPv6 apart,
- the traffic of a member, port or VLAN in one IP version,
- small charts of all members in one IP version, on the whole exchange or in one VLAN,
- who has a BGP session with whom, see [bgp-sessions.md](bgp-sessions.md).

One program next to the receiver of the samples adds them up and sends the result:

    switches --sFlow--> sflowtool --lines--> peerloom read-sflow --HTTPS--> Peerloom

All of this is off until a collector calls: the pages about traffic between members appear in the menu when the first samples have arrived.

## Setting it up

1. Switch on sFlow on the switches, for **incoming frames on the ports of members**, and send the samples to the machine with the collector. Then a frame is sampled in one place only. Switches that cannot leave out core ports are no problem: Peerloom leaves out what came in on a port with the role **Core** or on a core link. Nobody can tell who really sent a sample, so let only the switches reach the port of the collector, UDP 6343 below.
2. Use the same sampling rate on ports of the same speed. A usual start is 1 in 2,000 for 10 Gbit/s and 1 in 10,000 for 100 Gbit/s.
3. Create an API key as an operator in **My account > API keys**. Limit it to the address of the collector. It ends after a year at most, and its owner gets a mail before that.
4. Copy the program `peerloom` to the machine where the samples arrive, as `/usr/local/bin/peerloom`. It needs neither a database nor settings there. Run the reader:

       sflowtool -p 6343 -l | PEERLOOM_API_KEY=... peerloom read-sflow --server https://ixp.example.net

   `--print` instead of `--server` and the address shows the reports and sends nothing, which is the quickest way to see whether samples arrive. Traffic shows up when five minutes are over. `--no-sessions` and `--no-traffic` leave out one of the two.
5. Open **Traffic > Collection** in the interface, and there **Samples (sFlow)**. The page says from which switches samples arrive, how much of the traffic could be placed, and what is wrong with the rest.

To keep it running, store the key in a file that only root can read. Paste it after the second command, and press Enter and Ctrl+D:

    sudo install -d -m 755 /etc/peerloom
    sudo sh -c 'umask 077; cat > /etc/peerloom/sflow.key'

Then write `/etc/systemd/system/peerloom-sflow.service`:

    [Unit]
    Description=Traffic and BGP sessions from sFlow
    After=network-online.target
    Wants=network-online.target

    [Service]
    DynamicUser=yes
    LoadCredential=key:/etc/peerloom/sflow.key
    ExecStart=/bin/sh -c 'sflowtool -p 6343 -l | peerloom read-sflow --server https://ixp.example.net --key-file "$CREDENTIALS_DIRECTORY/key"'
    Restart=always
    RestartSec=10

    [Install]
    WantedBy=multi-user.target

Start it with `sudo systemctl enable --now peerloom-sflow`. `systemctl status peerloom-sflow` says `active (running)`, and the collector appears in the interface.

If another program already receives the samples, let `sflowtool -f` forward a copy to a second port. Several collectors may report, but each switch should send to one of them only, or its traffic counts twice.

## How samples find their port

A sample names the switch, the VLAN tag and two MAC addresses. Peerloom needs to know all of them:

- **The switch**, by the address its samples come from: enter it as management address or loopback of the switch. With a single infrastructure, samples of unknown switches are placed as well, but nobody knows their core ports then, and frames that came in there count twice.
- **The VLAN**, by its tag on the infrastructure of the switch. Two infrastructures may use the same tag.
- **The MAC addresses.** Peerloom uses those that the switches report (the job **Learn MAC addresses**) and, for the rest, those entered at a port. **Settings > Traffic statistics** can limit it to one of the two.

An address that belongs to no port is listed on the page of the samples with the switch port where it came in. Usually a member has a new router: add the address on the page of its port.

Entered addresses are believed as they are. If members may enter them (**Port rules** says so), one of them could enter the address of a member that has none here, and would then see the traffic of that member. Run the job **Learn MAC addresses**, because what a switch reports counts first, or enter the addresses of everybody. Operators get a mail when a member changes its addresses.

Addresses are looked up when a report arrives. What a port had before it was given to somebody else stays with the member who had it then.

## What the numbers mean

- They are **estimates**: the size of each sampled packet times the sampling rate. The pages name the likely error, which follows from the number of samples: about 20 % for 100 samples, 2 % for 10,000. Little traffic can go unnoticed altogether.
- Only IPv4 and IPv6 frames count, and only those from one port of a member to another. The sum over all partners is therefore a little lower than what the switch counts on the port.
- Between two members, **received** and **sent** are meant from the side of the member the page is about. On the pages of ports, members and VLANs, **in** is what the exchange receives, as everywhere.
- Rates are in bits per second, amounts in bytes. The older system showed the totals between members eight times too high, because it wrote "bytes" beside a number of bits. Peerloom shows less, and that is right.
- A period without samples from any switch is a gap, never zero. Where some of the switches were silent, the chart says that its values are too low.

Pairs are kept for 2 days in steps of 5 minutes, 15 days in half hours, 62 days in steps of 2 hours, 400 days by the day, and for good by the day between members as a whole. What a member that has been deleted exchanged with others goes 15 months after its last traffic. [conventions.md](conventions.md#traffic) says how much room that takes.

## Who sees what

**Settings > Traffic statistics > Traffic between members** says who may see the pairs of all members. At first each member sees its own only. Both sides of a pair see it. Private VLANs stay with the members on them, whatever the setting says: sums from samples leave them out for everybody else. Charts of one IP version follow the settings for members and VLANs.

## When something is interrupted

- The reader adds up five minutes by the clock of its machine and then sends them. Keep that clock right, for example with `chrony`: the server ignores periods that end more than a few minutes in the future or more than a day ago.
- While the server cannot be reached, it keeps up to 500,000 rows, in about 100 MB of memory, and sends them later. That is an hour with traffic both ways between 20,000 pairs of ports, and a whole day of most exchanges. Peerloom takes periods of up to 24 hours ago. When there is no more room, the oldest go first. The log of the reader and the page of the samples say how many samples were lost.
- When it is stopped, it sends what it has of the running period, and the next start adds the rest. After a crash the samples of at most five minutes are missing.
- A report that is sent twice, because the answer got lost, counts once.

## Coming from the older system

The daily figures between members come over with `import-legacy`, and so does who may see them. The graphs by IP version are in the RRD files of the older collector: `import-traffic --sflow` reads them, see [traffic-history.md](traffic-history.md#how). The files and the collector are not touched. Both collectors can run side by side: forward the samples with `sflowtool -f`. The addresses `/admin/api/v4/sflow-db-mapper/learned-macs` and `configured-macs`, which the older one asks, are still answered.

Links to the older pages about traffic between two members lead to the new ones. The graph addresses `/grapher/p2p`, `/grapher/multip2p`, `/grapher/vlaninterface` and `/grapher/vlan` answer as before, with `type=png`, `json`, `log`, `svg` or `csv`, but not `rrd`.

## The call

Any other collector can report traffic with an operator's API key:

    POST /admin/api/v4/sflow/traffic
    Authorization: Bearer <key>

    {"run": "f3k9x2", "end": "2026-01-01T12:05:00Z", "portion": 1, "last": true, "agents": ["198.51.100.10"], "lost": 0,
     "rows": [{"agent": "198.51.100.10", "port": 17, "vlan": 10, "src": "001122334455", "dst": "66778899aabb", "proto": 4, "bytes": 6144000, "packets": 4096, "samples": 1}]}

| Field | Meaning |
|---|---|
| `run` | any text of up to 64 characters that the collector chooses when it starts |
| `end` | end of the period: a multiple of five minutes, up to 24 hours ago |
| `portion` | a number from 1 that the run has not used for this period yet. A portion with the same `run`, `end` and number counts once |
| `last` | this was the last portion of the period, so sums can be made |
| `agents` | every switch that was heard in the period, also those without traffic |
| `lost` | samples that were dropped since the call before |
| `rows` | at most 5000, and 1 MB in one call. `port` is the interface number where the frames came in, `vlan` the tag, `proto` 4 or 6. `bytes` and `packets` stand for all frames, not only for the sampled ones |

Portions of one period are added up. A call without `run` and rows only says that the collector is there.

The answer counts samples:

    {"accepted": 120, "ignored": 3, "reasons": {"unknown_mac": 3}, "repeated": false}

| Reason | Meaning |
|---|---|
| `invalid` | a MAC address, a number or the switch address makes no sense |
| `time` | the period is older than a day or in the future |
| `unknown_agent` | there are several infrastructures, and no switch has this address |
| `unknown_vlan` | the tag belongs to no VLAN of the infrastructure, or there is none and the addresses do not tell |
| `unknown_mac` | one of the addresses belongs to no port on this VLAN |
| `core_port` | the frame came in from another switch and has been counted there |
| `group` | the frame is for several receivers |
| `same_port` | both addresses are on one port |
