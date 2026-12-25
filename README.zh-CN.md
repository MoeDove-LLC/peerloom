# Peerloom

Peerloom 是互联网交换中心的管理平台，管理会员、端口与地址、交换机和路由服务器；会员也可以自己登录，查看信息并修改允许修改的内容。整个平台就是一个程序，自带中英文网页界面，数据保存在 SQLite 文件里。在 Linux 服务器上直接运行，不需要 PHP、MySQL 或消息队列。

如果你正在使用 [IXP Manager](https://github.com/inex/IXP-Manager)（文档中称为“旧系统”），数据可以迁移过来。原有的 API 密钥继续有效，路由器主机、监控和其他脚本用到的接口地址大多保持不变，不再提供的地址见[这份清单](docs/removed-addresses.md)。

Peerloom 是重新实现的软件，代码、文字和界面设计都是新的。旧系统的工作方式，以及其他系统对它的要求，是通过阅读它的源代码了解的，那份源代码使用同样的许可证。两个项目之间没有从属关系。

[English](README.md)

## 现在能做什么

- **会员**：资料、联系人、账单信息、备注、文档、带标志的公开名录、分销商，会员的人员有自己的界面
- **网络**：基础设施、机房、机柜、通过 SNMP 读取的交换机、端口和链路聚合、VLAN 及其 IPv4/IPv6 地址、MAC 地址、核心链路、配线架，以及跳线和授权书
- **路由服务器**：为 BIRD 2.14 以上版本和 BIRD 3 生成配置，支持路由服务器、路由收集器和 AS112，按 IRR 和 RPKI 过滤，会员可以自己设置过滤规则；另有 Looking Glass、每个会员的会话状态，以及让两台配对路由器轮流更新的脚本
- **对等互联**：对等矩阵根据 sFlow 采样显示哪些会员之间已经建立对等；会员可以在对等管理里互相联系；还可以借助 RIPE Atlas 测量两个会员之间的流量是否在两个方向上都经过交换中心
- **流量**：通过 SNMP 测量，提供会员、端口、交换机、机房和整个交换中心的流量图；根据 sFlow 采样估算会员之间的流量，以及按 IP 版本区分的流量；在一页里查看所有会员的小图；用网络拓扑图显示交换机和核心链路的占用程度；通过邮件报告端口将满、错误帧和流量异常变化
- **延迟**：会员地址对 ping 的响应时间，可以自己测量，也可以沿用 Smokeping
- **注册库和其他交换中心**：根据会员记录生成 RIPE 数据库和其他路由注册库中的对象，AS 号名称和 whois 查询，以及与其他交换中心的会员列表比较
- **自建页面、公告和链接**：交换中心自己撰写的页面，显示在登录页面、会员首页等位置的文字，以及菜单中的链接，都可以分别填写中文和英文
- **与其他系统配合**：IX-F 会员导出，供交换中心网站使用的会员列表，带密钥的 API，通过 RADIUS 或 TACACS 登录交换机等系统的密码，供 Mailman 使用的订阅者名单，供 Nagios、MRTG、Smokeping、sFlow 和反向解析使用的配置，以及供自动化配置工具使用的数据
- **自定义模板**：自行决定其他系统所获取数据的格式，在路由器和 MRTG 的配置中加入自己的配置行，改写每封邮件的文字。界面本身的文字不能修改
- **反向解析**：为端口的主机名维护 PTR 记录，可以自动同步到 Cloudflare，也可以由自己的域名服务器读取
- **日常运维**：供规划和报告使用的统计数据、运营人员和会员人员的角色、两步验证、用 PeeringDB 登录、审计日志、后台任务、可以查到结果的发件记录、备份命令

## 不能做什么

不为 BIRD 1、FRR、OpenBGPD 等其他路由软件生成配置，只能登记这类路由器。只通过 SNMP 2c 读取交换机，从不修改交换机上的任何设置。

与旧系统相比，目前缺少：在界面中把“会员”换成别的叫法、自定义会员名称的显示格式，以及手动为 MRTG 填写的中继链路流量图。

与脚本有关的细节见 [removed-addresses.md](docs/removed-addresses.md)（英文）。旧系统中哪些设置在这里没有对应项，导入报告会逐一列出。

Peerloom 设计为在单台服务器上运行。

## 五分钟试用

需要 Go 1.27.5 以上、Node.js 22.12 以上（或 20.19）和源代码。所有数据都在 `data` 目录里，在你配置之前，程序不会连接任何其他系统。

    (cd web && npm ci && npx vite build)
    go build -o bin/peerloom ./cmd/peerloom
    bin/peerloom init --exchange "Example IX" --username ada --email ada@example.net
    bin/peerloom serve

如果下载依赖很慢或连接不上，[安装文档](docs/zh-CN/install.md#安装程序)里有使用镜像的方法。

`init` 会显示一个只出现一次的密码，`serve` 启动后会输出一行 `listening`。用浏览器打开 <http://127.0.0.1:8080>，以 `ada` 登录（如果程序运行在另一台机器上，先转发端口：`ssh -L 8080:127.0.0.1:8080 主机名`），然后按[界面中的初始设置](docs/zh-CN/install.md#界面中的初始设置)继续。手头没有交换机时，可以用“手动填写”添加一台，再给它加几个端口。想重新开始，停止服务并删除 `data` 即可。

## 文档

| | |
|---|---|
| [安装](docs/zh-CN/install.md) | 系统服务、反向代理、邮件和后台任务，以及出问题时怎么查 |
| [迁移与升级](docs/zh-CN/upgrade.md) | 一步步替换旧系统、切换路由服务器、如何退回，以及升级 Peerloom 本身 |
| [流量历史](docs/zh-CN/traffic-history.md) | 导入旧系统的流量图 |
| [备份与恢复](docs/zh-CN/backup.md) | 哪些数据必须一起保存、密钥、如何验证备份 |
| [标志和自建页面](docs/zh-CN/logos-and-pages.md) | 会员和交换中心的标志、自己撰写的页面、在网站上展示会员 |
| [公告和链接](docs/zh-CN/notices-and-links.md) | 交换中心显示在页面上的文字，以及菜单中的链接 |
| [自定义模板](docs/zh-CN/templates.md) | 其他系统所获取数据的格式、BIRD 和 MRTG 配置中的自定义行、邮件文字 |
| [sFlow 采样](docs/zh-CN/sflow.md) | 会员之间的流量，以及读取采样的程序 |
| [从 sFlow 发现 BGP 会话](docs/zh-CN/bgp-sessions.md) | 为对等矩阵提供数据 |
| [延迟](docs/zh-CN/latency.md) | 测量会员地址的响应时间，或继续使用 Smokeping |
| [网络拓扑图](docs/zh-CN/maps.md) | 自带的拓扑图显示什么，以及如何显示其他程序绘制的拓扑图 |
| [用 RIPE Atlas 测量路径](docs/zh-CN/ripe-atlas.md) | 测量会员之间的流量是否在两个方向上都经过交换中心 |
| [注册库对象、AS 号名称和其他交换中心](docs/zh-CN/registry.md) | RIPE 数据库中的对象、名称和 whois 查询、与其他交换中心比较 |
| [反向解析](docs/zh-CN/reverse-dns.md) | 在 Cloudflare 或自己的域名服务器上维护 PTR 记录 |
| [登录交换机和其他系统](docs/zh-CN/device-logins.md) | 应用密码、RADIUS 和 TACACS |
| [邮件列表](docs/zh-CN/mailing-lists.md) | 谁想订阅哪个列表，以及用于 Mailman 的脚本 |
| [继续使用 MRTG](docs/zh-CN/mrtg.md) | 供同时保留 MRTG 的交换中心生成配置 |
| [不再提供的地址](docs/removed-addresses.md) | 供写脚本的人参考（英文） |
| [开发约定](docs/conventions.md) | 供修改程序的人参考（英文） |

## 编译和修改

程序里包含网页界面，所以要先构建界面。Go 会自动下载依赖；设置 `CGO_ENABLED=0` 时不需要 C 编译器。

    (cd web && npm ci && npx tsc --noEmit && npx vite build)
    go vet ./... && go test ./...
    CGO_ENABLED=0 go build -trimpath -o bin/peerloom ./cmd/peerloom

代码的组织方式，以及需要 BIRD 和 MySQL 的可选测试，见 [conventions.md](docs/conventions.md)。

## 许可证

Copyright (C) 2026 MoeDove LLC 及 Peerloom 贡献者。

本软件基于 [IXP Manager](https://github.com/inex/IXP-Manager)，Copyright (C) 2009 - 2025 Internet Neutral Exchange Association Company Limited By Guarantee。自 2026 年 12 月 24 日起用 Go 和 TypeScript 重新编写，哪些沿用 IXP Manager、哪些做了改动，见 [COPYRIGHT](COPYRIGHT)。

与 IXP Manager 一样，Peerloom 是自由软件，仅限 GNU 通用公共许可证第 2 版（GPL-2.0-only），不提供任何担保，见 [LICENSE](LICENSE)。无论是否修改，再次分发时都必须使用同一许可证，保留这些声明，并提供源代码。

程序中包含的第三方库和字体各有自己的许可证，都与 GPL 第 2 版兼容，全文见 [THIRD-PARTY-NOTICES](THIRD-PARTY-NOTICES)。编译好的程序也带有这些内容，可以用 `peerloom licenses` 或网址 `/licenses.txt` 查看。
