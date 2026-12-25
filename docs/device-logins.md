# Signing in to switches and other systems

People sign in to Peerloom with a password and, if they use it, a code. Switches, a wiki or a monitoring system ask for a password only, and often leave the check to a RADIUS or TACACS server. For these there are **application passwords**: each opens such systems and nothing in Peerloom, and can be replaced alone when it gets out.

The password with which people sign in to Peerloom never leaves it, not even as a hash.

## For each person

Only operators have application passwords: **My account > Application passwords**.

- Peerloom makes the password up and shows it once. The dashes belong to it.
- It lasts for a year at most. A mail comes 14 days before the end, and 28 days after it the password is deleted. One person can have 50.
- **For network devices** marks the one that goes into the list for a TACACS server, see below. There is one for each person.
- **Uses** shows when, from where and by which system it was used in the last 90 days.
- Whoever stops being an operator loses all of them at once. While somebody is blocked, theirs are refused.

**Administration > Settings > Sign-in rules** switches the function off for everybody. The page is then gone, and the addresses below answer 403.

## Two ways for a server

| | asks for every sign-in | works from a list |
|---|---|---|
| fits | RADIUS, everything that can call an address | tac_plus |
| passwords | all application passwords of a person | the one marked for network devices |
| a blocked person | is out at once | is out when the next list is loaded |
| when Peerloom is away | nobody gets in, so keep a local account on each device | the last list goes on working |

Both need the API key of an operator, made in **My account > API keys**. Limit it to the address of the server. It ends after a year at most, and its owner gets a mail before that.

## Asking for every sign-in

    POST /admin/api/v4/app-passwords/check

`username` and `password`, and if you like `from` (the device) and `service` (the asking system, such as `radius`), as a form or as JSON:

    curl -H "X-IXP-Manager-API-Key: KEY" --data-urlencode "username=ada" --data-urlencode "password=Hd7k-x9Pq-4mTz-Wc3R" --data-urlencode "from=sw1" https://ixp.example.net/admin/api/v4/app-passwords/check

| Status | Meaning |
|---|---|
| 200 | right: `{"valid":true,"username":"ada","name":"Ada","role":"operator","app_password_id":7}`. The use is noted |
| 401 | wrong, whatever the reason: `"valid":false` with the code `bad_credentials`. A wrong API key also gets 401, with the code `bad_api_key` |
| 429 | five wrong passwords for this name. Checks for it pause for a minute, then for longer, at most 15 minutes. The page of the person says so, the log of the server names the device that sent the last one as `from`, and `sudo peerloom-run user unlock NAME` ends the pause. Signing in to Peerloom is not affected |

Every answer takes at least two seconds, also 429, so that the time does not tell whether a name exists. Set the timeout on the switch to five seconds or more.

### FreeRADIUS

This is for FreeRADIUS 3 with its module `rest`, for devices that send the password with PAP. In `mods-available/rest`, linked into `mods-enabled`:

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

In the site, for example `sites-available/default`:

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

The module takes 200 as accepted and 401 as refused. Files that hold the key belong to the account of FreeRADIUS alone. Check with `freeradius -XC`, then try both a right and a wrong password with `radtest` before a switch depends on it. What a person may do on the switch is decided by the attributes your RADIUS server returns, not by Peerloom.

## A list for tac_plus

    GET or POST /admin/api/v4/user/formatted[/{priv}[/{template}]]

gives one block for each person, with the hash of the password for network devices:

    user=ada {
        member=admin
        login = des "$2a$10$..."
        # some devices still require PAP authentication
        pap = des "$2a$10$..."
    }

| Parameter | |
|---|---|
| `users` | names, separated by commas. `priv` then counts for nothing |
| `priv` | 3 for operators, also as part of the address. Without both, everybody who may sign in, which comes to the same, because only operators have such passwords |
| `group` | the group in each block, `admin` if you leave it out. It has to exist in your part of the file |
| `bcrypt` | how the hash begins: `2y` if you leave it out, or `2a` or `2b`. Many TACACS servers know only `2a` |
| `allow_empty` | `1` gives a list whoever is missing |
| `template` | the name of [a template of your own](templates.md#for-machines), if your server reads another form |

An empty list is a valid file, and locks everybody out of the switches at the next reload. So there is no list, but status 422 and the names, when nobody would be in it, or when somebody named in `users` does not exist, is blocked or has no password for network devices. `curl --fail` then keeps the file you have. Operators without such a password are left out of a list for `priv`, and a comment names them.

The file you keep also holds whoever was blocked since. With `users` it stays that way until you take the name out of your script, so ask with `priv` 3 instead. That fails only when no operator is left who has such a password. If the script reports the error 422, call the address without `--fail` to read the names.

This script puts the list between a head and an end of your own, checks the result and loads it. Write it to `/usr/local/sbin/update-tacacs`:

    #!/bin/sh
    set -eu
    umask 077
    dir=/etc/tacacs+
    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT
    # $dir/peerloom.curl holds one line: header = "X-IXP-Manager-API-Key: KEY"
    curl --fail --silent --show-error --max-time 60 --config "$dir/peerloom.curl" --output "$work/users" \
      "https://ixp.example.net/admin/api/v4/user/formatted/3?group=admin&bcrypt=2a"
    cat "$dir/head.conf" "$work/users" "$dir/tail.conf" >"$work/new"
    # The comments change with every call, so only the rest is compared.
    grep -v '^ *#' "$work/new" >"$work/a"
    grep -v '^ *#' "$dir/tac_plus.conf" >"$work/b" || :
    if cmp -s "$work/a" "$work/b"; then exit 0; fi
    tac_plus -P -C "$work/new"
    cat "$work/new" >"$dir/tac_plus.conf"
    pkill -USR1 -x tac_plus

`head.conf` holds the key and the accounting file, `tail.conf` the groups, such as `group = admin { ... }`, and accounts for the case that Peerloom is away. Run the script by cron, for example every ten minutes. A person who was blocked can use the switches until it has run.

`GET /admin/api/v4/user/json[/{priv}]` gives all accounts, or those with a role, as JSON with `id`, `custid`, `username`, `name`, `email`, `authorisedMobile`, `disabled`, `password`, `created_at` and `updated_at`. `password` is the same hash, or `null`.

## Programs that check hashes themselves

`GET /admin/api/v4/app-passwords` lists every application password that works at this moment: `id`, `username`, `name`, `email`, `role`, `description`, `kind`, `hash`, `salt`, `devices` and `expires`. New ones are `bcrypt`. Those that came from the older system can also be `argon2i` or `argon2id`, or `sha256`: the hexadecimal digest of the password followed by the text of `salt`.

Such a program tells Peerloom about each use, or the history stays empty:

    POST /admin/api/v4/app-passwords/{id}/used

with `from`, `service` and `at`, a time such as `2026-03-01T11:30:00Z`. Without `at` it was now. The answer is 204.

Opened in a browser, these addresses show no hashes. They are for programs that come with a key.
