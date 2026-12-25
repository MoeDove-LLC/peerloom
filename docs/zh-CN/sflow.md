# 根据 sFlow 采样统计流量和 BGP 会话

交换机的计数器只知道一个端口有多少流量，不知道流量去了哪里。开启 sFlow 后，交换机每隔几千个帧会发送一个帧的头部副本。Peerloom 根据这些采样得出：

- 任意两个会员之间的流量，并区分 IPv4 和 IPv6
- 会员、端口或 VLAN 单独的 IPv4 或 IPv6 流量
- 全部会员单独的 IPv4 或 IPv6 流量小图，可按整个交换中心或某个 VLAN 查看
- 谁和谁建立了 BGP 会话，见 [bgp-sessions.md](bgp-sessions.md)

接收采样的机器上运行一个程序，把采样汇总后发送过来：

    switches --sFlow--> sflowtool --lines--> peerloom read-sflow --HTTPS--> Peerloom

有采集器上报之前，这些功能都不启用；收到第一批采样后，菜单里才会出现会员间流量的页面。

## 设置

1. 在交换机上为**会员端口的入方向**开启 sFlow，并把采样发送到采集器所在的机器，这样每个帧只会在一处被采样。无法排除核心端口的交换机也没有关系：从角色为 **骨干** 的端口或核心链路进入的采样，Peerloom 不会计入。采样的来源无法核实，请用防火墙限制只有交换机能访问采集器的端口（下文为 UDP 6343）。
2. 速率相同的端口请使用相同的采样率。一般可以从 10 Gbit/s 用 1/2000、100 Gbit/s 用 1/10000 开始。
3. 以运营人员身份在 **我的账号 > API 密钥** 中创建一个密钥，并限制为只能从采集器的地址使用。密钥最长一年有效，到期前会邮件提醒所有者。
4. 把 `peerloom` 程序复制到接收采样的机器，放在 `/usr/local/bin/peerloom`，那里不需要数据库和配置文件。然后运行读取程序：

       sflowtool -p 6343 -l | PEERLOOM_API_KEY=... peerloom read-sflow --server https://ixp.example.net

   把 `--server` 和网址换成 `--print`，就只显示结果而不发送，这是确认采样是否到达的最快方法。流量要等五分钟结束后才显示。`--no-sessions` 和 `--no-traffic` 可以分别关闭其中一项。
5. 在界面中打开 **流量 > 流量采集**，再打开 **流量采样（sFlow）**。页面会显示哪些交换机发来了采样、多少流量能对应到端口，以及其余部分的问题所在。

要让它一直运行，先把密钥存入只有 root 能读的文件。执行第二条命令后粘贴密钥，按回车，再按 Ctrl+D：

    sudo install -d -m 755 /etc/peerloom
    sudo sh -c 'umask 077; cat > /etc/peerloom/sflow.key'

然后创建 `/etc/systemd/system/peerloom-sflow.service`：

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

用 `sudo systemctl enable --now peerloom-sflow` 启动。正常时 `systemctl status peerloom-sflow` 显示 `active (running)`，界面里会出现这个采集器。

如果已经有其他程序在接收采样，可以用 `sflowtool -f` 把一份副本转发到另一个端口。可以有多个采集器，但每台交换机只能向其中一个发送，否则它的流量会重复计算。

## 采样如何对应到端口

一个采样包含交换机地址、VLAN 标签和两个 MAC 地址，Peerloom 需要认识全部三项：

- **交换机**：以采样的来源地址识别，请把它填写为交换机的管理地址或环回地址。只有一个基础设施时，未知交换机的采样也能对应，但这时无法识别它的骨干端口，从那里进入的帧会重复计入。
- **VLAN**：以该交换机所在基础设施中的标签识别。两个基础设施可以使用相同的标签。
- **MAC 地址**：先使用交换机报告的地址（后台任务 **学习 MAC 地址**），其余的使用为端口登记的地址。可以在 **设置 > 流量统计** 中改为只用其中一种。

不属于任何端口的地址会列在采样页面上，并注明从哪个交换机端口进入。多数情况是会员换了新路由器，在它的端口页面加上这个地址即可。

登记的地址会直接采信。如果允许会员自己登记（见 **端口规则**），就可能有人登记其他会员尚未登记的地址，从而看到对方的流量。请启用后台任务 **学习 MAC 地址**（优先使用交换机报告的地址），或为所有会员登记地址。会员更改地址时，运营人员会收到邮件。

地址在上报到达时查找。端口转给其他会员后，以前的流量仍然属于当时的使用者。

## 数值的含义

- 都是**估算值**：每个采样的包长乘以采样率。页面会注明可能误差，它由采样数量决定：100 个采样约为 20%，10,000 个约为 2%。流量很小时可能完全采样不到。
- 只统计 IPv4 和 IPv6 帧，而且只统计从一个会员端口到另一个会员端口的帧，因此所有对方的合计会略低于交换机在端口上的计数。
- 会员之间的 **接收** 和 **发送**，以页面所属的会员为准。端口、会员和 VLAN 页面上的 **流入** 仍然指交换中心收到的流量。
- 速率单位为比特每秒，总量单位为字节。旧系统把比特数标成了字节，会员间的总量因此显示为实际的八倍。Peerloom 显示的数值更小，但是正确的。
- 所有交换机都没有采样的时段是空白，不会显示为零。部分交换机没有采样时，图表会注明数值偏低。

