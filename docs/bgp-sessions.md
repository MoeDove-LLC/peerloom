# Finding BGP sessions in sFlow samples

Peerloom learns who peers with whom from the traffic itself: whoever exchanges packets on TCP port 179 has a BGP session.
The peering matrix and the peering lists use one shared table of these sessions. Without reports they can only show who uses the route servers, and they say so.

    switches --sFlow--> sflowtool --lines--> peerloom read-sflow --HTTPS--> Peerloom

## Setting it up

1. Mark the VLANs that should be followed: **Show in the peering matrix** or **Show in the peering manager** in the form of the VLAN.
2. Connect a collector as [sflow.md](sflow.md#setting-it-up) says. The same program measures the traffic between members; `--no-traffic` leaves that out.
3. Open **Peering > BGP session data** in the interface. It lists each collector with its last call and says why samples were ignored.

## What counts

The reader looks at the comma-separated lines of `sflowtool -l` and keeps a sample when it is TCP over IPv4 or IPv6, uses port 179 on either side, and has ACK set without SYN, RST or FIN.
An attempt to connect proves nothing, so it is left out.

The server keeps a report when members hold both addresses on the same followed VLAN. Each pair of addresses is one row with the first and last time it was seen, whichever side was sampled.
Changing the holder of an address deletes what was seen of it, and reports about packets from before the change are ignored. A daily job removes sessions after twice the look-back time, and never before 60 days.

Samples are few: at 1 in 10,000 packets it takes hours until a quiet session shows up. That is why the look-back time is 28 days by default. Change it in **Administration > Settings > Peering**.

## The call

Any other collector can report sessions with an operator's API key:

    POST /admin/api/v4/sflow/bgp-sessions
    Authorization: Bearer <key>

    [{"src": "192.0.2.1", "dst": "192.0.2.2", "proto": 4, "vlan": 10, "agent": "198.51.100.10", "seen_at": "2026-01-01T12:00:00Z", "count": 3}]

Only `src` and `dst` are required. `proto` is 4 or 6, `vlan` the tag on the sample, `agent` the switch that took it. `seen_at` may be up to a day old. One call holds at most 5000 entries and 1 MB.
An empty list is allowed and only says that the collector is alive. That counts once the collector has delivered something usable.

The answer counts what was taken:

    {"accepted": 1, "ignored": 2, "reasons": {"router": 1, "unknown_address": 1}}

| Reason | Meaning |
|---|---|
| `invalid` | not two addresses of one family, or another value makes no sense |
| `time` | older than a day, or in the future |
| `unknown_address` | an address that is not in the address list |
| `unassigned_address` | an address that no port holds |
| `router` | a session with a route server or another router of the exchange |
| `different_vlans` | the two addresses are on different VLANs |
| `former_holder` | the packets are older than the time when one of the addresses got its present holder |
| `vlan_not_followed` | the VLAN is in neither the matrix nor the peering manager |
| `same_member` | both addresses belong to one member |
| `ambiguous` | the pair exists on several VLANs and the tag does not tell which |
