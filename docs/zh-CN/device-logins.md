# 登录交换机和其他系统

登录 Peerloom 需要密码，开启两步验证的人还需要验证码。交换机、wiki 或监控系统只要求密码，而且常常交给 RADIUS 或 TACACS 服务器验证。**应用密码** 就是为它们准备的：每个密码只能用于这类系统，不能登录 Peerloom；万一泄露，只需单独更换这一个。

登录 Peerloom 用的密码从不离开 Peerloom，连哈希值也不会。

## 每个人的设置

只有运营人员有应用密码：**我的账号 > 应用密码**。

- 密码由 Peerloom 生成，只显示一次。横线也是密码的一部分。
- 最长一年有效。到期前 14 天会邮件提醒，到期 28 天后删除。每人最多 50 个。
- 标记为 **用于网络设备** 的密码会出现在提供给 TACACS 服务器的名单里，见下文。每人只能标记一个。
- **使用记录** 显示最近 90 天内这个密码在什么时间、从哪里、被哪个系统使用。
- 不再是运营人员之后，此人的应用密码会全部立即失效。账号停用期间，他的应用密码都会被拒绝。

在 **管理 > 设置 > 登录规则** 中可以为所有人关闭这项功能。关闭后页面不再显示，下面的地址返回 403。

## 服务器的两种接入方式

| | 每次登录都查询 | 使用名单 |
|---|---|---|
| 适合 | RADIUS，以及能调用网址的任何系统 | tac_plus |
| 可用的密码 | 此人的所有应用密码 | 标记为用于网络设备的那一个 |
| 账号被停用时 | 立即无法登录 | 加载下一份名单后无法登录 |
| Peerloom 不可用时 | 谁也登录不了，所以每台设备上要保留一个本地账号 | 继续使用上一份名单 |

两种方式都需要运营人员的 API 密钥，在 **我的账号 > API 密钥** 中创建，并限制为只能从该服务器的地址使用。密钥最长一年有效，到期前会邮件提醒所有者。

## 每次登录都查询

    POST /admin/api/v4/app-passwords/check

参数是 `username` 和 `password`，还可以加上 `from`（设备）和 `service`（发起查询的系统，例如 `radius`），用表单或 JSON 发送：

    curl -H "X-IXP-Manager-API-Key: KEY" --data-urlencode "username=ada" --data-urlencode "password=Hd7k-x9Pq-4mTz-Wc3R" --data-urlencode "from=sw1" https://ixp.example.net/admin/api/v4/app-passwords/check

| 状态码 | 含义 |
|---|---|
| 200 | 正确：`{"valid":true,"username":"ada","name":"Ada","role":"operator","app_password_id":7}`，并记录这次使用 |
| 401 | 不正确，不说明原因：`"valid":false`，代码为 `bad_credentials`。API 密钥不对时也是 401，但代码是 `bad_api_key` |
| 429 | 这个用户名连续五次密码错误。对它的验证先暂停一分钟，之后逐次延长，最长 15 分钟。本人的页面上会显示，服务器日志中的 `from` 是最后一次请求来自的设备，也可以用 `sudo peerloom-run user unlock 用户名` 解除。登录 Peerloom 不受影响 |

每次答复至少需要两秒，返回 429 时也一样，这样就无法从时间判断某个用户名是否存在。请在交换机上把超时设为五秒以上。

### FreeRADIUS

以下配置用于 FreeRADIUS 3 的 `rest` 模块，适用于以 PAP 方式发送密码的设备。写入 `mods-available/rest`，并链接到 `mods-enabled`：

    rest {
        connect_uri = "https://ixp.example.net"
        authenticate {
            uri = "${..connect_uri}/admin/api/v4/app-passwords/check"
            method = 'post'
            body = 'post'
            data = "username=%{urlquote:%{User-Name}}&password=%{urlquote:%{User-Password}}&from=%{urlquote:%{Packet-Src-IP-Address}}&service=radius"
            timeout = 10
        }
        pool {
            start = 0
            min = 0
            max = 16
            spare = 1
            uses = 0
            lifetime = 0
            idle_timeout = 60
        }
    }

在站点配置里，例如 `sites-available/default`：

    authorize {
        if (&User-Password) {
            update control {
                &Auth-Type := rest
                &REST-HTTP-Header += "X-IXP-Manager-API-Key: KEY"
            }
        }
    }
    authenticate {
        Auth-Type rest {
            rest
        }
    }