会员间的数据按 5 分钟保留 2 天，按半小时保留 15 天，按 2 小时保留 62 天，按天保留 400 天；两个会员之间的每日合计长期保留。会员被删除后，它与其他会员之间的数据在最后一次有流量的 15 个月后清除。占用空间见 [conventions.md](../conventions.md#traffic)（英文）。

## 谁可以查看

**设置 > 流量统计 > 会员之间的流量** 决定谁可以查看所有会员的数据，默认每个会员只能看到自己的。双方都能看到彼此之间的流量。无论如何设置，私有 VLAN 的流量只对其中的会员可见，其他人看到的采样合计不包含这部分。单独的 IPv4 或 IPv6 图表遵循会员和 VLAN 的设置。

## 中断时会怎样

- 读取程序按所在机器的时钟每五分钟汇总一次再发送，请保证时钟准确，例如使用 `chrony`：结束时间比服务器时钟晚几分钟以上，或早于一天前的时段会被忽略。
- 服务器无法访问时，最多保留 500,000 行（占用内存约 100 MB），以后再发送。20,000 对端口双向都有流量时可保留一小时，大多数交换中心可保留一整天。Peerloom 接受 24 小时以内的时段。空间不足时先丢弃最早的数据，读取程序的日志和采样页面会显示丢失了多少采样。
- 正常停止时，会先发送当前时段已有的数据，下次启动后补上其余部分。程序崩溃时，最多丢失五分钟的采样。
- 如果因为没有收到响应而重复发送，只会计入一次。

## 从旧系统迁移

会员间的每日数据以及谁可以查看，会随 `import-legacy` 一起导入。按 IP 版本区分的流量图在旧采集程序的 RRD 文件里，可以用 `import-traffic --sflow` 导入，见 [traffic-history.md](traffic-history.md#怎么做)。旧的采集程序和这些文件不会被改动，两个采集程序可以同时运行：用 `sflowtool -f` 转发采样即可。旧程序查询的 `/admin/api/v4/sflow-db-mapper/learned-macs` 和 `configured-macs` 仍然可用。

指向旧的会员间流量页面的链接会转到新页面。图表地址 `/grapher/p2p`、`/grapher/multip2p`、`/grapher/vlaninterface` 和 `/grapher/vlan` 仍然可用，支持 `type=png`、`json`、`log`、`svg` 和 `csv`，不支持 `rrd`。

## 接口

其他采集器可以用运营人员的 API 密钥上报流量：

    POST /admin/api/v4/sflow/traffic
    Authorization: Bearer <key>

    {"run": "f3k9x2", "end": "2026-01-01T12:05:00Z", "portion": 1, "last": true, "agents": ["198.51.100.10"], "lost": 0,
     "rows": [{"agent": "198.51.100.10", "port": 17, "vlan": 10, "src": "001122334455", "dst": "66778899aabb", "proto": 4, "bytes": 6144000, "packets": 4096, "samples": 1}]}

| 字段 | 含义 |
|---|---|
| `run` | 采集器启动时自行选定的文字，最长 64 个字符 |
| `end` | 时段的结束时间，必须是五分钟的整数倍，最早为 24 小时前 |
| `portion` | 分批编号，从 1 开始，同一 `run` 在同一时段内不能重复使用。`run`、`end` 和编号都相同的只计一次 |
| `last` | 该时段的最后一批，收到后开始汇总 |
| `agents` | 该时段内收到过数据的所有交换机，包括没有流量的 |
| `lost` | 上次上报以来丢弃的采样数 |
| `rows` | 每次最多 5000 行、1 MB。`port` 是帧进入的接口编号，`vlan` 是标签，`proto` 为 4 或 6。`bytes` 和 `packets` 代表全部帧，而不只是被采样的帧 |

同一时段的各批会累加。没有 `run` 和 `rows` 的请求只表示采集器在运行。

返回内容统计采样数：

    {"accepted": 120, "ignored": 3, "reasons": {"unknown_mac": 3}, "repeated": false}

| 原因 | 含义 |
|---|---|
| `invalid` | MAC 地址、数值或交换机地址不合理 |
| `time` | 时段超过一天，或在未来 |
| `unknown_agent` | 有多个基础设施，而没有交换机使用此地址 |
| `unknown_vlan` | 标签不属于该基础设施的任何 VLAN，或没有标签且无法根据地址判断 |
| `unknown_mac` | 有一个地址不属于此 VLAN 上的任何端口 |
| `core_port` | 帧来自其他交换机，已在那里计入 |
| `group` | 帧有多个接收方 |
| `same_port` | 两个地址在同一端口 |
