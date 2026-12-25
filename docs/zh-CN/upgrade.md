# 从旧系统迁移，以及升级 Peerloom

前面大部分内容讲如何替换旧系统 IXP Manager，最后一节[升级 Peerloom](#升级-peerloom)讲如何把 Peerloom 本身换成新版本。

界面上的名称用**粗体**表示，`>` 依次表示菜单分组、页面和页面里的部分。`peerloom-run` 的用法见 [install.md](install.md#在服务器上执行命令)。

## 整体过程

`peerloom import-legacy` 在一个一致的快照里读取旧系统的 MySQL 或 MariaDB 数据库，写入一个空的 Peerloom。它从不修改旧系统，旧系统可以照常使用。导入要么全部成功，要么什么都不保存。

因此不必在一个晚上全部切换：

1. 准备好新旧两边。
2. 用 `--dry-run` 试导入，阅读报告，在旧系统里改正数据，反复进行，直到报告里没有意外的内容。
3. 正式导入。此后只在 Peerloom 里修改数据：旧系统里之后录入的内容不会再过来，已有数据的数据库也不能再次导入。流量历史请在同一天导入。
4. 检查设置，然后开放给大家使用。
5. 切换路由服务器，一次一台。
6. 把旧系统停用但保留，直到你完全放心。

路由器切换之前，配置仍由旧系统生成，所以请让旧系统和它的定时任务继续运行。这段时间里在 Peerloom 中新增的会员或端口，只会出现在已经切换的路由器上。导入本身对会员没有任何影响。

## 迁移之前

**先把旧系统升级到最新版本。** 导入程序按最新版本的数据库结构读取，缺少表或字段时会说明缺什么并停止。

**趁旧系统还在生成配置，把路由器升级到 BIRD 2.14 以上或 BIRD 3。** Peerloom 不为 BIRD 1 生成配置。在每台主机上运行 `bird --version` 可以看到当前版本。

**安装新服务器**：按 [install.md](install.md) 做到“界面中的初始设置”之前为止，跳过“第一个运营人员”，因为运营人员会随数据一起导入。先使用临时域名，例如 `new.ixp.example.net`。

**在旧数据库中创建只读账号**。`ixp` 换成实际的数据库名，也就是旧系统 `.env` 中的 `DB_DATABASE`：

    CREATE USER 'peerloom'@'127.0.0.1' IDENTIFIED BY '一个长密码';
    GRANT SELECT ON ixp.* TO 'peerloom'@'127.0.0.1';

这个账号配合 SSH 隧道使用，数据库只在本机监听时也没有问题。在新服务器上另开一个终端建立隧道，并保持到导入完成：

    ssh -N -L 127.0.0.1:3307:127.0.0.1:3306 old.example.net

这条命令没有任何输出。此后数据库的地址就是 `127.0.0.1:3307`，而在数据库看来，连接来自它自己的机器。如果要直接连接，账号要改为针对新服务器的地址，即 `'peerloom'@'198.51.100.5'`，并用 `--tls-ca` 指定证书颁发机构的文件来启用 TLS。

**把旧系统的文件复制到新服务器**：需要旧系统根目录下的 `storage` 目录和 `.env` 文件；如果会员有标志，还需要 `public/logos` 目录。两台机器都要装有 `rsync`，在旧服务器上使用的账号要能读取它们。

    sudo install -d -m 700 /srv/old-ixp
    sudo rsync -a old.example.net:/srv/ixp/storage old.example.net:/srv/ixp/.env /srv/old-ixp/
    sudo rsync -aR old.example.net:/srv/ixp/./public/logos /srv/old-ixp/
    sudo chown -R peerloom: /srv/old-ixp

`sudo ls -A /srv/old-ixp` 应显示 `.env`、`storage` 和 `public`。`.env` 里有密码，Peerloom 只使用“哪些内容不会带过来”一节列出的设置。报告中提到其他设置时只写名称，不会写出内容。迁移完成后请删除这份副本。

如果 `.env` 中有 `VIEW_SKIN` 一行并写有名称，说明你们用自己的文件改动过旧系统。请把它们也复制过来，这样其中的文字、链接和页面才能导入，报告也会逐个说明其他文件在这里由什么代替。之后 `sudo ls -A /srv/old-ixp` 还会显示 `resources`：

    sudo rsync -aR old.example.net:/srv/ixp/./resources/skins /srv/old-ixp/
    sudo chown -R peerloom: /srv/old-ixp

## 试导入

按下面的方式输入数据库地址，密码就不会留在命令历史和进程列表里：

    sudo -s
    read -rs PEERLOOM_LEGACY_DSN; export PEERLOOM_LEGACY_DSN

粘贴 `peerloom:一个长密码@tcp(127.0.0.1:3307)/ixp` 并按回车，屏幕上不会显示。格式是 `用户:密码@tcp(主机:端口)/数据库`，使用套接字时是 `用户:密码@unix(/run/mysqld/mysqld.sock)/数据库`。然后在同一个 shell 里运行：

    peerloom-run import-legacy --files /srv/old-ixp --dry-run | tee /root/import-report.txt

报告以 `Dry run, nothing was kept.` 开头。试导入会执行正式导入的全部步骤，只是写在临时目录里，结束后删除。

`--files` 指定刚才复制的目录。不加这个参数，文档、标志和跳线文件会被跳过，旧系统的设置也不会带过来。

`--timezone` 指定旧系统记录时间所用的时区，例如 `--timezone Europe/Dublin`。如果复制来的 `.env` 里有 `APP_TIMEZONE`，就不必填写。报告的 “Notes” 部分会说明使用了哪个时区。如果写着 “assumed”，请务必核实，时区不对会让所有时间偏差几个小时。直接读取旧系统正在使用的数据库服务器时，服务器自己的时区不影响结果。如果先把数据库备份恢复到另一台服务器，再从那里导入，那台服务器的时区必须与原来的相同，否则审计日志、备注和下载记录的时间会相差几个小时。

如果最后显示的是 `Error:`，说明什么都没有保存，按提示处理：

| 提示 | 处理 |
|---|---|
| `this database cannot be imported; it lacks ...` | 数据库名称写错，或旧系统不是最新版本 |
| `nothing was imported, because these records need a decision` | 需要先处理的记录会逐条列出，请在旧系统里改正：VLAN 标签不是 1 到 4094 的数字、两个 VLAN 接口使用同一个地址、两个用户的用户名相同、某人的两步验证无法读取 |
| `none of the ... files the database names was found` | `--files` 指定的目录不对 |
| `does not look like the older installation` | 目录里没有 `storage`，或者复制得不完整：其中应有 `app`、`files` 或 `docstore` |
| `the Peerloom database already holds data` | 只能导入到空的数据库，见“正式导入” |
| `Access denied for user` | 密码不对，或者创建账号时写的来源地址与实际不符。提示里会显示数据库看到的来源地址。如果末尾是 `to database ...`，说明数据库名称写错，或者 `GRANT` 授权的是另一个数据库 |

## 阅读报告

报告是英文的，按以下部分排列。

**表格**：旧数据库的每张表一行。Read（读取）总是等于 Written（写入）加 Skipped（跳过）。请核对会员（`cust`）、用户、端口（`virtualinterface`）和地址的数量是否符合预期。

**Skipped, and why**：没有导入的行、原因，以及它们在旧系统里的编号。常见的有已过期的 API 密钥、`everyone signs in again`（所有人需要重新登录），以及不属于任何记录的残留数据。如果原因是文件缺失，请先在旧系统里找到它再继续。

**Changed on the way**：导入时有改动的行，请全部看一遍。最重要的是：

- `grants exchange-wide rights through an ordinary member`：此人通过普通会员拥有整个平台的权限，确认是否应该如此
- `route-server client without a decision on IRR filtering` 和 `route-server client with IRR filtering switched off`：路由服务器会接受这个会员的所有前缀，与以前一样。请在它的端口上开启过滤
- `MD5 key is longer than 80 bytes`：这个会话不会启用，见下文“MD5 密钥”
- `MD5 key holds a character BIRD cannot read`：更换密钥之前，相关路由器无法生成配置
- `handle changed`：路由器的标识变了，它的脚本要改用新标识
- `shared its number with another port of the panel; moved to the end`：配线架上有两个端口编号相同，其中一个因此换了编号。请对照实物，在下一份授权书发出之前把端口编号改正，否则授权书上写的位置并没有那根线
- `line breaks or control characters in username were replaced by spaces`：此人今后要用新的用户名登录，请告诉他
- `lists source addresses, which the older system ignored`：这个 API 密钥今后只能从列出的地址使用

**Columns that held data but have no counterpart**：曾经填写过、但 Peerloom 没有对应位置的字段。如果还需要，请保留旧数据库。

**Notes**：关于整个导入的说明，例如时区，以及被多个会员共用的 AS 号。

**Older settings that were set and have no counterpart**：旧系统 `.env` 中设置过、但 Peerloom 没有对应项的设置，以及现在的情况。旧数据库、缓存等不需要决定的设置不会列出。

**Files of your own that changed the older system, and what does their work here**：`.env` 中写有皮肤名称时才有这一部分。它逐个说明每个文件是否已经导入，没有导入的内容应该在哪里重新填写。

**Route-server rules act in their written order from now on. These results change**：见下一节。

**To do after the import**：导入后的待办清单。请保存这份报告，Peerloom 里不会留存。报告里写的 “Settings, Exchange” 之类，指的是 **管理 > 设置** 中的对应部分；“Administration, Own templates” 之类，指的是菜单 **管理** 分组中的页面：Routing settings 是 **路由设置**，Registry objects 是 **注册库对象**，Mailing lists 是 **邮件列表**，Own pages 是 **自建页面**，Notices and links 是 **公告和链接**，Own templates 是 **自定义模板**，External maps 是 **外部拓扑图**。

## 效果有变化的过滤规则

会员可以设置路由通告给谁、接受谁的路由，以及在哪里追加 AS 路径。旧系统声称第一条匹配的规则生效，实际并非如此：通告方向的规则不论顺序全部叠加，接收方向的追加次数会累加，而没有启用 large community 的路由器会忽略通告方向的规则。

Peerloom 按声称的方式执行：两个方向、所有路由器都以第一条匹配的规则为准。所以同样的规则可能得到不同的结果。导入程序会针对每台路由服务器上的每一对会员计算新旧两种结果，并列出所有差异：

    HEAnet, Peering LAN 1 IPv4, all other prefixes to PCH DNS, AS112: passed before, blocked now (rs1-lan1-ipv4)

意思是：在此之前，HEAnet 的路由可以通过路由器 `rs1-lan1-ipv4` 到达 PCH DNS 和 AS112；从这台路由器载入 Peerloom 的配置起，就到不了了。

请在切换第一台路由器之前，把相关内容发给名单上的每个会员。想保持原来结果的会员，可以在 **路由 > 过滤规则** 中调整规则的顺序或动作。报告里没有这一部分，说明所有规则的效果都不变。

## 正式导入

停止在旧系统里修改数据，然后在刚才的 root shell 里运行：

    systemctl stop peerloom
    peerloom-run import-legacy --files /srv/old-ixp | tee /root/import-report.txt

报告以 `Imported database` 开头，请与最后一次试导入的报告对比。

如果以前在这台服务器上导入过，或用 `init` 创建过运营人员，数据目录就不是空的，导入会被拒绝。请先把它移开，在那里录入的内容不会出现在新的安装里：

    mv /var/lib/peerloom /var/lib/peerloom.trial
    install -d -m 700 -o peerloom -g peerloom /var/lib/peerloom

然后重新运行导入。

现在就把 `/var/lib/peerloom/secret.key` 另存一份到别处，见 [backup.md](backup.md)。然后启动服务并退出 root shell：

    systemctl start peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz
    exit

返回 `{"status":"ok"}` 表示正常。

从这时起，Peerloom 会通过 SNMP 读取交换机，并重新向路由注册库查询所有列表，这两件事都可以和旧系统同时进行。邮件暂时还不会发送。

用旧系统的用户名和密码登录。密码不足 12 个字符或太容易猜到时会被拒绝，见下文“旧密码”。遇到这种情况，或者忘了密码，或者报告说没有运营人员能用密码登录，请设置一个新密码：

    sudo peerloom-run user set-password 用户名

请在同一天按 [traffic-history.md](traffic-history.md) 导入旧的流量图，MRTG 的五分钟数据只保留两天。

## 首先检查的设置

请在导入当天、把网址告诉会员之前完成。

| 位置 | 原因 |
|---|---|
| **设置 > 数据保留** | 超过期限的记录每晚都会被删除：审计日志 24 个月，登录历史和重复的文档下载记录 6 个月。如果导入的历史比这更早，导入程序会把期限设为 0，也就是永久保留，并在报告里说明。请决定需要（或者按规定应该）保留多久 |
| **设置 > 交换中心** | 没有读取 `.env` 时，需要填写名称、联系方式和时区。**授权书和邮件的语言** 一开始是英文。访客和会员可以在 `/pages/support` 看到技术支持和账单联系方式，想显示其他内容时，在 **自建页面** 中用地址 `support` 撰写一个页面。交换中心自己的标志不会从原来的地址读取，请在该页面的末尾上传 |
| **设置 > 会员导出**、**会员** 和 **对等互联** | 不登录能不能看到会员导出、会员名录和对等矩阵。旧系统的 `.env` 里已经关闭的仍然关闭，访问密钥以及不导出的字段、会员和 AS 号也会带过来。**如果没有读取这个文件，三者都对所有人开放** |
| **路由设置 > 会员可以使用的功能**、**设置 > 对等互联** 和 **文档** | 会员能否自己设置过滤规则、查看被过滤的路由，以及使用 Looking Glass、对等管理和文档。旧系统的 `.env` 里已经关闭的仍然关闭。过滤规则、被过滤的路由和 Looking Glass 在旧系统里默认关闭，所以导入后通常也是关闭的，报告里会说明。没有读取 `.env` 时也是这样。打开 Looking Glass 之后，谁可以使用由每台路由器的 **设置** 决定 |
| **设置 > 登录规则** | 谁必须使用两步验证。`.env` 里写明的会带过来；没有写明时，旧系统默认要求所有人使用，而 Peerloom 在你开启之前不强制任何人。已经在用的人继续使用，验证器应用不用重新设置。如果 `.env` 里关闭了两步验证，当时没有人需要输入验证码，以前的设置就不会带过来；报告会列出这些人，他们可以在这里重新设置 |
| **设置 > PeeringDB** | `.env` 里的 PeeringDB 密钥或地址会带过来，并打开查询功能。没有这两项时，查询默认关闭，需要你来允许。如果 `.env` 里已开启用 PeeringDB 登录，会连同 Client ID、Client Secret 和新用户的角色一起带过来并保持开启，见下文 |
| **设置 > PeeringDB** 和 **会员** 中的每日核对 | 哪些会员已收录在 PeeringDB、哪些参与 MANRS。旧系统每晚都会向两者查询；在这里，你允许之前不会向任何一方查询。在此之前会员保留导入时的标记，页面上会注明 |
| **设置 > 会员** 中的 **会员可以有标志** | 旧系统默认关闭标志功能，除非 `.env` 里另有设置；关闭的在这里仍然关闭。报告会写明导入了多少个标志。见 [logos-and-pages.md](logos-and-pages.md) |
| **设置 > 端口** | 会员中谁可以修改 MAC 地址，见下文 |
| **路由设置** | RPKI 验证服务器、前缀限制和默认的 IRR 数据源 |
| **设置 > 流量统计** | 除非 `.env` 里另有设置，交换中心的流量图现在需要登录才能看到。继续使用 MRTG 时，还要核对它的目录和文件格式，见 [mrtg.md](mrtg.md)；继续使用 Smokeping 时，核对它的地址，见 [latency.md](latency.md#继续使用-smokeping) |
| **注册库对象** 和 **设置 > 注册库对象** | RIPE 数据库的密钥、注册库的邮箱和密码会从 `.env` 带过来。对象本身在旧系统里是文件，不会读取：请逐个添加，用 **从注册库读取现有内容** 填入原有的行，比较后手动发送一次，然后从 cron 中删除 `rir:generate-object`。见 [registry.md](registry.md) |
| **设置 > 外部查询** | AS 号名称会一起导入。旧系统每周获取一次名称，并向 `bgp.tools` 查询前缀；在这里两者都默认关闭，需要你来开启。`.env` 中写明的 whois 服务器会带过来并保持开启 |
| **设置 > RIPE Atlas** | `.env` 里的密钥会带过来，此后 Peerloom 每周查询一次哪些会员有探针。运营人员启动之前不会进行任何测量。如果不需要，请删除密钥，见 [ripe-atlas.md](ripe-atlas.md) |
| **公告和链接** | 旧系统的皮肤放在页面上的文字和菜单中的链接。检查之前，文字是关闭的，链接只有运营人员能看到，见 [notices-and-links.md](notices-and-links.md#从旧系统迁移) |
| **自定义模板** | 你们自己的 BIRD 配置行已经导入，但没有启用。请先查看，再启用仍然适用的部分；其他文件见导入报告。参见 [templates.md](templates.md#从旧系统迁移) |
| **邮件服务器** | 不会导入。把网址告诉大家之前必须设置好：密码被拒绝的人要通过邮件收到链接。设置之前请先看下文“新增的邮件” |

以上都在菜单的 **管理** 分组里。

### 旧密码

密码会一起导入，但不符合这里要求的密码无法登录：不足 12 个字符，或者太容易猜到，例如姓名、同一个字符连续重复。Peerloom 不保存密码原文，所以只有在登录时才能发现。此时页面会说明需要设置新密码，并把链接发到此人的邮箱，12 小时内有效。因此请在把网址告诉会员之前设置好邮件服务器。

收不到邮件的人，需要由你提供链接：在 **会员 > 用户** 中打开此人，点 **发送密码链接**。没有邮件服务器时，链接会显示在页面上，由你转交。在服务器上随时可以运行 `sudo peerloom-run user set-password 用户名`，第一个运营人员也可以这样设置。

### 谁可以修改 MAC 地址

旧系统只有一个开关，打开后会员的所有用户都能修改 MAC 地址。Peerloom 有三种选择：**不允许修改**、**管理员** 和 **所有用户**。如果旧系统的开关是打开的，导入后就是 **所有用户**，与原来的含义一致；否则是 **不允许修改**。多数情况下 **管理员** 更合适，在 **设置 > 端口 > 会员中谁可以修改自己的 MAC 地址** 中修改。会员可以有几个地址，也会按旧系统的设置带过来。

### 用 PeeringDB 登录

报告会说明这项功能是否开启。用户与其 PeeringDB 账号的关联，以及各自能访问哪些会员，都会带过来。和以前一样，用 PeeringDB 登录后不要求输入验证码。

如果 Peerloom 沿用旧系统的域名，PeeringDB 上的登记继续有效，因为回调地址不变：`https://域名/auth/login/peeringdb/callback`。如果换了域名（包括用另一个域名试运行），需要把 **设置 > PeeringDB** 中显示的地址加到登记里，否则无法用这种方式登录。

一直只用 PeeringDB 登录的人，密码是旧系统随机生成的，本人从未见过。需要用到密码时（例如修改用户名），可以在登录页或 **我的账号 > 安全** 点 **忘记密码？** 设置一个，前提是已经设置邮件服务器。

其他说明见 [install.md](install.md#用-peeringdb-登录)。

### RPKI 验证服务器

地址取自 `.env` 中的 `IXP_RPKI_RTR1_HOST` 和 `IXP_RPKI_RTR2_HOST`。如果有路由器开启了 **检查 RPKI**，却没有任何验证服务器，就无法为它生成配置，请在 **路由设置 > RPKI** 中填写。连接验证服务器的是路由器，不是 Peerloom 服务器。所有验证服务器都没有响应时，路由按“未知”处理，不会因 RPKI 被拒绝。

迁移期间不要改动 RPKI。更改 **检查 RPKI** 需要重新读取全部路由，因此这台路由器的所有会话都会重建一次。

### MD5 密钥

Linux 最多支持 80 字节的 MD5 密钥。更长的密钥在 BIRD 2 上只会让该会话无法建立，在 BIRD 3 上则会使 BIRD 崩溃，所有会话一起中断。因此 Peerloom 会在这类会话的配置里写上 `disabled yes`，路由器页面和端口页面都会列出它们。请在切换路由器之前与会员商定新密钥，并填写到端口上。

### 登录交换机

旧系统可以把大家的登录密码（哈希值）提供给 TACACS 服务器，也允许其他程序从数据库读取应用密码。Peerloom 两者都不提供。让这类服务器改用 Peerloom 之前：

1. 每个运营人员在 **我的账号 > 应用密码** 中新建一个密码并标记为 **用于网络设备**，或标记一个已经导入的密码。只有 `bcrypt` 格式可以标记；导入的密码如果是其他格式，页面会说明。
2. 告诉大家，从那时起交换机要用这个密码登录，不再使用旧系统的密码。
3. 先手动获取一次名单，核对其中的用户名。地址、参数和文本格式与以前相同。缺少的人会在注释中列出；名单不完整时返回状态码 422，而不是一份会把人挡在外面的文件。
4. 修改脚本中的网址和密钥。在成功登录另一台交换机之前，请保持一台交换机上的会话不要断开。

应用密码连同哈希值、最后有效日和最近 90 天的使用记录一起导入，但只包括运营人员的。以前用 SQL 读取的程序需要改为调用网址。[device-logins.md](device-logins.md) 中有 RADIUS 和 TACACS 的示例。

### 邮件列表

谁订阅了哪个列表、谁没有订阅，会从用户的偏好设置中带过来。其中出现的每个名称在 Peerloom 里都有一个同名的列表。其余内容在 `config/mailinglists.php` 里，不会读取：请在 **管理 > 邮件列表** 中填写名称、说明、地址和存档，以及准会员能否订阅，并删除不再使用的列表。

然后用该页面上的脚本替换 Mailman 服务器上的旧脚本。旧脚本只会加入订阅者，从不移除，所以第一次运行可能会移除很久以前就不想订阅的人，以及已不能登录的人。请先加上 `-n` 运行：它只列出这些人，不作任何改动。以后想订阅的人，都在 **我的账号** 中操作。见 [mailing-lists.md](mailing-lists.md)。

### 新增的邮件

设置邮件服务器之后，Peerloom 会发送一些旧系统可能没有的通知：

| 通知 | 收件人 |
|---|---|
| 交换机停止响应，以及恢复响应 | 所有运营人员 |
| IRR 更新失败，以及恢复正常 | 所有运营人员 |
| 同事添加、修改或删除会员备注 | 各位运营人员，按 **我的账号 > 备注的邮件通知** 中的选择。旧系统里的选择已经导入 |
| 同事把备注共享给会员 | 该会员的管理员，与上一行使用同一个开关 |
| 会员修改账单信息 | 交换中心的账务邮箱 |
| 会员修改 MAC 地址 | 所有运营人员 |

每一种都可以在 **管理 > 设置 > 通知** 中关闭，或改发到其他地址。旧系统 `.env` 中为告警、账单变更、备注和 MAC 地址变更填写的邮箱已经带过来。请在填写邮件服务器之前调整好：在那之前不会发送任何邮件，也不会留到以后再发。密码链接、账号或 API 密钥提醒等与个人有关的必要邮件，不能在这里关闭。

### 流量报告

在旧系统里，只有把相应命令加入 cron 才会发送端口和流量报告。导入时看不到这些 cron 条目，这里的报告默认全部关闭。**流量 > 流量报告** 会显示每份报告目前的内容，在其 **设置** 中选择发送日和时间（按交换中心所在时区）、收件人和列出条件。没有内容时不会发送邮件。

| 旧命令 | 报告 | 有哪些不同 |
|---|---|---|
| `grapher:email-port-utilisations` | **端口将满** | 与 **流量 > 端口利用率** 的数值一致：约定的限速低于端口速率时按限速计算，多条链路中只要有一条接近满载也会列出，并包含核心链路。每天发送时统计一天，每周发送时统计一周 |
| `grapher:email-ports-with-counts` | **错误帧与丢弃帧** | 具体到端口，而不只是会员，并列出上一时段的数量 |
| `grapher:email-traffic-deltas` | **流量异常变化** | 与此前最多 12 周的同一星期几比较；变化低于 100 Mbit/s 的不列出，可以改用其他数值。会员至少要有 4 周的历史数据，因此大约一个月后才会出现内容。如果某一天有超过十分之一的时间没有测量，则不比较，否则只剩繁忙时段的平均值会显得异常 |

如果想继续使用 cron，请在新服务器上换成下面的命令。不写邮箱地址时，报告直接显示在屏幕上：

    sudo peerloom-run report full noc@example.net --threshold 80
    sudo peerloom-run report errors noc@example.net --discards
    sudo peerloom-run report changes noc@example.net --stddev 1.5

`report changes` 比较的是最近一个完整的 UTC 日，其数据在 UTC 零点后几分钟内汇总，因此请把它安排在 00:10 UTC（北京时间 08:10）之后运行。由服务器自动发送时会自行等待汇总完成。

## 哪些内容不会带过来

- **流量历史**：需要单独导入。`peerloom import-traffic` 读取 MRTG 和旧 sFlow 采集程序的文件，见 [traffic-history.md](traffic-history.md)。
- **会员之间间隔短于一天的流量**：每日数据和谁可以查看会一起导入，其余部分从采集器开始向 Peerloom 发送采样时算起，见 [sflow.md](sflow.md#从旧系统迁移)。新旧采集程序可以同时运行。
- **延迟历史**：保留在你的 Smokeping 中。Peerloom 可以显示它的图片，也可以从现在起自己测量，见 [latency.md](latency.md)。
- **登录状态**：所有人需要重新登录一次。
- **外部拓扑图（weather map）**：请在 **管理 > 外部拓扑图** 中重新填写 `config/ixp_tools.php` 里的内容，见 [maps.md](maps.md#从旧系统迁移)。Peerloom 自己也会绘制一张网络拓扑图。
- **`.env` 中的大部分设置**：只读取交换中心的名称和联系方式、时区、RPKI 验证服务器、前缀限制、转接运营商 AS 号、会员能否修改 MAC 地址以及可以有几个、LAG 编号范围、是否必须填写主机名、从交换机读取的接口类型、是否由分销商付费（仅当开启了分销商模式）、接收通知的邮箱、PeeringDB 的密钥和地址、RIPE Atlas 的密钥、谁必须使用两步验证、PeeringDB 登录、RIPE 数据库或其他注册库的访问方式、查询前缀的 whois 服务器、MRTG 的目录和文件格式、Smokeping 的地址、谁可以查看流量图、延迟、会员之间的流量、对等矩阵、Looking Glass、会员名录和会员导出、导出时略去的内容、过滤规则的更改多久生效、会员是否可以有标志以及对透明边缘的要求、会员可以使用哪些功能，以及应用密码是否已关闭。其他设置过并且有影响的项目，报告会列出。
- **自己编写的页面**：其中大多含有代码，无法导入。请在 **管理 > 自建页面** 中用相同的地址重新撰写，旧链接就会转到那里。不含代码的页面会随皮肤一起导入，一开始仅限运营人员查看，见 [logos-and-pages.md](logos-and-pages.md#自建页面)。
- **改动过旧系统的文件**（`VIEW_SKIN`）：它们是程序，无法在这里运行。报告会逐个列出，并说明现在由什么代替，写法见 [templates.md](templates.md#从旧系统迁移)。报告还会列出使用自定义模板的路由器，切换之前请先对比新旧配置。
- **部分开关**：审计日志和登录历史不能关闭，只能在 **设置 > 数据保留** 中缩短保留时间。控制台服务器和设备页面只有运营人员能看到，因此没有单独的开关。
- **Peerloom 没有对应位置的表**，例如你们自己添加的表。报告会逐个列出表名和行数。
- **已过期或过短的 API 密钥**，以及所有者不代表任何会员的密钥。
- **应用密码**：到期已超过四周的，或所有者已不是运营人员的。
- **交换机、机柜、联系人等记录的创建和修改时间**。审计日志已经导入，可以查到其中记录过的部分。

请保留一份旧数据库，迁移之后这些内容只有那里才有。

## 对会员来说有什么变化

通知会员时可以参考以下内容：

- 如果沿用原来的域名，网址不变。用户名和两步验证不变，多数人的密码也不变，只需重新登录一次。
- 密码不足 12 个字符或太容易猜到的，第一次登录时需要换新密码。链接通过邮件发送，所以账号里的邮箱必须正确。
- 指向登录页、会员页面、文档、流量图、Looking Glass 和授权书验证页的旧链接仍然有效。
- 尚未使用的授权书仍然有效，有效期从迁移当天重新计算。
- 路由服务器的过滤规则按书写顺序执行。受影响的会员会单独收到通知。
- 每台路由服务器切换当天，它的 BGP 会话会重建一次，日期会提前公布。
- 两个会员之间的流量数值是旧页面的八分之一：旧页面把比特当成了字节。
- 只有 sFlow 采集器向 Peerloom 上报数据后，对等管理才能显示会员已经和谁建立了对等，见 [sflow.md](sflow.md)。
- 首页和端口页面会显示会员与交换中心各路由器之间 BGP 会话的状态，前提是路由器可以查询。分销商还能在首页看到经由自己接入的会员。
- 在会员的用户中，只有管理员可以查看其 BGP 会话的 MD5 密钥，每次查看都会写入日志。旧系统的页面向该会员的所有用户显示密钥。
- 以前没有向会员开放的功能，例如自行设置过滤规则，在你开放之前仍然关闭，见“首先检查的设置”。

## 对脚本来说有什么变化

路由器主机、监控、采集器、域名服务器和其他交换中心的工具所用的地址，Peerloom 仍然提供，请求头也仍是 `X-IXP-Manager-API-Key`。请对照以下几点检查你的脚本：

- **运营人员的接口只在 `/admin/api/v4` 下提供。** `/api/v4/router/gen-config/...` 之类的旧地址返回 404。[removed-addresses.md](../removed-addresses.md)（英文）列出了不再提供的地址、替代方法，以及返回内容有差异的地址。
- **现有密钥继续有效**，但原来没有到期日的密钥会在导入 12 个月后到期，新建的密钥最长也只有一年。设置邮件服务器之后，到期前会邮件提醒所有者。到期日显示在 **我的账号 > API 密钥** 中。届时要把新密钥写入脚本，或写入路由器主机上的 `/etc/peerloom/api-key`。
- **一个密钥只对应一个会员和一种角色。** 如果所有者代表多个会员，密钥使用他在旧系统里最后选择的那个。报告会列出这类密钥。
- **来源地址限制开始生效。** 旧系统只保存，并不检查。
- **密钥必须放在请求头里**，网址中的 `?apikey=` 不再读取。
- **更新 MRTG 的脚本会从 Peerloom 获取配置**，域名一切换就会如此。请在此之前阅读 [mrtg.md](mrtg.md)，确保 MRTG 接着写原来的文件，而不是另建新文件。
- **域名服务器仍可照常读取反向解析的内容。** 如果反向区域托管在 Cloudflare，Peerloom 可以直接维护那里的记录，见 [reverse-dns.md](reverse-dns.md)。

要找出有哪些脚本在使用，可以在旧 Web 服务器的访问日志里搜索 `/api/v4/`、`/apiv1/` 和 `/grapher/`，再逐个在新服务器上试一下：

    curl -i -H "X-IXP-Manager-API-Key: 密钥" https://new.ixp.example.net/admin/api/v4/router/updated

返回 `200` 和路由器列表，说明密钥、角色和来源地址都没有问题。

## 切换域名

确认无误后，把旧系统的域名交给新服务器。以前发出的邮件和打印的授权书里都有这个域名。

1. 把 DNS 指向新服务器，并在反向代理中配好证书。
2. 在 `/etc/peerloom/peerloom.env` 中把 `PEERLOOM_URL` 改为最终网址。
3. `sudo systemctl restart peerloom`
4. `curl https://ixp.example.net/api/v4/ping` 返回的 `url` 应为最终网址。

此时仍在运行旧系统脚本的路由器主机，会转而向 Peerloom 获取配置。请在切换域名之前停掉它们的定时任务；或者先用临时域名切换路由器，之后再逐台修改 `/etc/peerloom/router-update.conf` 中的 `PEERLOOM_URL`。

## 逐台切换路由器

到目前为止，路由服务器没有任何变化。**路由 > 路由器** 中每一台都显示 **仍用旧系统**，首页也会列出还没有切换的路由器。请选一个流量较低的时段，先切换其中一台，并确保它的会员在另一台保持不动的路由服务器上也有会话。事先发出通知：表和过滤器都是新的，所以第一次载入 Peerloom 的配置时，这台路由器的每个会话都会重建一次。

### 操作主机之前

在 **路由 > 路由器** 中打开这台路由器。

1. **设置**：**软件** 是否正确，**版本** 是否已填写。原来登记为 BIRD 1 的路由器，升级后要在这里改成 **BIRD 2** 或 **BIRD 3**，否则一直显示 **手工维护**，也没有配置。**配对路由器** 是同组的另一台，配对的两台不会同时更新。
2. **配置**：**完整配置** 会显示会话数量和全部内容，其中 MD5 密钥已隐藏。应该有的会员都要有会话。如果有过长的 MD5 密钥，页面顶部会有提示。
3. **路由 > IRR 列表**：启用 IRR 过滤的会员都要有最新的列表。列表为空时，路由服务器不会接受该会员的任何路由。

接着在路由器主机上检查配置，但先不载入。这需要一个 API 密钥：以运营人员身份在 **我的账号 > API 密钥** 中创建，并在 **允许的来源网络** 中填写这台主机的地址。文件里有 MD5 密钥，所以请在 root shell（`sudo -s`）中操作：

    umask 077
    curl -fsS -H "X-IXP-Manager-API-Key: 密钥" https://ixp.example.net/admin/api/v4/router/gen-config/rs2-lan1-ipv4 > /root/new.conf && bird -p -c /root/new.conf && echo fine

最后显示 `fine`，说明这个版本的 BIRD 接受这份配置。前面如果有几行 `Missing authentication option, assuming MD5`，不用理会，填写 **版本** 之后就不会再出现。如果显示 `error: 401`，说明密钥不对、已到期，或不允许从这台主机使用。之后请删除这个文件。此时路由器的 **配置** 页会提示取走了新配置但尚未确认，第一次运行脚本后就会恢复正常。

如果只想看看配置，不用密钥，也不想在路由器页面留下记录，可以在 Peerloom 服务器上直接输出：`sudo peerloom-run router config rs2-lan1-ipv4`。

### 在主机上操作

继续使用刚才的 root shell。停掉旧系统针对这台路由器的脚本，只停这一台：从 cron 中删除对应的行，或从定时任务中去掉它的标识。两套脚本同时运行会轮流载入各自的配置。

记录当前状态：

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols > /root/before.txt
    grep -c Established /root/before.txt

把 BIRD 现在使用的配置另存一份，名称不要与任何脚本使用的相同。第一条命令不改变任何东西，只显示配置文件的位置；第二条复制它，这里用的是旧系统常见的路径：

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl configure check
    cp -p /usr/local/etc/bird/bird-rs2-lan1-ipv4.conf /usr/local/etc/bird/older-rs2-lan1-ipv4.conf

路由器页面的 **安装步骤** 里有安装更新脚本的全部命令，网址和标识都已填好：建立目录、把 API 密钥存入只有 root 能读的文件、安装脚本、填写脚本设置、第一次运行、定时运行。现在先做第 1 到第 4 步。第 5 步就是第一次运行，在那之前要核对 `/etc/peerloom/router-update.conf` 中的两项：

- `RUN_DIR` 必须是正在运行的 BIRD 的控制套接字所在目录，套接字名为 `bird-标识.ctl`。这样脚本会接管正在运行的 BIRD。如果脚本在那里找不到套接字，就会自己启动一个 BIRD。原来的 BIRD 还占着地址，新启动的无法监听，所以脚本会把它停掉，并报告新配置载入失败。这时请改正 `RUN_DIR`，在路由器页面点 **解除更新锁**，再运行一次脚本。在多数系统上，`/run/bird` 和 `/var/run/bird` 是同一个目录。
- `CONF_DIR` 应与旧脚本使用的目录不同，这样旧的配置文件会原样保留。

刚从软件包安装 BIRD 的主机，可能已经运行着软件包自带的 BIRD（使用 `/etc/bird/bird.conf`）。这里用不到它：`sudo systemctl disable --now bird`。

如果导入时标识有改动，套接字和日志的名称也会使用新标识。这种情况下，请在第一次运行之前停掉这台路由器原来的 BIRD。

现在做第 5 步，即第一次运行：

    sudo peerloom-router-update rs2-lan1-ipv4

成功时显示 `rs2-lan1-ipv4: updated`。脚本依次执行：取得更新锁（配对的路由器会因此等待）、获取配置、让 BIRD 检查语法、载入、确认 BIRD 保持运行、最多等待 90 秒让原有会话恢复，最后向 Peerloom 确认。BIRD 之前的配置会保存在新配置旁边，名为 `bird-标识.conf.old`。第一次运行之后，它就是旧系统的配置；但配置再有变化时，它会变成 Peerloom 之前生成的配置。如果 BIRD 拒绝新配置，载入后无法正常运行，或无法监听自己的地址，脚本会重新载入旧配置，把原因显示在路由器页面上，并保留更新锁。

### 检查会话

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols | grep -c Established
    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show protocols | grep BGP | grep -v Established

第一个数字应与 `before.txt` 中的一致。第二条命令列出没有建立的会话，请与 `before.txt` 对比，有些可能本来就是断开的。除了会话，还要看路由：

    birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl show route count

如果某个会员有会话却没有路由，请检查它的 IRR 列表；主机上装有 Bird's Eye 时，还可以查看 **路由 > 被过滤的路由**。最好再请一两个会员确认看到的路由是否正常。

一切正常后，完成 **安装步骤** 的第 6 步，即定时运行。路由器页面在第一次运行之前显示 **仍用旧系统**，现在应显示 **正常**。这说明它已经从 Peerloom 取得配置，但还不能说明定时任务有效：过一刻钟再看 **上次更新**，应当已经变成新的时间。这时再处理下一台，如果可以，与它配对的那台改天再切换。

同一台主机上的第二个标识，只需加到 `peerloom-router-update.service` 的 `ExecStart=` 一行，然后运行 `sudo systemctl daemon-reload`。

## 如何退回

**单台路由器**：旧配置还在主机上，退回时会话会再重建一次：

    sudo systemctl disable --now peerloom-router-update.timer
    sudo birdc -s /run/bird/bird-rs2-lan1-ipv4.ctl 'configure "/usr/local/etc/bird/older-rs2-lan1-ipv4.conf"'

第一条命令只有在做过第 6 步时才需要。不停掉定时任务，几分钟之内或主机下次重启后，又会载入 Peerloom 的配置。如果主机上还有其他路由器继续由 Peerloom 管理，就只从 `ExecStart=` 中去掉这一个标识。

第二条命令中的文件，就是第一次运行之前另存的那一份。不要使用 `bird-标识.conf.old`，配置变化两次之后，里面已经是 Peerloom 的配置。BIRD 会回答 `Reconfigured` 或 `Reconfiguration in progress`。然后重新启用旧脚本，它需要能访问旧系统。最后在路由器页面点 **暂停更新** 并写明原因：Peerloom 无法得知这台路由器已经退回，否则会继续显示 **正常**。

以后再切换到 Peerloom 时，先点 **恢复更新**，第一次运行脚本要加上 `-f`。脚本只比较文件，不加 `-f` 时它会发现自己的文件没有变化，于是显示 `already current`，而 BIRD 实际上仍在使用旧配置：

    sudo peerloom-router-update -f rs2-lan1-ipv4

然后重新启用定时任务：`sudo systemctl enable --now peerloom-router-update.timer`。

**整个系统**：导入没有改动旧系统。重新启动它的定时任务，把域名指回去，再按上面的方法退回各台路由器。旧系统在这个域名下必须使用 HTTPS，即使以前没有用过：打开过 Peerloom 的浏览器，一年之内访问这个域名只使用 HTTPS。导入之后在 Peerloom 里做的修改不在旧系统里，需要对照 **管理 > 审计日志** 手动补录。过一天再退回很容易，过一个月就很麻烦，所以请尽早决定。

## 收尾

    sudo rm -r /srv/old-ixp

删除只读的数据库账号，以及 `/var/lib/peerloom.trial`（如果有）。设置好[备份](backup.md)。如果之前没有启用 RPKI 而现在想启用，请同样一次一台，并按上面的方法检查会话。

## 升级 Peerloom

新版本就是一个新的程序文件。首次启动时会自动更新数据库，每一步都在单独的事务里完成。

    sudo peerloom-run backup /var/backups/peerloom/before-update-$(date +%F)

`/var/backups/peerloom` 的创建方法见 [backup.md](backup.md#创建备份)。最后一行以 `Backup complete` 开头时才能继续：

    sudo cp -p /usr/local/bin/peerloom /usr/local/bin/peerloom.before
    sudo install -m 755 peerloom /usr/local/bin/peerloom
    sudo systemctl restart peerloom
    curl -s --retry 60 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz

最后一条命令返回 `{"status":"ok"}`，`peerloom --version` 显示新版本。如果数据库有改动，`sudo journalctl -u peerloom` 里会有一行 `database migrated`。界面会中断几秒；如果新版本要转换流量历史，而流量历史有好几 GB，则会中断几分钟。路由服务器不受影响。正在运行的后台任务会中止，之后自动补上。

然后查看一台路由服务器的 **配置** 页，**下次更新会改变什么** 会显示新版本生成的配置是否不同。如果不同，请先停掉其他路由服务器上的定时任务，只留一台，观察正常后再继续。

把 `deploy/peerloom.service` 与 `/etc/systemd/system` 里的文件对比一下；有脚本使用 API 时，再看看 [removed-addresses.md](../removed-addresses.md)（英文）。路由器主机上的更新脚本也属于程序的一部分，**安装步骤** 里提供的总是当前版本，有变化时请重新安装：

    curl -s -H "X-IXP-Manager-API-Key: 密钥" https://ixp.example.net/admin/api/v4/router/update-script | diff - /usr/local/sbin/peerloom-router-update && echo same

**退回旧版本**：如果日志里出现过 `database migrated`，旧程序就不再适合这个数据库，而且它自己不会发现。请把程序和备份一起换回去：

    sudo install -m 755 /usr/local/bin/peerloom.before /usr/local/bin/peerloom

然后按 [backup.md](backup.md#恢复) 中的“恢复”，使用升级前的备份。如果日志里没有这一行，只换回程序就可以。
