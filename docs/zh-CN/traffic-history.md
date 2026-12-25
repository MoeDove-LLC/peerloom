# 旧系统的流量历史

`peerloom import-traffic` 读取旧系统 IXP Manager 中 MRTG 保存流量图的文件，把这些数据接在 Peerloom 自己的数据之前。导入后，交换中心、基础设施、机房、交换机、会员、端口和核心链路的流量图都可以接着往前看，包括比特、数据包、广播包、错误帧和丢弃帧。

文件只读不写，Peerloom 自己测得的数据始终保持不变。导入时服务可以继续运行，命令也可以重复执行，已有的数据不会重复添加。

## 什么时候做

请在迁移当天完成。MRTG 的五分钟数据只保留两天，半小时数据保留两周，两小时数据保留两个月，每日数据保留两年。复制文件时已经超过期限的部分，只能以更长的时间间隔导入。

1. 用 `import-legacy` 导入数据库，见 [upgrade.md](upgrade.md)。文件名由会员和端口的编号组成，导入数据库时会保留这些编号。手工新建的 Peerloom 编号不同，因此命令会拒绝执行。如果当时导入数据库所用的版本还没有这个命令，也会拒绝。
2. 启动 Peerloom，等到 **流量 > 流量采集** 中的交换机出现数据，大约需要十分钟。在此之前请让 MRTG 继续运行。
3. 按下面的步骤复制文件并运行命令。

如果文件复制得更早，在文件末尾和 Peerloom 的第一个数据之间会有一段空白。再复制一次并重复执行命令即可补上。

## 怎么做

这个目录在旧系统的 `.env` 中叫作 `GRAPHER_BACKEND_MRTG_LOGDIR`，`import-legacy` 的报告也会写出它的位置。目录里有 `ixp`、`infras` 和 `members`。把它复制到本服务器，并让 Peerloom 能够读取：

    sudo install -d -m 700 /srv/old-mrtg
    sudo rsync -a old.example.net:/srv/mrtg/ /srv/old-mrtg/
    sudo chown -R peerloom: /srv/old-mrtg

先查看，再导入：

    sudo peerloom-run import-traffic --mrtg /srv/old-mrtg --dry-run
    sudo peerloom-run import-traffic --mrtg /srv/old-mrtg

有 500 个端口的交换中心大约需要几分钟。完成后，**流量 > 流量采集** 会显示历史从哪天开始，每张流量图下方会注明哪个时间之前的数据来自旧系统。

如果旧系统还用 sFlow 采样统计过会员之间的流量，请把那个目录也复制过来。它叫作 `GRAPHER_BACKEND_SFLOW_ROOT`，里面有 `ipv4` 和 `ipv6`：

    sudo peerloom-run import-traffic --sflow /srv/old-sflow --dry-run

这会导入会员、VLAN 以及端口各 VLAN 按 IP 版本区分的流量图，以及每两个会员之间每天的流量。完成后请删除这些副本。

## 阅读报告

表格列出文件数、曲线数和新增数据的数量，以及最早的数据从哪天开始。一条曲线指同一对象的一组流量图，例如一个端口。表格下方列出没有导入的内容：

| 报告中的原因 | 含义 |
|---|---|
| `names a record that is gone` | 会员、端口或交换机在旧系统中已删除，或在迁移之后已删除 |
| `is about a port that belonged to another member then` | 这部分数据不给任何人看，运营人员也看不到，因为端口现在的使用者不应看到前一个会员的流量。前一个会员的总流量图中仍包含它 |
| `holds no values` | 端口从未使用过 |
| `was written by a kind of computer whose layout is not known`，或文件不完整 | 这类文件是写入它的机器的内存副本。请在那台机器上运行 `rrdtool dump FILE.rrd > FILE.xml`，把结果放到原文件旁边，再执行一次命令 |
| `is the graph of a trunk` | trunk 是在旧系统的配置文件中手工设置的，现在由核心链路代替 |
| `holds several VLANs with the same tag together` | 不同基础设施使用相同的 VLAN 标签时，旧系统把它们的流量加在了一起 |

`Nothing was new for ... series` 表示这些曲线之前已经导入过，或者 Peerloom 自己的数据已经覆盖了文件中的时间。

## 有哪些不同

- **日期**：文件和 Peerloom 都以 UTC 零点作为一天的开始。
- **迁移当天**：由两个系统的测量结果合并而成，几天后再导入也一样。
- **数据包**：MRTG 只统计单播包。Peerloom 还统计广播和组播，因此曲线从自己的数据开始会略高一些。
- **总量**：旧系统把隔离测试中的端口计入交换中心的流量，Peerloom 不计入。
- **较早日期的细节**：三周前的某一天会以两小时为间隔显示，因为 MRTG 没有保留更短的间隔。Peerloom 自己的半小时数据保留两个月。
- **较早日期的总量**：复制文件时已超过两个月的日期，文件中只有平均值，没有记录当天实际测量了多长时间，因此总量按全天计算，与旧系统相同。
- **日志文件**：没有使用 RRDtool 的 MRTG 会用零填充端口开始统计之前的时间，这些零不会导入。
- **会员按 IP 版本区分的流量**：如果会员有多个 VLAN，较长间隔的峰值是确实出现过的数值，实际峰值可能更高，因为文件没有记录各 VLAN 是否同时繁忙。
- **会员之间的流量** 按天导入。更短的间隔以及按 VLAN 区分的图，从本系统收到第一批采样开始。

旧数据库中的 `traffic_daily` 和 `traffic_daily_phys_ints` 表不会使用。这两张表的每一行统计的是凌晨两点之前的 33 小时，而不是一天，因此同一个峰值会出现在两行里，多天相加时有些小时会重复计算。文件中有准确的每日数据。如果文件已经丢失，请保留旧数据库以便查阅这些数字。

每条曲线的历史起初约占 250 KB，较短间隔的数据过期之后，会减少到三分之一以下。
