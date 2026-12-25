# Traffic history of the older system

`peerloom import-traffic` reads the files in which MRTG kept the traffic graphs of the older system, IXP Manager, and puts them before Peerloom's own values. After that the graphs go on where they were: the exchange, infrastructures, facilities, switches, members, ports and core links, in bits, packets, broadcasts, errors and discards.

The files are only read. What Peerloom measured itself always stays as it is. The server can keep running, and the command can be repeated: what is there already is not added twice.

## When

On the day of the move. MRTG keeps values of five minutes for two days, half hours for two weeks, two hours for two months and days for two years. Whatever is older than that when you copy the files comes over in the longer periods only.

1. Import the database with `import-legacy`, see [upgrade.md](upgrade.md). The names of the files are made of the numbers of members and ports, and the import keeps those. A Peerloom that was set up by hand has other numbers, so the command refuses to work there. It also refuses where the import ran with a version that did not know this command yet.
2. Start Peerloom and wait until **Traffic > Collection** shows values for the switches, which takes about ten minutes. Leave MRTG running until then.
3. Copy the files and run the command as below.

If you copied the files earlier, a gap remains between their end and Peerloom's first values. Copy them once more and repeat the command to fill it.

## How

The older system calls the directory `GRAPHER_BACKEND_MRTG_LOGDIR` in its `.env`; the report of `import-legacy` names it. It has `ixp`, `infras` and `members` in it. Copy it to this server and let Peerloom read it:

    sudo install -d -m 700 /srv/old-mrtg
    sudo rsync -a old.example.net:/srv/mrtg/ /srv/old-mrtg/
    sudo chown -R peerloom: /srv/old-mrtg

Look first, then import:

    sudo peerloom-run import-traffic --mrtg /srv/old-mrtg --dry-run
    sudo peerloom-run import-traffic --mrtg /srv/old-mrtg

It takes a few minutes for an exchange with 500 ports. **Traffic > Collection** then says how far the history goes back, and below each graph stands up to when its values come from the older system.

If the older system also measured the traffic between members from sFlow samples, copy that directory too. It is called `GRAPHER_BACKEND_SFLOW_ROOT` and has `ipv4` and `ipv6` in it:

    sudo peerloom-run import-traffic --sflow /srv/old-sflow --dry-run

This brings the graphs by IP version of members, VLANs and the VLANs of a port, and what each two members exchanged on each day. Delete the copies afterwards.

## Reading the report

The table counts files, series and new values, and says from when the oldest value is. A series is one line of graphs, such as those of one port. Below stands what was left out:

| Reason | Meaning |
|---|---|
| `names a record that is gone` | the member, port or switch was deleted in the older system or since the move |
| `is about a port that belonged to another member then` | nobody gets this part, not even operators, because the present holder of the port must not see the traffic of the one before. The graph of the former member as a whole has it |
| `holds no values` | the port was never in use |
| `was written by a kind of computer whose layout is not known`, or cut off | the file is a copy of the memory of the machine that wrote it. On that machine run `rrdtool dump FILE.rrd > FILE.xml`, copy the result beside the file and repeat the command |
| `is the graph of a trunk` | trunks were set up by hand in a file of the older system. Core links have taken their place |
| `holds several VLANs with the same tag together` | the older collector added up VLANs of different infrastructures when they had the same tag |

`Nothing was new for ... series` means that they were imported before, or that Peerloom's own values reach back as far as the files do.

## What is different

- **Days** begin at midnight UTC, in the files as in Peerloom.
- **The day of the move** holds what both measured, even if you import a few days later.
- **Packets**: MRTG counted only those with a single receiver. Peerloom also counts broadcasts and multicast, so its line begins a little higher.
- **Sums**: the older system counted ports in quarantine as traffic of the exchange. Peerloom does not.
- **Older days in detail**: a day three weeks ago is shown in steps of two hours, because MRTG kept nothing shorter. Peerloom keeps its own half hours for two months.
- **Totals of older days**: for days more than two months before the copy, the files hold only an average and do not say how much of the day was measured. The total then counts the whole day, as in the older system.
- **Log files**: MRTG without RRDtool wrote zeros for the time before a port was measured. They are left out.
- **Members by IP version**: for a member with several VLANs, the highest value of a longer period is one that certainly occurred. There may have been a higher one, because the files do not say which VLANs were busy at the same moment.
- **Pairs of members** come over by the day. For shorter periods and by VLAN their graphs begin with the first samples that arrive here.

The tables `traffic_daily` and `traffic_daily_phys_ints` of the older database are not used. Their rows cover the 33 hours before two at night and not a day, so a peak stands in two of them and sums over several days count some hours twice. The files hold the exact days. If the files are lost, keep the database for these figures.

The history takes about 250 KB for each series at first, and less than a third of that once its short periods have grown too old to be kept.
