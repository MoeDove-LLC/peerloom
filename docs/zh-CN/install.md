# 安装 Peerloom

本文介绍如何在一台服务器上安装 Peerloom，并放在反向代理后面。如果是替换旧系统，请做到“界面中的初始设置”之前为止，跳过“第一个运营人员”，然后转到 [upgrade.md](upgrade.md) 导入数据。

界面上的名称用**粗体**表示，`>` 依次表示菜单分组、页面和页面里的部分，例如 **管理 > 设置 > 交换中心**。

## 需要什么

一台使用 systemd 的 Linux 服务器。文中的步骤在 Debian 13 上试过。Peerloom 是一个独立的程序，自带 Web 服务、数据库（SQLite）和界面，不需要 PHP、MySQL 和 cron。

其他程序只在用到相应功能时才需要：

| 程序 | 装在哪里 | 用途 | 没有它会怎样 |
|---|---|---|---|
| `bgpq4` | Peerloom 服务器 | 向路由注册库查询会员可以通告的前缀和 AS 号 | 后台任务 **更新 IRR 列表** 会失败，已有列表保持不变；启用 IRR 过滤的新会员，路由不会被接受 |
| BIRD 2.14 以上或 BIRD 3，以及 `curl` | 每台路由服务器主机 | 运行 Peerloom 生成的配置 | 无法使用路由服务器 |
| Bird's Eye | 每台路由服务器主机 | 供 Peerloom 读取的 HTTP 接口 | 没有实时状态、Looking Glass 和被过滤的路由 |
| `sflowtool` | 接收 sFlow 采样的机器 | 找出谁和谁建立了对等，以及会员之间有多少流量，见 [sflow.md](sflow.md) | 对等矩阵只知道谁接入了路由服务器，也没有会员之间的流量 |
| BIRD 2 或 BIRD 3 | Peerloom 服务器，可选 | 保存[自定义配置行](templates.md#路由器配置中的自定义行)之前先读取一遍 | 其中的错误要等路由器拒绝配置时才会发现 |

交换机需要支持 SNMP 2c，并开放只读访问。

业务数据占用的空间很小。流量历史按 500 个端口的交换中心预留 2 GB。如果采集 sFlow 采样，会员达到 300 个时，第一年最多再需要 6 GB，以后每年再加 1 GB。测量延迟时，每 1000 个地址需要 0.5 GB。导入的旧系统流量历史起初约占 0.4 GB。每份[备份](backup.md#每晚自动备份)都是完整的副本，还需要同样大小的空间。

### 网络访问

| 来源 | 目标 | 端口 | 用途 |
|---|---|---|---|
| 所有人 | 反向代理 | TCP 443，申请证书时还有 80 | 界面和 API |
| 路由服务器主机 | 反向代理 | TCP 443 | 获取配置 |
| sFlow 采集器、测量主机 | 反向代理 | TCP 443 | 上报会话和流量，见 [sflow.md](sflow.md)；上报延迟，见 [latency.md](latency.md) |
| 监控、域名服务器、Mailman、RADIUS 和 TACACS 服务器、MRTG | 反向代理 | TCP 443 | 各自用 API 密钥查询或获取的内容 |
| 交换机 | sFlow 采集器 | UDP 6343 | 采样 |
| 测量主机 | 会员的地址 | ICMP echo | 测量延迟 |
| Peerloom | 交换机 | UDP 161 | SNMP |
| Peerloom | 你的邮件服务器 | TCP 587、465 或 25 | 邮件 |
| Peerloom | 你填写的 IRR 数据源，例如 `whois.radb.net` | TCP 43 | IRR 列表 |
| Peerloom | 路由服务器上的 Bird's Eye | 以填写的地址为准 | 实时状态、Looking Glass |
| Peerloom | 你的 Smokeping | 以填写的地址为准 | 获取图片，仅在填写地址后 |
| Peerloom | `www.peeringdb.com` | TCP 443 | 仅在 **设置 > PeeringDB** 中允许查询后：运营人员查询网络信息时，以及每天一次 |
| Peerloom | `auth.peeringdb.com` | TCP 443 | 仅在开启 PeeringDB 登录后，有人用它登录时 |
| Peerloom | `observatory.manrs.org` | TCP 443 | 每天一次，仅在开启 **每天核对哪些会员参与 MANRS** 后 |
| Peerloom | `standards-oui.ieee.org` | TCP 443 | 网卡厂商名称，仅在 **设置 > 端口** 中开启后，或运行命令 `oui-update` 时 |
| Peerloom | `rest.db.ripe.net`、`rest-test.db.ripe.net` | TCP 443 | 仅在 **设置 > 注册库对象** 中允许后，见 [registry.md](registry.md) |
| Peerloom | `bgp.tools`，或你在 **设置 > 外部查询** 中填写的服务器 | 名称 TCP 443，whois TCP 43 | 每周获取一次 AS 号名称，以及有人点击按钮时的 whois 查询，都需要先开启 |
| Peerloom | 你在 **比较交换中心** 中添加的交换中心 | TCP 443 | 有人打开比较页面时读取会员列表 |
| Peerloom | `api.pwnedpasswords.com` | TCP 443 | 仅在开启 **拒绝已在数据泄露中出现的密码** 后 |
| Peerloom | `atlas.ripe.net` | TCP 443 | 仅在 **设置 > RIPE Atlas** 中填写密钥后：每周查询一次哪些会员有探针，以及运营人员启动的测量 |
| Peerloom | `api.cloudflare.com` | TCP 443 | PTR 记录，仅在 **反向解析** 页面填写令牌之后，见 [reverse-dns.md](reverse-dns.md) |
| Peerloom | DNS | UDP 和 TCP 53 | 域名解析 |
| 路由服务器 | 你的 RPKI 验证服务器 | 以填写的为准，常见为 TCP 3323 | RPKI |

在有人设置或开启之前，Peerloom 不会访问外部网络的任何服务。如果服务器只能通过代理访问互联网，请在下文的配置文件中加上一行，例如 `HTTPS_PROXY=http://proxy.example.net:3128`。它对所有使用 TCP 443 的连接有效，`NO_PROXY` 中列出的主机除外。whois、IRR、SNMP 和邮件不经过代理。

### 还需要运行什么

服务器本身只需要一个系统服务。使用以下功能时，还要运行相应的程序：

| 用途 | 在哪里 | 如何运行 | 权限 |
|---|---|---|---|
| [备份](backup.md#每晚自动备份) | Peerloom 服务器 | `peerloom-backup.timer`，每晚一次 | `peerloom` 用户 |
| 更新路由器配置，见路由器的 **安装步骤** | 每台路由服务器主机 | `peerloom-router-update.timer`，每十分钟一次 | root |
| [采样](sflow.md#设置) | 接收采样的机器 | `peerloom-sflow.service`，一直运行 | 由 systemd 临时创建的用户 |
| [延迟](latency.md#设置) | 在对等局域网内有地址的主机 | `peerloom-latency.service`，一直运行 | 同上，另需内核参数 `net.ipv4.ping_group_range` 允许它发送 ping |
| [邮件列表](mailing-lists.md#使用-mailman) | Mailman 服务器 | cron，例如每天四次 | 有权修改列表的账号 |
| [tac_plus 的名单](device-logins.md#供-tac_plus-使用的名单) | TACACS 服务器 | cron，例如每十分钟一次 | root |
| [MRTG 的配置](mrtg.md#3-让-mrtg-定时获取配置) | 运行 MRTG 的机器 | cron，每小时一次 | root |

## 安装程序

目前没有现成的安装包。在任意一台装有 Go 1.27.5 以上和 Node.js 22.12 以上（或 20.19）的机器上，进入源代码目录编译：

    (cd web && npm ci && npx vite build)
    CGO_ENABLED=0 go build -trimpath -o peerloom ./cmd/peerloom
    ./peerloom --version

最后一条命令输出 `peerloom version` 和版本；如果源代码不带 git 历史，版本显示为 `dev`。界面包含在程序里，所以要先构建界面。使用 `CGO_ENABLED=0` 编译的程序不依赖任何系统库，可以复制到其他发行版的服务器上使用。

如果下载依赖很慢或连接不上，可以先换成你那里能访问的镜像，例如 `go env -w GOPROXY=https://goproxy.cn,direct` 和 `npm config set registry https://registry.npmmirror.com`。下载的内容仍会按源代码里的 `go.sum` 和 `package-lock.json` 校验。

把 `peerloom` 和 `deploy` 目录复制到服务器，然后安装程序和一个辅助脚本（用途见下文）：

    sudo install -m 755 peerloom /usr/local/bin/peerloom
    sudo install -m 755 deploy/peerloom-run /usr/local/sbin/peerloom-run
    sudo apt install bgpq4

完成后，在服务器上运行 `peerloom --version` 也会显示版本。

## 用户、目录和配置

    sudo useradd --system --home-dir /var/lib/peerloom --shell /usr/sbin/nologin peerloom
    sudo install -d -m 700 -o peerloom -g peerloom /var/lib/peerloom
    sudo install -d -m 755 /etc/peerloom
    sudo install -m 600 deploy/peerloom.env.example /etc/peerloom/peerloom.env

运行 `id peerloom` 可以看到新建的用户。接着编辑 `/etc/peerloom/peerloom.env`，在 `PEERLOOM_URL` 中填写自己的网址。

| 变量 | 默认值 | 含义 |
|---|---|---|
| `PEERLOOM_URL` | `http://` 加监听地址 | 用户访问的网址，不带路径。邮件里的链接都以它开头。以 `https://` 开头时，浏览器只在加密连接中发送会话 Cookie |
| `PEERLOOM_ADDR` | `127.0.0.1:8080` | 监听的地址和端口 |
| `PEERLOOM_DATA` | `./data` | 数据目录，不存在时会自动创建 |
| `PEERLOOM_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | 信任哪些网络发来的 `X-Forwarded-For`，必须带前缀长度。填写后会取代默认值。**如果前面的代理不在其中，所有访客会被当成同一个地址**，一个陌生人连续输错密码，就会让所有人都无法登录 |
| `PEERLOOM_BGPQ4` | `bgpq4` | bgpq4 的名称或绝对路径 |
| `PEERLOOM_BIRD` | 未设置 | 如果本机的 BIRD 不在 `PATH`、`/usr/sbin` 或 `/usr/local/sbin` 中，在这里填写路径。多个路径用冒号分隔，例如 BIRD 2 和 BIRD 3 各一个。它只用来在保存[自定义行](templates.md#路由器配置中的自定义行)之前读取配置 |
| `PEERLOOM_SECRET` | 未设置 | 加密已保存密码的密钥，64 位十六进制字符，可以用 `openssl rand -hex 32` 生成。未设置时使用数据目录里的 `secret.key`，首次启动时自动生成 |

另有三条命令各自读取一个变量：`peerloom import-legacy` 从 `PEERLOOM_LEGACY_DSN` 读取旧数据库的地址；`peerloom read-sflow` 和 `peerloom measure-latency` 从 `PEERLOOM_API_KEY` 读取 API 密钥，也可以用 `--key-file` 指定存放密钥的文件。其余设置都在界面里完成。

数据目录的内容：

| 名称 | 内容 |
|---|---|
| `peerloom.db` | 所有业务数据 |
| `traffic.db` | 流量历史 |
| `files/` | 上传的文档、标志、自建页面的图片和跳线文件 |
| `secret.key` | 解开已保存密码所用的密钥 |

服务运行时，以 `-wal` 和 `-shm` 结尾的文件是数据库的一部分，不要单独复制或删除。如何保存整个目录见 [backup.md](backup.md)。

**从第一天起，就把 `secret.key` 另存一份到别处。** 丢失后，SNMP 团体名、MD5 密钥、邮件密码和所有人的两步验证都要重新设置。

### 在服务器上执行命令

有些操作要用命令完成。这些命令必须以 `peerloom` 用户运行，并且使用与服务相同的配置，否则操作的就是另一个数据库。`peerloom-run` 会处理好这两点：

    sudo peerloom-run --help

这会列出所有命令，服务运行时也可以使用。如果 `sudo` 提示找不到命令，请写完整路径 `/usr/local/sbin/peerloom-run`。如果某条命令提示 `there is no database here`，说明运行时漏写了 `peerloom-run`。

## 第一个运营人员

如果要从旧系统导入数据，请跳过这一步。

    sudo peerloom-run init --exchange "Example IX" --username ada --email ada@example.net --timezone Asia/Shanghai --language zh

命令会显示创建的用户和密码，密码只出现这一次：

    Created operator "ada".
    Password (shown once): QZID6I7B6P2PDPPGXOMWL6PBSN

`--timezone` 是交换中心所在的时区，会员加入日期、授权书和跳线的日期都按它计算，不写就是 UTC。`--language zh` 让授权书使用中文，没有自己选择语言的人收到的邮件也是中文，不写就是英文。两者以后都可以在 **管理 > 设置 > 交换中心** 中修改。

登录后可以在 **我的账号 > 安全** 中换成自己的密码。请在终端里运行这条命令；在脚本里运行时，它会等待并采用标准输入中的密码。

交换中心自己会成为会员列表里的第一个会员，运营人员都代表它。

## 系统服务

    sudo install -m 644 deploy/peerloom.service /etc/systemd/system/peerloom.service
    sudo systemctl daemon-reload
    sudo systemctl enable --now peerloom
    curl -s --retry 10 --retry-connrefused http://127.0.0.1:8080/healthz

正常时返回 `{"status":"ok"}`。服务启动需要一点时间，这些参数让 curl 最多等十秒。如果什么都没有显示，说明服务没有启动，原因见日志。`sudo journalctl -u peerloom` 里会有一行包含 `listening` 和你的网址。

服务文件只允许程序写入 `/var/lib/peerloom`，并去掉了它用不到的权限。如果数据要放在别的目录，先像上面那样创建目录，写入 `PEERLOOM_DATA`，再用 `sudo systemctl edit peerloom` 允许写入：

    [Service]
    ReadWritePaths=/srv/peerloom

服务看不到 `/home` 和 `/root`，不要把数据放在那里。

## 反向代理

Peerloom 只提供普通 HTTP，需要在前面放一个带证书的反向代理。代理要做到三点：

- 原样传递浏览器发送的 `Host`。Peerloom 会用它和请求的来源比较，不一致时拒绝保存（只影响自己不标明请求来源的浏览器）
- 设置或追加 `X-Forwarded-For`。登录历史、频率限制和 API 密钥的来源限制都用它得到客户端地址
- 允许足够大的上传。文档上限默认 50 MB，可在 **管理 > 设置 > 文档** 中修改，另外要为表单留 1 MB。跳线文件的上限是 25 MB

其他请求头都不会读取，网站是否使用 HTTPS 由 `PEERLOOM_URL` 决定。内容安全策略等安全响应头由 Peerloom 自己发送。网址以 `https://` 开头时，其中还包括 `Strict-Transport-Security`：此后一年内，浏览器访问这个域名只使用 HTTPS，交换中心的其他域名不受影响。

如果代理在另一台机器上，让 Peerloom 监听代理能访问的地址，例如 `PEERLOOM_ADDR=198.51.100.5:8080`，在 `PEERLOOM_TRUSTED_PROXIES=198.51.100.4/32` 中写明代理，并且只允许代理访问这个端口。第二项不能漏掉，否则防止猜测密码的限制会同时作用于所有人。

### nginx

没有证书 nginx 就无法启动，所以先申请证书。此时域名必须已经指向这台服务器。以下使用 certbot 和 Debian 自带、尚未改动的 nginx：

    sudo apt install nginx certbot
    sudo certbot certonly --webroot -w /var/www/html -d ixp.example.net --deploy-hook "systemctl reload nginx"

成功后会显示证书保存的位置。然后创建 `/etc/nginx/conf.d/peerloom.conf`：

    server {
        listen 80;
        listen [::]:80;
        server_name ixp.example.net;

        # certbot 续期时要用
        location /.well-known/acme-challenge/ {
            root /var/www/html;
        }
        location / {
            return 301 https://$host$request_uri;
        }
    }

    server {
        listen 443 ssl;
        listen [::]:443 ssl;
        server_name ixp.example.net;

        ssl_certificate     /etc/letsencrypt/live/ixp.example.net/fullchain.pem;
        ssl_certificate_key /etc/letsencrypt/live/ixp.example.net/privkey.pem;

        # 文档上限，加上表单占用的 1 MB
        client_max_body_size 51m;

        location / {
            proxy_pass http://127.0.0.1:8080;
            proxy_http_version 1.1;
            proxy_set_header Host $host;
            proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        }
    }

加载配置：

    sudo nginx -t && sudo systemctl reload nginx

`nginx -t` 会显示 `test is successful`。

如果网站不使用 443 端口，把 `$host` 改为 `$http_host`，这样端口也会一起传递。

### Caddy

用 `sudo apt install caddy` 安装后，编辑 `/etc/caddy/Caddyfile`：

    ixp.example.net {
        request_body {
            max_size 54MB
        }
        reverse_proxy 127.0.0.1:8080
    }

Caddy 会自动申请证书、把 HTTP 转到 HTTPS、传递 `Host` 并设置 `X-Forwarded-For`，不需要另外配置。

    sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy

### 检查结果

    curl https://ixp.example.net/api/v4/ping

返回内容中有 Peerloom 的名称，`url` 是你的网址。用浏览器登录后，点左下角自己的名字进入 **我的账号 > 安全 > 已登录的设备**，这里显示的应该是你自己的地址。如果显示的是代理的地址，一个人连续输错密码就会让其他人都无法登录，处理方法见“出问题时”。

## 界面中的初始设置

请按顺序进行，后面的步骤要用到前面的内容。首页也会列出其中最重要的几项，完成后自动打勾。

1. **管理 > 设置 > 交换中心**：先核对 **时区**，会员加入和退出的日期以及授权书上的日期都按它计算。没有自己选择语言的人，收到的邮件使用 **授权书和邮件的语言**。再填写名称和联系方式，会员、访客和会员导出都会显示这些内容。标志在该页面的末尾上传。
2. **管理 > 邮件服务器**：见下文“邮件”。没有邮件服务器，新用户就收不到设置密码的链接。
3. **我的账号 > 安全**：为自己开启两步验证，见下文。
4. **网络 > 基础设施 > 添加基础设施**：每个独立的对等网络建一个，并把其中一个设为 **主基础设施**。
5. **机房与硬件 > 机房 > 添加机房**，然后 **机柜 > 添加机柜**。
6. **网络 > 交换机 > 添加交换机**：填写地址和 SNMP 团体名，点 **测试连接**。型号、软件和端口会先显示出来，确认后才保存。没有 SNMP 时用 **手动填写**，之后再 **添加端口**。端口用途可以以后再设：开通给会员时会自动变成 **对等**。上联和其他自用端口请设为 **骨干**、**管理** 等用途，这样开通会员端口时就不会列出它们。
7. **接入 > VLAN > 添加 VLAN**：填写 IPv4 和 IPv6 子网，并创建地址。**保留前几个** 可以为路由服务器和交换中心的其他设备留出地址。点 **核对** 查看结果，点 **创建 VLAN** 保存。
8. **管理 > IRR 数据源 > 添加数据源**：例如 `whois.radb.net`，注册库填 `RADB,RIPE`。打开它，填一个 AS 号（例如 112）后点 **测试**，会显示取得的前缀数量。第一个数据源会成为默认数据源，用于没有自选数据源的会员，可以在 **管理 > 路由设置** 中更改。RPKI 验证服务器的地址也在那里填写。
9. **路由 > 路由器 > 添加路由器**：一次就能建好两台路由服务器的 IPv4 和 IPv6，并打开 **安装步骤**，里面有在路由服务器主机上执行的命令。这些主机需要一个运营人员的 API 密钥，在 **我的账号 > API 密钥** 中创建。密钥最长一年有效，到期前会邮件提醒所有者，届时要把新密钥写入每台主机的 `/etc/peerloom/api-key`，否则路由器会停留在现有配置上。更新脚本的工作方式见 [upgrade.md](upgrade.md#逐台切换路由器)。
10. **会员 > 会员 > 添加会员**：大部分内容可以从 PeeringDB 取得。先在 **管理 > 设置 > PeeringDB** 中打开 **允许查询 PeeringDB**，表单里才会出现 **查询 PeeringDB** 按钮。
11. **接入 > 端口 > 开通端口**：选择会员、交换机端口和 VLAN，空闲地址会自动填入。**核对** 会列出将要进行的设置，点 **开通端口** 执行。
12. **会员 > 用户 > 添加用户**：为同事和会员的人员创建账号。[设置之后](#用-peeringdb-登录)，会员也可以用 PeeringDB 账号登录。
13. 设置每晚自动备份，见 [backup.md](backup.md#每晚自动备份)。

其余功能在你需要之前都是关闭或空白的：

- 会员标志，以及[自建页面](logos-and-pages.md)
- [页面上的公告，以及菜单中的链接](notices-and-links.md)
- 根据 sFlow 采样得出的[会员间流量](sflow.md)和 [BGP 会话](bgp-sessions.md)
- [延迟](latency.md)，以及[用 RIPE Atlas 测量的路径](ripe-atlas.md)
- [RIPE 数据库中的对象、AS 号名称、whois，以及与其他交换中心比较](registry.md)
- [PTR 记录](reverse-dns.md)、[登录交换机用的密码](device-logins.md)和[邮件列表](mailing-lists.md)
- [其他系统所获取数据的格式、自己的 BIRD 配置行，以及邮件的文字](templates.md)

有些内容一开始就对访客开放：交换中心的技术支持和账单联系方式、会员名录（包括[供网站使用的列表](logos-and-pages.md#供网站使用的会员列表)）、对等矩阵、各路由器的 Looking Glass、设为 **所有人** 可读的文档，以及 IX-F 格式的会员导出（包含会员的地址和交换中心的支持联系方式）。会员的联系方式需要登录才能看到。如果不希望公开，请检查 **设置** 中的 **会员**、**对等互联** 和 **会员导出**。流量图默认需要登录。

## 邮件

**管理 > 邮件服务器**：填写 **服务器地址**、**端口** 和 **加密**。**STARTTLS** 通常用 587 端口，**TLS** 用 465 端口，**不加密** 只允许用于本机的邮件服务。点 **保存** 后给自己发一封测试邮件，成功时页面显示“邮件已发往 …”。

设置邮件服务器之前，Peerloom 不会发送邮件，也不会留到以后再发。给新用户的链接会直接显示在屏幕上，由你转交。

之后发出的每封邮件都会列在 **管理 > 发件记录** 中，测试邮件除外。邮件服务器没有接收的邮件会在两天内反复重试，仍不成功就标为 **失败**，并出现在首页的待办里。

有些给运营人员的通知默认开启：交换机停止响应、IRR 更新失败、会员备注、会员修改账单信息或 MAC 地址。它们会发给所有运营人员或账务邮箱。运营人员把备注共享给会员时，该会员的管理员也会收到邮件。这些都可以在 **管理 > 设置 > 通知** 中调整。

端口将满、错误帧和流量异常变化的报告默认关闭。**流量 > 流量报告** 会显示每份报告目前的内容，可以立即发送，也可以按选定的日子和时间用邮件发送。

## 两步验证

**我的账号 > 安全 > 两步验证 > 开启两步验证**：用验证器应用扫描二维码，输入六位数字，然后把恢复码保存到手机以外的地方。恢复码只显示这一次。

要强制使用两步验证，请先为自己开启，再到 **管理 > 设置 > 登录规则** 打开 **运营人员必须使用两步验证**。尚未开启的人登录后只能进行设置。用 PeeringDB 登录是例外，见下文。

验证码与时间有关，请保持服务器时钟准确，例如使用 `systemd-timesyncd`。相差超过半分钟，验证码就会被拒绝。

有人无法登录时：

    sudo peerloom-run user unlock ada
    sudo peerloom-run user set-password ada
    sudo peerloom-run user set-password ada --remove-second-factor
    sudo peerloom-run user lift-two-step-rule

第一条解除因多次输错密码或验证码造成的锁定。第二条生成并显示一个新密码。第三条同时关闭此人的两步验证，适用于手机丢失又没有恢复码的情况。最后一条取消对所有角色的强制要求。

如果没有运营人员能登录来创建账号，或者要用脚本创建：

    sudo peerloom-run user create bob --name "Bob Smith" --email bob@example.net --role operator

命令会显示密码。为会员的人员创建时，用 `--member` 写上会员的代号，角色选择 `manager`（管理员）或 `viewer`（查看者）。

## 用 PeeringDB 登录

用户可以用 PeeringDB 账号代替密码登录。这项功能需要设置后才会开启，并且 Peerloom 的地址必须以 `https://` 开头。

1. 用属于交换中心的账号打开 <https://www.peeringdb.com/oauth2/applications/>，添加一个应用。Client type 选 **Confidential**，Authorization grant type 选 **Authorization code**，Algorithm 可以任选。
2. 应用里要填的回调地址可以在 **管理 > 设置 > PeeringDB** 看到，即本站地址加上 `/auth/login/peeringdb/callback`。
3. 保存应用之前，先复制 Client Secret。保存后 PeeringDB 只显示它的哈希值，用哈希值无法登录。
4. 在 Peerloom 的同一页面填写 Client ID 和 Client Secret，打开 **允许用 PeeringDB 登录** 并保存。
5. 在浏览器的无痕窗口中试一次。能够登录，或者提示你的邮箱在这里已经有账号，都说明登记正确。其他情况见[出问题时](#出问题时)。

**这种登录不要求验证码。** 无论是否开启了两步验证，也无论角色是否必须使用两步验证，用 PeeringDB 登录时都不会要求输入验证码；用密码登录时仍然需要。因此请提醒用户妥善保护 PeeringDB 账号，在 PeeringDB 那边也可以开启两步验证。

登录时会发生什么：

- 新用户会得到一个账号，可以访问 PeeringDB 上其所属 AS 号对应的所有正式会员和免费会员。会员必须处于正常状态，并且会员页面上的 **允许用 PeeringDB 登录** 已打开。**首次登录的人获得什么** 决定角色是查看者还是管理员，或者不通过这种方式创建账号。要成为管理员，还必须能在 PeeringDB 修改该网络
- 如果邮箱在这里已有账号，不会再创建一个。对方用密码登录后，可以在 **我的账号 > 安全** 关联 PeeringDB。关联后对方会收到一封提醒邮件，因为修改密码并不会关闭这种登录方式
- 当 PeeringDB 不再列出该网络时，通过它获得的权限会取消；如果没有剩下任何会员，账号会被删除。手动授予的权限保持不变。角色也保持不变，即使对方已不能在 PeeringDB 修改该网络
- **只有用 PeeringDB 登录时才会核对。** 如果对方在这里还有密码或 API 密钥，仍可继续使用。这样的用户离开所属网络后，请手动移除其权限
- 你或管理员移除的权限不会自动恢复，调低的角色也不会自动调回，都需要重新手动授予。对方中途解除了 PeeringDB 关联也一样，但从未关联过的用户除外
- 解除关联的用户不会再得到第二个账号，需要用密码登录，再重新关联 PeeringDB
- 这种登录最长保持十二小时，因为只有重新登录才能确认对方仍属于该网络。关闭此功能后，已有的登录最多保持到那时

以这种方式创建的用户没有密码。修改账号时，如果距上次登录已超过 15 分钟，需要重新用 PeeringDB 登录。他们可以在 **我的账号 > 安全** 设置密码；关闭此功能后则必须有密码，可以通过 **忘记密码？** 获取链接。

## 后台任务

不需要添加任何 cron 任务。**管理 > 后台任务** 列出所有任务和上次的结果，点 **立即运行** 可以马上执行：

| 任务 | 时间 | 内容 |
|---|---|---|
| **读取交换机** | 每 5 分钟 | 通过 SNMP 读取端口、速率和光模块 |
| **测量流量** | 每 5 分钟 | 读取流量计数器 |
| **学习 MAC 地址** | 每 10 分钟 | 读取会员端口上看到的地址 |
| **更新 IRR 列表** | 每 5 分钟检查一次有没有到期的会员，默认距上次刷新 6 小时到期 | 需要 `bgpq4` |
| **发送邮件** | 每 2 分钟 | 发送仍在等待的邮件 |
| **邮件报告** | 每 5 分钟检查一次有没有到期的报告 | 仅发送在 **流量 > 流量报告** 中开启的报告 |
| **账号维护** | 每 5 分钟 | 通知账号被锁定、API 密钥或应用密码即将到期的用户，清除过期链接 |
| **跟进 RIPE Atlas 测量** | 每 5 分钟 | 仅在有测量进行时 |
| **PTR 记录** | 每 6 小时，以及有更改后约一分钟 | 仅限在 **反向解析** 中开启的子网 |
| **汇总流量** | 每天 00:15（UTC） | 计算排名使用的每日数值 |
| **清理** | 每天 03:04（UTC） | 删除超过 **设置 > 数据保留** 期限的记录 |
| **跳线文件** | 每天 03:20（UTC） | 删除不再使用的文件 |
| **清理旧会话** | 每天 03:40（UTC） | 删除很久没有出现的 BGP 会话 |
| **核对 PeeringDB** | 每天 04:10（UTC） | 核对哪些会员已收录，仅在 **设置 > PeeringDB** 中允许查询后运行 |
| **核对 MANRS** | 每天 04:25（UTC） | 核对哪些会员参与，仅在 **设置 > 会员** 中开启后运行 |
| **发送注册库对象** | 每天 05:10（UTC） | 仅发送开启了 **每天自动发送变化** 的对象 |
| **AS 号名称** | 每周 | 仅在 **设置 > 外部查询** 中开启后运行 |
| **读取 RIPE Atlas 探针** | 每周 | 仅在 **设置 > RIPE Atlas** 中填写密钥后运行 |
| **网卡厂商列表** | 每周 | 仅在 **设置 > 端口** 中开启后运行 |

服务停止期间错过的任务会在下次启动时补上。备份不在这些任务里，[backup.md](backup.md) 中有定时备份的写法。

## 出问题时

先看这三项：

    systemctl status peerloom
    sudo journalctl -u peerloom -n 50
    curl http://127.0.0.1:8080/healthz

界面首页会列出需要处理的事项，**管理 > 后台任务** 会显示任务失败的原因。[采样](sflow.md)、[延迟](latency.md)、[RIPE Atlas](ripe-atlas.md#出问题时) 和 [PTR 记录](reverse-dns.md#出问题时怎么办)的问题，请看各自的文档。

| 现象 | 原因和处理 |
|---|---|
| 日志中有 `the secret must be 64 hexadecimal characters` | 提示里写明的 `PEERLOOM_SECRET` 或 `secret.key` 文件中不是有效的密钥，请放回正确的密钥 |
| 日志中有 `there is a database but no key` | `secret.key` 不见了，程序已生成新的密钥。停止服务，用原来的文件覆盖它 |
| `PEERLOOM_TRUSTED_PROXIES: ... no '/'` | 地址没有前缀长度，应写成 `198.51.100.4/32` |
| `curl: (7) Failed to connect` | 服务没有运行，原因见日志；或者 `PEERLOOM_ADDR` 写的是别的地址 |
| `address already in use` | 端口被其他程序或另一个 Peerloom 占用，请在 `PEERLOOM_ADDR` 中换一个 |
| `systemctl status` 显示 `Failed to load environment files` | `/etc/peerloom/peerloom.env` 不存在 |
| 登录后又回到登录页 | `PEERLOOM_URL` 以 `https://` 开头，却用 `http://` 打开了网页。请使用 `PEERLOOM_URL` 中的网址 |
| 保存时提示 “Cross-site request refused” | 代理没有传递 `Host` |
| 登录记录里都是代理的地址，或限制了来源的 API 密钥被拒绝 | 代理没有设置 `X-Forwarded-For`，或 `PEERLOOM_TRUSTED_PROXIES` 里没有代理的地址 |
| 上传失败，状态码 413 | 超过了代理或 **设置 > 文档** 中的上限 |
| 提示登录失败次数过多 | 等几分钟，或运行 `sudo peerloom-run user unlock 用户名` |
| 第一次登录就提示“来自这个地址的请求过多” | 在 Peerloom 看来所有人都来自同一个地址：`PEERLOOM_TRUSTED_PROXIES` 里没有代理。这时 `user unlock` 不起作用 |
| 提示“现在登录的人太多” | 同一时刻要核对的密码太多，可能是登录的人多，也可能是有人在猜密码。一分钟内会自行恢复 |
| 命令提示 `there is no database here` | 运行时漏写了前面的 `sudo peerloom-run` |
| PeeringDB 自己显示错误，没有返回 Peerloom | PeeringDB 不认识这个 Client ID，或者登记的回调地址与 **设置 > PeeringDB** 中显示的不完全一致 |
| 登录时提示“PeeringDB 没有正常答复” | 通常是服务器无法访问 `auth.peeringdb.com` 的 TCP 443 端口。具体原因写在日志中 `PeeringDB could not be asked` 之后 |
| 登录时提示“PeeringDB 不接受本站的请求” | Client Secret 有误，常见原因是复制了 PeeringDB 保存后显示的哈希值。请在那里设置新的 Client Secret，并在保存之前复制 |
| 两步验证的验证码被拒绝 | 服务器时钟不准，用 `timedatectl` 检查 |
| **更新 IRR 列表** 显示“服务器上没有安装 bgpq4” | 安装 `bgpq4`，或在 `PEERLOOM_BGPQ4` 中写明路径 |
| IRR 列表因为条目大量减少而没有采用 | 可能是注册库出了问题。确认新列表正确后运行 `sudo peerloom-run irr update --asn 64500 --accept-shrink` |
| 交换机没有响应 | 检查地址、团体名、交换机上的访问控制和防火墙的 UDP 161。`sudo peerloom-run switch poll sw1 --dry-run` 只读取，不保存 |
| 路由器一直显示 **尚未连接** | 更新脚本还没有在它的主机上运行过，见路由器页面的 **安装步骤** |
| 路由器显示 **超过一天未更新** | 主机上的定时任务没有运行，或者 API 密钥已到期。在那台主机上运行 `sudo systemctl start peerloom-router-update`，原因会出现在 `sudo journalctl -u peerloom-router-update` 里 |
| 路由器显示 **更新失败** | 原因显示在它的页面上。处理后，如果页面上有 **解除更新锁**，就点一下；没有的话，路由器会自动重试 |
| 没有流量图 | 需要两次读数才能得到第一个数值，请等十分钟。**流量 > 流量采集** 显示每台交换机的情况 |
