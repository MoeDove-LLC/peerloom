# Backup and restore

`peerloom backup` copies everything Peerloom has stored into a new directory and checks the copy. The server keeps running meanwhile. Commands with `peerloom-run` are explained in [install.md](install.md#commands-on-the-server).

## What belongs together

| In `/var/lib/peerloom` | Content | If it is lost |
|---|---|---|
| `peerloom.db` | all records, accounts, settings, the audit log, waiting mail | everything has to be entered again |
| `files/` | documents, logos, pictures of own pages and files of cross-connects. The records in `peerloom.db` name them | the entries are there, the files are not |
| `secret.key` | the key that opens stored passwords | see below |
| `traffic.db` | the traffic history | the graphs start again. Nothing else depends on it |

A database and the files must be of the same moment, which the command takes care of. **Do not copy the databases with `cp`, `rsync` or a snapshot of single files while the server runs.** Recent changes are in a second file beside each database, and such a copy can be damaged without anybody noticing until it is needed. A snapshot of the whole disk or virtual machine, taken at one moment, is another matter: starting from it is like starting after a power failure, which the databases survive. It contains the key, though, and nobody has checked it.

Outside the data directory, keep a copy of `/etc/peerloom/peerloom.env`. The program itself can be built again, but keep the version you run.

### The key

SNMP communities, MD5 keys, the seeds of two-step sign-in, the password of the mail server, the access key of the member export, the keys, tokens and passwords for PeeringDB, the RIPE database or another registry, RIPE Atlas and Cloudflare, waiting mail and the stored router configurations are encrypted in `peerloom.db`. The key is in `secret.key`, or in `PEERLOOM_SECRET` if you set that.

Whoever has the databases and the key can read all of these. That is why the backup does not contain the key: a stolen backup is then much less harmful. Keep the key in another place, for example in the password manager of your team. It does not change, so once is enough:

    sudo cat /var/lib/peerloom/secret.key

If you set `PEERLOOM_SECRET`, there is no such file, and the key is in `/etc/peerloom/peerloom.env`. That copy then has to be kept apart from the backups as well.

If the key is lost, the records remain, but:

- no switch can be read until its SNMP community is entered again
- no configuration can be generated for route servers with members that use an MD5 key. The routers go on with the one they have
- people with two-step sign-in cannot get in until it is removed for them with `sudo peerloom-run user set-password NAME --remove-second-factor`
- the password of the mail server and every key for PeeringDB, the RIPE database or another registry, RIPE Atlas and Cloudflare have to be entered again. Most of these services show a key only once, so make a new one where you have no copy. Until then, sign-in with PeeringDB, registry objects and measurements stand still, and PTR records stay as they are
- programs that fetch a closed member export with an access key are refused until that key is entered again

At the next start, Peerloom makes a new key and logs `there is a database but no key`.

## Making a backup

Create a place for the backups once. They do not help if they are lost together with the server, so mount a disk of another machine there, or copy each finished backup to one:

    sudo install -d -m 700 -o peerloom -g peerloom /var/backups/peerloom

Then:

    sudo peerloom-run backup /var/backups/peerloom/2026-01-31

    Records of 2026-01-31 03:10:04 UTC, copied by Peerloom dev
      peerloom.db  881 kB, checksum, integrity and foreign keys are right
                   members: 2, people: 1, last entry in the audit log: 2026-01-31T02:51:12Z
      traffic.db   66 kB, checksum, integrity and foreign keys are right
      files        2 of 2 with 3.0 MB, compared with their recorded checksums
      key          not included. Without it, the secrets in this backup cannot be read
                   /var/lib/peerloom/secret.key fits: it opens every stored secret, 1 in all. Keep a copy of it somewhere else
    Backup complete: /var/backups/peerloom/2026-01-31

Look at the numbers of members and people and at the last entry: they show that this is the right installation.

The directory must not exist yet, and the one above it must. A backup never replaces another one. While it is being made, the directory is called `2026-01-31.unfinished-` and a number. Only a copy that was checked gets the final name. If anything goes wrong, the copy is removed, the command says `no backup was made` and ends with status 1. After a power failure or `kill -9`, a directory with `unfinished` in its name can remain; delete it.

`Error: the server has lost or changed uploaded files` is different. The backup was made and is as good as the server, but a file in `files/` is gone or no longer what was uploaded. The lines with `Warning:` name the document and its place, which begins with `files/`. The command ends with status 1 on purpose, so that nothing deletes older backups, which may still have the file. If one does, put it back:

    sudo install -m 600 -o peerloom -g peerloom /var/backups/peerloom/OLDER/PLACE /var/lib/peerloom/PLACE

If none does, delete the document or the cross-connect file in the interface. If many files are missing at once, look first whether a disk is not mounted.

Two options:

- `--without-traffic` leaves out the traffic history, usually the largest part. Where samples are collected it has several gigabytes, and copying and checking them takes some minutes.
- `--with-key` puts the key into the backup. Use it only if the backup is encrypted or stored as safely as the server.

Uploaded files and databases are readable only by the user `peerloom` in the copy too. Keep that when you copy it to another machine, for example with `sudo rsync -a`. The server can be used while a backup is made. Until it is finished, the files ending in `-wal` in the data directory may grow by what is written in that time.

### Every night

`/etc/systemd/system/peerloom-backup.service`:

    [Unit]
    Description=Backup of Peerloom

    [Service]
    Type=oneshot
    User=peerloom
    Group=peerloom
    EnvironmentFile=/etc/peerloom/peerloom.env
    ExecStart=/bin/sh -c 'exec /usr/local/bin/peerloom backup "/var/backups/peerloom/$$(date -u +%%Y-%%m-%%d-%%H%%M)"'
    ExecStartPost=/usr/bin/find /var/backups/peerloom -mindepth 1 -maxdepth 1 -name "20*" -mtime +30 -exec rm -r {} +
    NoNewPrivileges=yes
    ProtectSystem=strict
    ReadWritePaths=/var/lib/peerloom /var/backups/peerloom
    PrivateTmp=yes

`/etc/systemd/system/peerloom-backup.timer`:

    [Unit]
    Description=Backup of Peerloom every night

    [Timer]
    OnCalendar=*-*-* 02:10
    Persistent=true

    [Install]
    WantedBy=timers.target

If your data is not in `/var/lib/peerloom`, change it in `ReadWritePaths=`. Switch the timer on and try the backup at once:

    sudo systemctl daemon-reload
    sudo systemctl enable --now peerloom-backup.timer
    sudo systemctl start peerloom-backup.service
    sudo ls /var/backups/peerloom

The last command shows a directory with the present time. The line `ExecStartPost=` deletes backups that are older than 30 days. It runs only after a backup without any error, so old ones stay when new ones fail or when the server has lost files. Each backup is a whole copy: with a large traffic history, keep fewer of them, or add `--without-traffic` and copy that history more rarely.

Nobody gets a mail when it fails, and `sudo journalctl -u peerloom-backup` has the reason. Let your monitoring look at `systemctl is-failed peerloom-backup.service` or at the age of the newest directory.

## Testing a backup

A backup that nobody has tested is a hope. Do both tests from time to time, best on another machine.

**The quick one** reads everything in the backup and compares it with its checksums. It works on any machine with the program, and changes nothing. `key-from-the-safe` is a file with the key that you put away. Use a root shell, because other accounts may not read the backup:

    sudo -s
    PEERLOOM_SECRET=$(cat key-from-the-safe) peerloom backup --check /mnt/copy/2026-01-31
    exit

It ends with `/mnt/copy/2026-01-31 is complete.` and says that the key fits. That also proves that the key you put away is the right one. On the server itself, `sudo peerloom-run backup --check DIR` uses the key of the server. If the end is `Error:`, the backup is not good, and the message names the file.

**The full one** starts a server on a copy of the backup. Cut it off from the network, or it reads your switches, sends the mail that was waiting when the backup was made, and puts older names into your reverse DNS at Cloudflare:

    sudo cp -aT /var/backups/peerloom/2026-01-31 /var/lib/peerloom-test
    sudo cp -p /var/lib/peerloom/secret.key /var/lib/peerloom-test/
    sudo unshare --net sh -c '
      ip link set lo up
      export PEERLOOM_DATA=/var/lib/peerloom-test PEERLOOM_ADDR=127.0.0.1:8080
      runuser -u peerloom -- /usr/local/bin/peerloom serve & sleep 5
      curl -s http://127.0.0.1:8080/healthz
      curl -s http://127.0.0.1:8080/api/v4/ping
      kill $!; wait'
    sudo rm -r /var/lib/peerloom-test

It logs `listening`, and prints `{"status":"ok"}` and the name of your exchange. `Session terminated` at the end comes from stopping the server. If you use `PEERLOOM_SECRET`, leave out the second line and add the variable to the line with `export`.

## Restoring

First stop the timers of the update script on the route server hosts, `sudo systemctl stop peerloom-router-update.timer`. Otherwise the routers fetch a configuration made from the older records within minutes, and members added since the backup lose their sessions. Stop scripts that fetch a [list for TACACS](device-logins.md#a-list-for-tac_plus) or keep [mailing lists](mailing-lists.md) too: people who were blocked or have left a list since would come back.

Look at the backup, on the server:

    sudo peerloom-run backup --check /var/backups/peerloom/2026-01-31

Only if it ends with `is complete.`:

    sudo systemctl stop peerloom
    sudo mv /var/lib/peerloom /var/lib/peerloom.old
    sudo cp -aT /var/backups/peerloom/2026-01-31 /var/lib/peerloom
    sudo cp -p /var/lib/peerloom.old/secret.key /var/lib/peerloom/
    sudo chown -R peerloom: /var/lib/peerloom
    sudo systemctl start peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz

The answer is `{"status":"ok"}`, and people can sign in as on the day of the backup.

If the old directory is gone, use the key that you put away. Instead of the line with `secret.key`, run this, paste the key, and press Enter and Ctrl+D. With `PEERLOOM_SECRET`, leave the line out:

    sudo sh -c 'umask 077; cat > /var/lib/peerloom/secret.key'

If `/var/lib/peerloom` is a disk of its own, it cannot be renamed. Move what is in it into a new directory on the same disk instead, and copy the backup in with `sudo cp -a /var/backups/peerloom/2026-01-31/. /var/lib/peerloom/`.

Move the whole old directory aside, as above. A `peerloom.db-wal` left beside a restored database belongs to another one and can damage it.

On a new machine, first do the steps of [install.md](install.md) without "The first operator". Then restore as above, with the key from where you keep it.

After the start:

1. What was changed since the backup has to be entered again. If the old database can still be read, its log names the changes, for example with the package `sqlite3`: `sudo sqlite3 /var/lib/peerloom.old/peerloom.db "SELECT at, action, entity, summary FROM audit_log WHERE at > '2026-01-31T03:10' ORDER BY at"`.
2. Mail that was waiting when the backup was made is sent now, even if it was sent already. If Peerloom keeps PTR records at Cloudflare, it soon gives those it knows the names from the backup again. Host names that were changed since are the first thing to enter.
3. Open **Configuration** of each router. **What the next update changes** should list nothing but what you expect. Then start the timers again, `sudo systemctl start peerloom-router-update.timer`, and the scripts you stopped.
4. When all is well, delete `/var/lib/peerloom.old`. Until then it is the only copy of what came after the backup.

A backup can be restored with the version of Peerloom that made it, or a newer one. The first line of `--check` names the version.

**Only the traffic history.** `traffic.db` can be put back alone:

    sudo systemctl stop peerloom
    sudo mv /var/lib/peerloom/traffic.db /var/lib/peerloom/traffic.db.old
    sudo install -m 600 -o peerloom -g peerloom /var/backups/peerloom/2026-01-31/traffic.db /var/lib/peerloom/traffic.db
    sudo systemctl start peerloom

If `traffic.db-wal` or `traffic.db-shm` are still there after the stop, move them aside as well.

## When traffic.db is damaged

The traffic history is worth less than everything else, so a damaged file never keeps the server from working:

- If the damage shows at the start, the server renames the file to `traffic.db.damaged-` with date and time, begins a new history and logs `the traffic history is damaged`.
- If it shows when values are stored, the job **Measure traffic** fails and says so in **Administration > Background jobs**. The server writes an empty file `traffic.db.damage-found`. At the next start it looks through the whole history and puts it aside if it is damaged. So the remedy is `sudo systemctl restart peerloom`.
- Damage in a part that is seldom read shows first when a backup is made. The backup fails and names the two steps, which have the same effect:

      sudo -u peerloom touch /var/lib/peerloom/traffic.db.damage-found
      sudo systemctl restart peerloom

  `--without-traffic` saves everything else in the meantime.

Afterwards you can put back `traffic.db` from a backup, as above. The time since then stays empty.

If `peerloom.db` is damaged, there is no such way out. The server may not start, and a backup ends with `The records are damaged`: stop the server, do not delete any backup, and restore the newest one that passes `--check`.