模块把 200 当作接受，把 401 当作拒绝。保存密钥的文件只能由 FreeRADIUS 的账号读取。先用 `freeradius -XC` 检查配置，再用 `radtest` 分别测试正确和错误的密码，然后才让交换机使用它。登录后可以做什么，由你的 RADIUS 服务器返回的属性决定，与 Peerloom 无关。

## 供 tac_plus 使用的名单

    GET 或 POST /admin/api/v4/user/formatted[/{priv}[/{template}]]

返回每个人的一段配置，其中是用于网络设备的密码的哈希值：

    user=ada {
        member=admin
        login = des "$2a$10$..."
        # some devices still require PAP authentication
        pap = des "$2a$10$..."
    }

| 参数 | |
|---|---|
| `users` | 用户名，用逗号分隔。填写后不再考虑 `priv` |
| `priv` | 3 表示运营人员，也可以写在地址里。两者都不填时包括所有可以登录的人，结果相同，因为只有运营人员有这种密码 |
| `group` | 每段配置里的组，默认为 `admin`。你自己的配置部分必须有这个组 |
| `bcrypt` | 哈希值的开头：默认 `2y`，也可以是 `2a` 或 `2b`。许多 TACACS 服务器只认识 `2a` |
| `allow_empty` | 设为 `1` 时，无论缺少谁都返回名单 |
| `template` | [自定义模板](templates.md#机器接口)的名称，用于需要其他格式的服务器 |

空名单也是有效的配置文件，下次加载后所有人都无法登录交换机。因此，如果名单里一个人也没有，或 `users` 中有人不存在、已停用或没有用于网络设备的密码，就不返回名单，而是返回状态码 422 和相关用户名。使用 `curl --fail` 时，现有文件会保持不变。按 `priv` 获取时，没有这种密码的运营人员不会出现在名单里，并在注释中列出。

保留下来的文件里仍有在此期间被停用的人。使用 `users` 时，在你从脚本中删去这个用户名之前会一直如此，所以请改用 `priv` 3：只有当任何运营人员都没有这种密码时，它才会失败。如果脚本报告 422 错误，去掉 `--fail` 再调用一次该地址，就能看到相关用户名。

下面的脚本把名单放在你自己的开头和结尾之间，检查结果后加载。保存为 `/usr/local/sbin/update-tacacs`：

    #!/bin/sh
    set -eu
    umask 077
    dir=/etc/tacacs+
    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT
    # $dir/peerloom.curl 里只有一行： header = "X-IXP-Manager-API-Key: KEY"
    curl --fail --silent --show-error --max-time 60 --config "$dir/peerloom.curl" --output "$work/users" \
      "https://ixp.example.net/admin/api/v4/user/formatted/3?group=admin&bcrypt=2a"
    cat "$dir/head.conf" "$work/users" "$dir/tail.conf" >"$work/new"
    # 每次获取时注释都会变，所以只比较其余部分
    grep -v '^ *#' "$work/new" >"$work/a"
    grep -v '^ *#' "$dir/tac_plus.conf" >"$work/b" || :
    if cmp -s "$work/a" "$work/b"; then exit 0; fi
    tac_plus -P -C "$work/new"
    cat "$work/new" >"$dir/tac_plus.conf"
    pkill -USR1 -x tac_plus

`head.conf` 里是密钥和记账文件，`tail.conf` 里是组（例如 `group = admin { ... }`），以及 Peerloom 不可用时使用的账号。通过 cron 运行脚本，例如每十分钟一次。被停用的人在脚本下次运行之前仍然可以登录交换机。

`GET /admin/api/v4/user/json[/{priv}]` 以 JSON 返回所有账号或具有某种角色的账号，字段为 `id`、`custid`、`username`、`name`、`email`、`authorisedMobile`、`disabled`、`password`、`created_at` 和 `updated_at`。其中 `password` 是同一个哈希值，没有时为 `null`。

## 自行验证哈希值的程序

`GET /admin/api/v4/app-passwords` 列出当前有效的所有应用密码：`id`、`username`、`name`、`email`、`role`、`description`、`kind`、`hash`、`salt`、`devices` 和 `expires`。新建的都是 `bcrypt`。来自旧系统的也可能是 `argon2i`、`argon2id` 或 `sha256`；最后一种是“密码加上 `salt` 的文本”的十六进制摘要。

这类程序需要把每次使用告诉 Peerloom，否则使用记录会一直为空：

    POST /admin/api/v4/app-passwords/{id}/used

参数为 `from`、`service` 和 `at`，时间写成 `2026-03-01T11:30:00Z` 的形式，不填 `at` 表示现在。成功时返回 204。

在浏览器中打开这些地址时，不会显示哈希值。它们是给带密钥的程序使用的。
