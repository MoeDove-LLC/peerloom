# 自定义模板

不修改程序，就可以改变三类内容：监控系统、域名服务器等其他系统所获取数据的格式，路由器和 MRTG 配置中自行添加的配置行，以及邮件的文字。都在 **管理 > 自定义模板** 中设置。

内置文本保留在程序里，会随升级不断改进；自定义的内容不会随升级变化，所以只改真正需要的部分即可。

不能使用的模板不会被保存。每个模板在保存之前都会用现有数据试运行，编辑时下方的预览会随时显示结果。

## 机器接口

| 输出 | `/admin/api/v4` 之后的地址 |
|---|---|
| Nagios：会员 | `/nagios/customers/{vlan}/{protocol}/{template}` |
| Nagios：交换机 | `/nagios/switches/{infra}/{template}` |
| Nagios：BIRD 进程 | `/nagios/birdseye-daemons/{template}` 和 `/nagios/birdseye-daemons/{template}/{vlan}` |
| Nagios：BGP 会话 | `/nagios/birdseye-bgp-sessions/{vlan}/{protocol}/{type}/{template}` |
| 反向解析 | `/dns/arpa/{vlan}/{protocol}/{template}` |
| TACACS 用户 | `/user/formatted/{priv}/{template}`，见 [device-logins.md](device-logins.md#供-tac_plus-使用的名单) |
| Smokeping 目标 | `/grapher/config?backend=smokeping&vlanid={vlan}&protocol={protocol}&template={template}`，见 [latency.md](latency.md#继续使用-smokeping) |
| TACACS 用户，见 [device-logins.md](device-logins.md) | `/user/formatted/{priv}/{template}` |
| Smokeping 目标，见 [latency.md](latency.md) | `/grapher/config?backend=smokeping&vlanid={vlan}&protocol={protocol}&template={template}` |

花括号中的部分要换成实际的值：

| | |
|---|---|
| `{vlan}`、`{infra}` | VLAN 或基础设施的编号，见它的页面地址 |
| `{protocol}` | `4` 或 `6`，Smokeping 用 `ipv4` 或 `ipv6` |
| `{type}` | `1` 是路由服务器，`2` 是路由收集器，`3` 是 AS112，`99` 是其他路由器 |
| `{priv}` | `3`，即运营人员 |

地址中的 `{template}` 指定模板。`default` 是内置模板，反向解析的内置模板叫 `bind`。自定义模板的名称由小写字母、数字和连字符组成，数量不限，例如一个给 Nagios、一个给 Icinga。

编辑时从内置文本的副本开始，预览可以选择某个 VLAN 或基础设施。预览 TACACS 用户时不显示任何人的哈希值。

- 不存在的名称返回 404。
- 如果模板后来无法使用，例如升级后某个字段变了，会返回 500 和一句说明，绝不会返回不完整的文件。请在脚本中使用 `curl --fail`，这样原有文件会保留。页面上也会标出这样的模板。
- JSON、YAML 和会员数据导出没有模板。

### 完整的反向区域文件

内置文本只写 `PTR` 记录，供你自己的区域文件引用。下面的模板会写出完整文件：

    $TTL 86400
    @ IN SOA ns0.example.net. hostmaster.example.net. ( {{.Serial}} 43200 7200 1209600 7200 )
      IN NS ns0.example.net.
      IN NS ns1.example.net.
    {{range .Records}}{{if .Usable}}{{.Arpa}} IN PTR {{.Hostname}}.
    {{end}}{{end}}

BIND 不接受的主机名，`.Usable` 为假。只要有一行这样的记录，整个区域都无法加载。

## 路由器配置中的自定义行

路由器的配置由 Peerloom 完整生成，你可以在五个位置加入自己的配置行。继续使用 MRTG 时，它的配置还有 **MRTG，开头** 和 **MRTG，末尾** 两个位置，见 [mrtg.md](mrtg.md#自己的配置行)。

| 位置 | 路由器 | 用途 |
|---|---|---|
| 会话之前 | 全部 | 函数、静态路由、非会员邻居、`include` |
| 导入，检查之前 | 路由服务器、路由收集器 | 针对每个会员会话：替无法自行设置的会员添加 community，或拒绝某些路由 |
| 导入，检查之后 | 路由服务器、路由收集器 | 针对每个会话；在路由服务器上只处理通过检查的路由 |
| 向会员导出 | 路由服务器 | 针对每个会话，在会员自己的规则之后 |
| 末尾 | 全部 | 其他协议，例如监控 |

配置行可以用于全部路由器、某一类路由器或单台路由器；针对会话的配置行还可以限定某个 AS 号。在“会话之前”定义的函数，其他位置都能使用。

**过滤器里的 `accept` 和 `reject` 会立即结束过滤。** `return` 只能用在函数里，写在过滤器中会被拒绝。在检查之前写 `accept`，路由会不经任何检查直接进入，路由服务器还会把它通告给会员。预览会对此给出警告，路由器页面也会注明。

预览会显示某台路由器的配置，并标出自定义行。如果 Peerloom 服务器上装有与路由器主版本相同的 BIRD，还会用它读取一遍，BIRD 拒绝的配置行不会被保存。检查时不会启动任何服务，也不会打开其他文件，所以 `include` 引用的文件不在检查范围内。程序会按名称以及在 `/usr/sbin`、`/usr/local/sbin` 中查找 BIRD，其他位置请用 `PEERLOOM_BIRD` 指定。

配置行可以先保存而不启用，未启用时不会试运行。如果某些配置行（例如函数）仍被其他配置行使用，就不能先删除、移动或停用它们，前提是本机装有 BIRD，能够检查出来。

如果本机没有 BIRD，配置只由路由器自己检查。路由器拒绝新配置时会继续使用现有配置，与它配对的路由器会等到有人处理后再更新。

如果配置行后来出错，路由器拿不到新配置，会继续使用现有配置并报告失败，首页会像其他故障一样显示；没有这些行的路由器不受影响。路由器页面会列出它包含的自定义行。配置行所指定的路由器或 VLAN，要先处理这些行才能删除。

**不要把密钥写进配置行。** 密钥会因此出现在审计日志里，所以 Peerloom 会拒绝，写在注释里也一样。请把这个邻居写进路由器上的文件，再引用该文件：

    include "/etc/bird/{{.Router.Handle}}-local.conf";

几个例子：

    # 导入，检查之前，限定某个 AS 号：不向 AS64500 通告它的路由
    bgp_community.add((0, 64500));

    # 向会员导出，限定某个 AS 号：它不需要 AS64500 的路由
    if bgp_path.first = 64500 then reject;

    # 末尾，用于 IPv4 路由收集器：把全部路由发给监控系统
    protocol bgp monitoring_station {
      local LOCAL_IP as LOCAL_AS;
      neighbor 192.0.2.99 as 64512;
      ipv4 { import none; export all; };
    }

## MRTG 配置中的自定义行

[继续使用 MRTG](mrtg.md) 的交换中心还可以在两个位置加入配置行：**MRTG，开头** 用于 MRTG 的设置，**MRTG，末尾** 用于自己添加的目标，例如 trunk。预览会显示完整的文件，标出自定义行，并隐藏 SNMP 团体名。

## 邮件

每封邮件都有内置的中英文文本，自定义文本会替换对应语言的内置文本。点击**恢复内置文本**会删除自定义文本。

- 带有一次性链接的邮件（例如邀请）必须包含该链接，否则 Peerloom 不会保存。
- 如果发送邮件时自定义文本出错，会改发内置文本，因为有人在等这封邮件。页面上会标出这段文本。
- **欢迎邮件**可以使用会员的全部连接信息：每个 VLAN 的地址，以及需要建立会话的路由服务器、路由收集器和 AS112 路由器的名称、地址和 AS 号。邮件中从不包含 MD5 密钥，只说明会员在哪里可以查看。发送之前仍会先显示给你确认。
- 跳线相关邮件的文本在**配线架 > 授权书和邮件**中。

## 模板写法

模板采用 [Go 模板](https://pkg.go.dev/text/template)语法。双花括号中的内容会被替换，其余文字原样输出：

| | |
|---|---|
| `{{.Site}}` | 字段的值 |
| `{{if .Ping}}…{{else}}…{{end}}` | 字段有值时才输出 |
| `{{if eq .Tag 10}}…{{end}}` | 字段等于指定值时才输出。`ne`、`lt`、`gt`、`and`、`or`、`not` 用法相同 |
| `{{range .Ports}}…{{end}}` | 对列表的每一项各输出一次 |
| `{{$.Site}}` | 在列表内部引用外层字段 |
| `{{/* … */}}` | 注释 |
| `{{- .Site -}}` | 连字符会去掉那一侧的空白和换行 |

编辑框旁边列出了模板可用的全部字段、它们在预览中的值，以及可用的函数。点击字段可以插入到文本中。

模板只能读取提供给它的数据，不能访问文件、数据库或其他服务器。字段中没有密码和 MD5 密钥。每次执行最长 5 秒，输出最多 16 MB。用 `define` 定义的部分不能引用自己。

## 从旧系统迁移

旧系统用“皮肤”（skin）替换程序的整个文件。这些文件是 PHP，无法在这里运行。如果把 `resources/skins` 与其他文件一起复制过来，导入报告会逐个列出这些文件，并说明它们在这里由什么代替。不含程序代码的 BIRD 配置行会被导入，但处于未启用状态，请先查看。

常见需求对照：

| 旧系统 | 这里 |
|---|---|
| 新账号的第一封邮件 | **邮件**，新账号 |
| 自己的欢迎邮件，包含每个 VLAN 的地址和对等方 | **邮件**，欢迎邮件 |
| 带信头、地址、有效期和义务说明的授权书 | **配线架 > 授权书和邮件** |
| 跳线邮件的文字和落款 | **配线架 > 授权书和邮件** |
| 在路由收集器上标记来自自有路由服务器的路由 | 已内置。其他路由可以用“检查之前”的配置行 |
| AS112 服务器上用 `include` 引用本地邻居 | “会话之前”的配置行 |
| 针对某个 AS 号的导入或导出配置 | 对应位置的配置行 |
| 自己的 Nagios、DNS、TACACS 或 Smokeping 模板 | **机器接口**，使用相同名称 |
| MRTG 的 `custom-header`、`custom-footer` 和 `trunks` | MRTG 的配置行 |

有两点不同。旧系统的 BIRD 函数用 `return true;` 结束，而这里的配置行位于过滤器中，要用 `accept;` 结束。另外，`routeraddress` 之类的名称在这里不存在，可用的名称请看预览中的配置，例如 `LOCAL_AS` 和 `LOCAL_IP`。
