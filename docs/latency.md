# Measuring latency

Peerloom shows how fast the addresses of members answer to ping, and how many requests get lost. A machine with an address in the peering LAN sends the pings: this can be the server itself or another one. No other program is needed.

    peerloom measure-latency --ping--> addresses of members
              |
              +--HTTPS--> Peerloom

If you have a Smokeping and want to keep it, read [the last part](#keeping-a-smokeping).

## Setting it up

1. Create an API key as an operator in **My account > API keys**. Limit it to the address of the measuring machine. It ends after a year at most, and its owner gets a mail before that.
2. Copy the program `peerloom` to the machine, as `/usr/local/bin/peerloom`. It needs neither a database nor settings there.
3. Store the key in a file that only root can read. Paste it after the second command, and press Enter and Ctrl+D:

       sudo install -d -m 755 /etc/peerloom
       sudo sh -c 'umask 077; cat > /etc/peerloom/latency.key'

4. Let programs without privileges send pings. Many systems allow it already; `cat /proc/sys/net/ipv4/ping_group_range` then shows `0 2147483647`. Otherwise:

       echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-ping.conf
       sudo sysctl -p /etc/sysctl.d/60-ping.conf

   The setting counts for IPv6 as well.
5. Try it. This measures once, takes half a minute, shows a table and reports nothing:

       sudo peerloom measure-latency --server https://ixp.example.net --key-file /etc/peerloom/latency.key --print

6. Write `/etc/systemd/system/peerloom-latency.service`:

       [Unit]
       Description=Latency of the peering LAN
       After=network-online.target
       Wants=network-online.target

       [Service]
       DynamicUser=yes
       LoadCredential=key:/etc/peerloom/latency.key
       ExecStart=/bin/sh -c 'exec peerloom measure-latency --server https://ixp.example.net --key-file "$CREDENTIALS_DIRECTORY/key"'
       Restart=always
       RestartSec=10

       [Install]
       WantedBy=multi-user.target

   Start it with `sudo systemctl enable --now peerloom-latency`.
7. Open **Traffic > Latency**. After five to ten minutes it lists every address, the worst first, and the machine that measures.

Addresses in networks that the machine has no address in are left out, because a router on the way would be measured as well. Run the program once in each LAN that is on its own. If two machines measure the same address, the first report for each five minutes counts.

## What is measured

| | |
|---|---|
| Which addresses | those of ports with a connected link, where the IP version is on and **Monitor with ping** is on for it. Addresses in private VLANs are left out, and so are those of members that are suspended or have left |
| How often | 20 requests to each address in every five minutes, one every 14 seconds. Requests to different addresses are spread evenly: with 500 addresses the machine sends 36 small packets a second |
| When a request is lost | when there is no answer within three seconds |
| What is stored | fastest, median and slowest answer, requests sent and answered. Five minutes are kept for 14 days, half hours for two months, two hours for 13 months and days for good. After five years that is about 0.4 MB for each address in `traffic.db` |
| By which clock | that of the server. The clock of the measuring machine may be wrong |

A gap in a chart means that nothing was measured. An address that did not answer at all has no line, but a red bar over the whole height below the chart.

Routers answer pings when they have time for it. Single slow or lost answers mean little; look for changes that stay.

A LAN with more than about 1000 addresses of one IP version is too large for the table of neighbours that Linux has by default. The program then writes "some requests could not be sent" into its log. Raise the limit on the measuring machine:

    printf 'net.ipv4.neigh.default.gc_thresh3 = 8192\nnet.ipv6.neigh.default.gc_thresh3 = 8192\n' | sudo tee /etc/sysctl.d/61-neighbours.conf
    sudo sysctl -p /etc/sysctl.d/61-neighbours.conf

While the server cannot be reached, the program keeps a day of results and sends them later. They are lost when the program is restarted in the meantime. It ends with an error when the server refuses the key.

## Who may see it

**Administration > Settings > Traffic statistics** decides: by default each member sees the latency of its own ports, on the page of the port, and operators see everything. If it is open to others, they find it under the traffic of a member once they choose a port.

`/grapher/latency?id=...&protocol=ipv4&period=3hours` gives a picture for other pages. `id` is the number of the VLAN interface, as in the older system; `period` is `3hours`, `30hours`, `10days` or `1year`. `type` can also be `svg`, `json`, `log` or `csv`.

## The calls

Another program can measure instead. It needs an operator's API key:

    GET /admin/api/v4/latency/targets

    {"now": 1767268800, "targets": [{"id": 12, "family": 4, "address": "192.0.2.1", "name": "Example Net", "vlan": "Peering LAN"}]}

    POST /admin/api/v4/latency/results

    {"time": 1767268800, "host": "probe1", "elsewhere": 0, "results": [{"id": 12, "family": 4, "address": "192.0.2.1", "sent": 20, "received": 19, "lowest": 0.21, "median": 0.34, "highest": 2.9}]}

`time` is the end of the five minutes in Unix seconds and has to be a multiple of 300. Times are milliseconds. Leave an address out if you did not measure it; `"received": 0` says that it did not answer. The answer counts what was taken:

    {"accepted": 1, "ignored": 0, "reasons": {}}

| Reason | Meaning |
|---|---|
| `invalid` | the numbers make no sense |
| `time` | older than two days, or in the future |
| `unknown_address` | the port has another address now, or none |
| `former_holder` | the address belonged to somebody else during these five minutes |
| `not_measured_here` | the address is not among the targets any more |

## Keeping a Smokeping

`/admin/api/v4/grapher/config?backend=smokeping&vlanid=2&protocol=ipv4` still gives the targets of a VLAN, with the parameters `probe`, `level` and `template` as before. On the server, `sudo peerloom-run smokeping-config --vlan 2 --protocol ipv4` prints the same. Members, VLANs and ports kept their numbers when they were imported, so the files of Smokeping go on.

Enter the address of your Smokeping under **Administration > Settings > Traffic statistics**. If a LAN has one of its own, enter it in the form of that VLAN. The pages of ports then show its pictures for addresses that Peerloom has no values of, and `/grapher/latency` passes them on. The server fetches them, so Smokeping need not be open to members.

The pictures are looked for at `infra_<number>.vlan_<number>.vlanint_<number>_ipv4`. As before, you write the two upper levels into the targets of Smokeping yourself, with the numbers of the infrastructure and the VLAN, and include the files below them:

    + infra_1
    menu = First infrastructure

    ++ vlan_2
    menu = Peering LAN
    @include targets-vlan2-ipv4.cfg
    @include targets-vlan2-ipv6.cfg

Each address begins with `+++`, one level below the VLAN. `level` is for other structures.
