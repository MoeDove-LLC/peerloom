# 备份与恢复

`peerloom backup` 把 Peerloom 保存的全部内容复制到一个新目录，并检查这份副本，期间服务可以照常运行。`peerloom-run` 的用法见 [install.md](install.md#在服务器上执行命令)。

## 哪些内容必须放在一起

| `/var/lib/peerloom` 中 | 内容 | 丢失后的影响 |
|---|---|---|
| `peerloom.db` | 所有业务数据、账号、设置、审计日志、待发邮件 | 全部要重新录入 |
| `files/` | 文档、标志、自建页面的图片和跳线文件，`peerloom.db` 中的记录指向它们 | 条目还在，文件没有了 |
| `secret.key` | 解开已保存密码所用的密钥 | 见下文 |
| `traffic.db` | 流量历史 | 流量图从头开始，不影响其他内容 |

数据库和文件必须是同一时刻的，备份命令会保证这一点。**服务运行时，不要用 `cp`、`rsync` 或单个文件的快照复制数据库。** 最近的改动保存在每个数据库旁边的另一个文件里，这样复制出来的副本可能已经损坏，而且往往到要用时才发现。整块磁盘或整台虚拟机在同一时刻的快照不同：从快照启动就像断电后重启，数据库能够承受。但快照里包含密钥，而且没有经过检查。

数据目录之外，还要保存一份 `/etc/peerloom/peerloom.env`。程序本身可以重新编译，但最好保留正在使用的版本。

### 密钥

`peerloom.db` 中的 SNMP 团体名、MD5 密钥、两步验证的种子、邮件服务器密码、会员导出的访问密钥，用于 PeeringDB、RIPE 数据库或其他注册库、RIPE Atlas 和 Cloudflare 的密钥、令牌和密码，以及待发邮件和路由器配置记录都是加密的。密钥在 `secret.key` 里；如果设置了 `PEERLOOM_SECRET`，则以它为准。

同时拿到数据库和密钥的人，能读出上面的全部内容。所以备份里不包含密钥，这样即使备份泄露，危害也小得多。请把密钥另存到别处，例如团队的密码管理器。密钥不会变，保存一次就够：

    sudo cat /var/lib/peerloom/secret.key

如果设置了 `PEERLOOM_SECRET`，就没有这个文件，密钥在 `/etc/peerloom/peerloom.env` 里，这份文件的副本也就不能和备份放在一起。

如果密钥丢失，业务数据还在，但是：

- 重新填写 SNMP 团体名之前，无法读取任何交换机
- 只要有会员使用 MD5 密钥，对应的路由服务器就无法生成配置，路由器会继续使用现有配置
- 开启了两步验证的人无法登录，需要用 `sudo peerloom-run user set-password 用户名 --remove-second-factor` 逐个解除
- 邮件服务器密码，以及用于 PeeringDB、RIPE 数据库或其他注册库、RIPE Atlas 和 Cloudflare 的密钥都要重新填写。这些服务大多只显示一次密钥，没有另外保存时需要在那里新建。在此之前，用 PeeringDB 登录、注册库对象和路径测量都会停下来，PTR 记录保持不变
- 会员导出不公开、靠访问密钥读取时，重新填写密钥之前，外部程序都会被拒绝

下次启动时，Peerloom 会生成新的密钥，并在日志中写入 `there is a database but no key`。

## 创建备份

先建一个存放备份的目录。备份和服务器一起丢失就没有意义，所以请在这里挂载另一台机器的磁盘，或者把每次完成的备份再复制到别的机器：

    sudo install -d -m 700 -o peerloom -g peerloom /var/backups/peerloom

然后：

    sudo peerloom-run backup /var/backups/peerloom/2026-01-31

    Records of 2026-01-31 03:10:04 UTC, copied by Peerloom dev
      peerloom.db  881 kB, checksum, integrity and foreign keys are right
                   members: 2, people: 1, last entry in the audit log: 2026-01-31T02:51:12Z
      traffic.db   66 kB, checksum, integrity and foreign keys are right
      files        2 of 2 with 3.0 MB, compared with their recorded checksums
      key          not included. Without it, the secrets in this backup cannot be read
                   /var/lib/peerloom/secret.key fits: it opens every stored secret, 1 in all. Keep a copy of it somewhere else
    Backup complete: /var/backups/peerloom/2026-01-31

请看一下会员数（members）、用户数（people）和最后一条日志的时间，它们能说明备份的是不是正确的系统。

目标目录不能已经存在，它的上级目录则必须存在。备份从不覆盖以前的备份。制作期间，目录名是 `2026-01-31.unfinished-` 加一个数字，检查通过后才改成最终名称。任何一步出错，副本都会被删除，命令显示 `no backup was made` 并以状态 1 结束。如果中途断电或被 `kill -9` 结束，可能会留下名称中带 `unfinished` 的目录，删除即可。

`Error: the server has lost or changed uploaded files` 是另一种情况：备份已经做好，与服务器的现状一致，但 `files/` 中有文件丢失，或内容与上传时不同。`Warning:` 开头的行会写明是哪个文档，以及它的位置（以 `files/` 开头）。命令有意以状态 1 结束，以免有脚本随后删除旧备份，因为那里可能还有这个文件。如果在旧备份中找到了，就放回原处：

    sudo install -m 600 -o peerloom -g peerloom /var/backups/peerloom/旧备份/位置 /var/lib/peerloom/位置

如果哪里都找不到，就在界面中删除这个文档或跳线文件。如果一下子少了很多文件，请先检查是不是有磁盘没有挂载。

两个选项：

- `--without-traffic`：不备份流量历史，它通常占用的空间最大。采集 sFlow 采样时，流量历史会有几个 GB，复制和检查需要几分钟。
- `--with-key`：把密钥也放进备份。只有当备份经过加密，或存放得和服务器一样安全时才使用。

副本中的文件和数据库同样只有 `peerloom` 用户能读取。复制到其他机器时请保持这些权限，例如使用 `sudo rsync -a`。备份期间服务可以照常使用，只是在备份结束之前，数据目录里以 `-wal` 结尾的文件会随着新写入的数据变大。

### 每晚自动备份

`/etc/systemd/system/peerloom-backup.service`：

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

`/etc/systemd/system/peerloom-backup.timer`：

    [Unit]
    Description=Backup of Peerloom every night

    [Timer]
    OnCalendar=*-*-* 02:10
    Persistent=true

    [Install]
    WantedBy=timers.target

如果数据不在 `/var/lib/peerloom`，请修改 `ReadWritePaths=`。启用定时任务，并立即试一次备份：

    sudo systemctl daemon-reload
    sudo systemctl enable --now peerloom-backup.timer
    sudo systemctl start peerloom-backup.service
    sudo ls /var/backups/peerloom

最后一条命令应显示以当前时间（UTC）命名的目录。`ExecStartPost=` 一行会删除 30 天以前的备份，它只在备份没有任何错误时执行，所以新备份失败，或服务器丢失了文件时，旧备份不会被删除。每份备份都是完整的副本：流量历史较大时，可以少保留几份，或加上 `--without-traffic`，流量历史则隔较长时间单独备份一次。

备份失败时不会有邮件通知，原因可以在 `sudo journalctl -u peerloom-backup` 中查看。请让监控系统检查 `systemctl is-failed peerloom-backup.service`，或检查最新目录的时间。

## 验证备份

没有验证过的备份靠不住。请定期做下面两种检查，最好在另一台机器上进行。

**快速检查**会读取备份的全部内容并核对校验和。任何装有 Peerloom 程序的机器都能执行，不会修改任何内容。其中 `key-from-the-safe` 是另外保存的密钥文件。其他账号无权读取备份，所以请使用 root shell：

    sudo -s
    PEERLOOM_SECRET=$(cat key-from-the-safe) peerloom backup --check /mnt/copy/2026-01-31
    exit

正常时最后一行是 `/mnt/copy/2026-01-31 is complete.`，并说明密钥与备份相符，这也证明你另外保存的密钥是对的。在服务器本机上，`sudo peerloom-run backup --check 目录` 会使用服务器的密钥。如果最后显示 `Error:`，说明备份有问题，提示里会写明是哪个文件。

**完整检查**是用备份的副本启动一个服务。必须断开它的网络，否则它会去读取你的交换机，把备份时还在等待的邮件发出去，还会把 Cloudflare 上的反向解析改回旧名称：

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

日志中会出现 `listening`，随后输出 `{"status":"ok"}` 和你的交换中心名称。最后的 `Session terminated` 是停止服务时的提示。如果使用 `PEERLOOM_SECRET`，请去掉第二行，并把这个变量加到 `export` 那一行。

## 恢复

先在各台路由服务器主机上停掉更新脚本的定时任务：`sudo systemctl stop peerloom-router-update.timer`。否则路由器几分钟内就会取走按旧数据生成的配置，备份之后新增的会员会失去会话。获取 [TACACS 名单](device-logins.md#供-tac_plus-使用的名单)和维护[邮件列表](mailing-lists.md)的脚本也要先停下来，否则备份之后被停用的人，或已退订的人会重新出现。

在服务器上先检查备份：

    sudo peerloom-run backup --check /var/backups/peerloom/2026-01-31

以 `is complete.` 结束时才能继续：

    sudo systemctl stop peerloom
    sudo mv /var/lib/peerloom /var/lib/peerloom.old
    sudo cp -aT /var/backups/peerloom/2026-01-31 /var/lib/peerloom
    sudo cp -p /var/lib/peerloom.old/secret.key /var/lib/peerloom/
    sudo chown -R peerloom: /var/lib/peerloom
    sudo systemctl start peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz

返回 `{"status":"ok"}` 后，大家就能像备份当天那样登录。

如果原来的目录已经没有了，就使用另外保存的密钥：用下面的命令代替包含 `secret.key` 的那一行，粘贴密钥，按回车，再按 Ctrl+D。使用 `PEERLOOM_SECRET` 时去掉那一行即可：

    sudo sh -c 'umask 077; cat > /var/lib/peerloom/secret.key'

如果 `/var/lib/peerloom` 本身是一块单独挂载的磁盘，就不能改名。请把里面的内容移到同一磁盘上的新目录，再用 `sudo cp -a /var/backups/peerloom/2026-01-31/. /var/lib/peerloom/` 复制备份。

请像上面那样把整个旧目录移开。如果恢复的数据库旁边留有旧的 `peerloom.db-wal`，它属于另一个数据库，可能损坏恢复出来的数据。

在新机器上恢复时，先按 [install.md](install.md) 安装，跳过“第一个运营人员”，再按上面的步骤恢复，密钥从另外保存的地方取。

启动之后：

1. 备份之后的修改需要重新录入。如果旧数据库还能读取，可以从它的日志里查到有哪些修改，例如用 `sqlite3`（需另外安装）：`sudo sqlite3 /var/lib/peerloom.old/peerloom.db "SELECT at, action, entity, summary FROM audit_log WHERE at > '2026-01-31T03:10' ORDER BY at"`。
2. 备份时还在等待的邮件现在会发出，即使当时已经发送过。如果由 Peerloom 维护 Cloudflare 上的 PTR 记录，它很快会把自己管理的记录改回备份时的名称，所以请先重新填写备份之后改过的主机名。
3. 打开每台路由器的 **配置** 页，**下次更新会改变什么** 里应该只有你预期的内容。确认后再启动定时任务 `sudo systemctl start peerloom-router-update.timer`，以及前面停下的脚本。
4. 一切正常后删除 `/var/lib/peerloom.old`。在此之前，它是备份之后那段数据的唯一副本。

恢复时可以使用制作备份的那个 Peerloom 版本，或更新的版本。`--check` 输出的第一行会显示版本。

**只恢复流量历史**：`traffic.db` 可以单独放回去：

    sudo systemctl stop peerloom
    sudo mv /var/lib/peerloom/traffic.db /var/lib/peerloom/traffic.db.old
    sudo install -m 600 -o peerloom -g peerloom /var/backups/peerloom/2026-01-31/traffic.db /var/lib/peerloom/traffic.db
    sudo systemctl start peerloom

如果停止服务后 `traffic.db-wal` 或 `traffic.db-shm` 还在，也请一并移开。

## traffic.db 损坏时

流量历史没有其他数据重要，所以它的文件损坏不会影响服务运行：

- 启动时发现损坏：服务会把文件改名为 `traffic.db.damaged-` 加日期和时间，开始新的历史，并在日志中写入 `the traffic history is damaged`。
- 保存数据时发现损坏：后台任务 **测量流量** 会失败，原因显示在 **管理 > 后台任务** 中。服务会写入一个空文件 `traffic.db.damage-found`，下次启动时检查整个历史，确认损坏就移到一边。所以处理方法就是 `sudo systemctl restart peerloom`。
- 很少读取的部分损坏，要到备份时才会发现。这时备份会失败，并提示下面两步，效果相同：

      sudo -u peerloom touch /var/lib/peerloom/traffic.db.damage-found
      sudo systemctl restart peerloom

  在此期间，`--without-traffic` 可以备份其余的全部内容。

之后可以按上面的方法，从备份中放回 `traffic.db`，中间缺少的时间段会保持空白。

如果损坏的是 `peerloom.db`，就没有这样的办法了，服务可能无法启动，备份会提示 `The records are damaged`。请停止服务，不要删除任何备份，用最近一份能通过 `--check` 的备份恢复。
