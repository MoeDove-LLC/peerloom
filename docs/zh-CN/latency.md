# 测量延迟

Peerloom 可以显示会员地址对 ping 的响应时间和丢包情况。ping 由一台在对等局域网内有地址的主机发出，可以就是服务器本身，也可以是另一台机器，不需要安装其他程序。

    peerloom measure-latency --ping--> 会员的地址
              |
              +--HTTPS--> Peerloom

如果已有 Smokeping 并想继续使用，请看[最后一节](#继续使用-smokeping)。

## 设置

1. 以运营人员身份在 **我的账号 > API 密钥** 中创建一个密钥，并限制为只能从测量主机的地址使用。密钥最长一年有效，到期前会邮件提醒所有者。
2. 把 `peerloom` 程序复制到测量主机，放在 `/usr/local/bin/peerloom`，那里不需要数据库和配置文件。
3. 把密钥存入只有 root 能读的文件。执行第二条命令后粘贴密钥，按回车，再按 Ctrl+D：

       sudo install -d -m 755 /etc/peerloom
       sudo sh -c 'umask 077; cat > /etc/peerloom/latency.key'

4. 允许没有特权的程序发送 ping。许多系统默认已经允许，这时 `cat /proc/sys/net/ipv4/ping_group_range` 显示 `0 2147483647`。否则执行：

       echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/60-ping.conf
       sudo sysctl -p /etc/sysctl.d/60-ping.conf

   这个参数对 IPv6 同样有效。
5. 试运行。以下命令只测量一次，约需半分钟，以表格显示结果，不会上报：

       sudo peerloom measure-latency --server https://ixp.example.net --key-file /etc/peerloom/latency.key --print

6. 创建 `/etc/systemd/system/peerloom-latency.service`：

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

   用 `sudo systemctl enable --now peerloom-latency` 启动。
7. 打开 **流量 > 延迟**。五到十分钟后，这里会列出所有地址，情况最差的排在最前面，并显示测量主机。

主机没有地址的网络会被略过，因为经过路由器时，路由器本身的延迟也会被算进去。每个独立的局域网都需要运行一次这个程序。如果两台主机测量同一个地址，每五分钟以先到的结果为准。

## 测量内容

| | |
|---|---|
| 测量哪些地址 | 端口有已连通的链路，启用了相应的 IP 版本，并开启了 **使用 ping 监控**。私有 VLAN 中的地址不测量，已暂停或已离开的会员也不测量 |
| 频率 | 每五分钟向每个地址发送 20 次请求，每 14 秒一次。发往不同地址的请求均匀分布：有 500 个地址时，每秒约发送 36 个小包 |
| 何时算丢包 | 三秒内没有响应 |
| 保存内容 | 最快、中位数和最慢的响应时间，以及请求数和响应数。五分钟的数据保留 14 天，半小时的保留两个月，两小时的保留 13 个月，每天的长期保留。五年后每个地址在 `traffic.db` 中约占 0.4 MB |
| 以谁的时钟为准 | 服务器的时钟，测量主机的时钟不准也没有影响 |

图表中的空白表示没有测量。完全没有响应的地址没有曲线，但图表下方会有一条占满高度的红色柱。

路由器只在空闲时响应 ping，个别响应慢或丢失说明不了问题，请关注持续的变化。

如果局域网中某个 IP 版本的地址超过 1000 个左右，Linux 默认的邻居表就不够用，程序会在日志中写下 “some requests could not be sent”。请在测量主机上调高上限：

    printf 'net.ipv4.neigh.default.gc_thresh3 = 8192\nnet.ipv6.neigh.default.gc_thresh3 = 8192\n' | sudo tee /etc/sysctl.d/61-neighbours.conf
    sudo sysctl -p /etc/sysctl.d/61-neighbours.conf

服务器无法访问时，程序会保留一天的结果，之后再发送。如果期间程序重新启动，这些结果就会丢失。服务器拒绝密钥时，程序会报错退出。

## 谁可以查看

由 **管理 > 设置 > 流量统计** 决定：默认每个会员可以在端口页面上查看自己端口的延迟，运营人员可以查看全部。如果对其他人开放，在某个会员的流量页面上选择端口后就能看到。

`/grapher/latency?id=...&protocol=ipv4&period=3hours` 返回可以嵌入其他网页的图片。`id` 是 VLAN 接口的编号，与旧系统相同；`period` 可以是 `3hours`、`30hours`、`10days` 或 `1year`；`type` 还可以是 `svg`、`json`、`log` 或 `csv`。

## 接口

也可以由其他程序测量，需要运营人员的 API 密钥：

    GET /admin/api/v4/latency/targets

    {"now": 1767268800, "targets": [{"id": 12, "family": 4, "address": "192.0.2.1", "name": "Example Net", "vlan": "Peering LAN"}]}

    POST /admin/api/v4/latency/results

    {"time": 1767268800, "host": "probe1", "elsewhere": 0, "results": [{"id": 12, "family": 4, "address": "192.0.2.1", "sent": 20, "received": 19, "lowest": 0.21, "median": 0.34, "highest": 2.9}]}

`time` 是这五分钟结束时的 Unix 时间（秒），必须是 300 的倍数。响应时间以毫秒为单位。没有测量的地址请不要列出，`"received": 0` 表示没有响应。返回内容说明采用了多少：

    {"accepted": 1, "ignored": 0, "reasons": {}}

| 原因 | 含义 |
|---|---|
| `invalid` | 数值不合理 |
| `time` | 超过两天，或时间在未来 |
| `unknown_address` | 端口现在使用其他地址，或没有地址 |
| `former_holder` | 这五分钟内，地址还属于其他使用者 |
| `not_measured_here` | 该地址已不在测量范围内 |

## 继续使用 Smokeping

`/admin/api/v4/grapher/config?backend=smokeping&vlanid=2&protocol=ipv4` 仍然返回某个 VLAN 的测量目标，参数 `probe`、`level` 和 `template` 与以前相同。在服务器上，`sudo peerloom-run smokeping-config --vlan 2 --protocol ipv4` 输出同样的内容。会员、VLAN 和端口导入后编号不变，因此 Smokeping 的数据文件可以继续使用。

在 **管理 > 设置 > 流量统计** 中填写 Smokeping 的地址。如果某个局域网有专用的 Smokeping，请在该 VLAN 的设置中填写。对于 Peerloom 没有测量值的地址，端口页面会显示 Smokeping 的图片，`/grapher/latency` 也会返回这些图片。图片由服务器获取，因此 Smokeping 不必对会员开放。

图片的位置是 `infra_<编号>.vlan_<编号>.vlanint_<编号>_ipv4`。与以前一样，上面两级需要自己写入 Smokeping 的 Targets，编号是基础设施和 VLAN 的编号，再引入下面的文件：

    + infra_1
    menu = First infrastructure

    ++ vlan_2
    menu = Peering LAN
    @include targets-vlan2-ipv4.cfg
    @include targets-vlan2-ipv6.cfg

每个地址以 `+++` 开头，位于 VLAN 的下一级。`level` 用于其他结构。
