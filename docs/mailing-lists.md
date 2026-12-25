# Mailing lists

Peerloom does not send mail to lists. It knows who wants which list and who does not, and tells Mailman or another program.

- Operators enter the lists in **Administration > Mailing lists**: name, description, address, archive, and whether people of associate members may join.
- Everybody chooses in **My account**. A box without a tick is a no from the moment somebody saves.
- The page of a list shows operators who wants it, who does not, and of whom nothing is known.

Mail goes to people who may sign in and whose member has not left. The others have to leave a list:

- people who said no
- people who may not sign in: their account is blocked, or their member has left or is suspended. That includes those who joined at Mailman and never answered here
- addresses of deleted accounts, and the former address of somebody who has a new one. They are kept until they are off the list, for 90 days at most

When two accounts have the same address, it stays on the list while one of them wants it. Addresses of strangers are left alone.

## With Mailman

A script on the server of Mailman does three things for each list: it tells Peerloom who is on it, adds the people who want it, and removes those who have to leave. Nobody gets a mail about that, neither the person nor the administrator of the list. It needs `sh` and `curl`.

1. Make an API key as an operator in **My account > API keys**, limited to the address of that server. Put it into `/etc/peerloom/api-key` there, readable only for the account that runs the script. A key ends after one year at the latest. Peerloom reminds its owner by mail, and without a valid key the lists stay as they are.
2. Fetch the script in **Administration > Mailing lists**, for Mailman 2 or Mailman 3, or on the server of Peerloom:

       sudo peerloom-run mailing-list sync-script --mailman 3 > peerloom-mailing-lists

3. Store it as `/usr/local/sbin/peerloom-mailing-lists`, make it executable, and run it by hand with `-n`. It names the people it would add and remove, and changes nothing. Then run it without `-n`. It prints what the commands of Mailman say about a change, and nothing when there was nothing to do.
4. Run it by cron, for example four times a day, with an account that may change the lists.

The script names each list, so fetch it again after you added, renamed or deleted one. Mailman 2 knows a list by its **Short name** in Peerloom, Mailman 3 by its **Address**.

| Variable | |
|---|---|
| `PEERLOOM_URL`, `PEERLOOM_KEY_FILE` | another address or key file |
| `MAILMAN_BIN` | where the commands of Mailman 2 are, `/usr/local/mailman/bin` if not set |
| `MAILMAN` | the command of Mailman 3, `mailman` if not set |

When Peerloom or Mailman does not say who belongs on a list or who is on it, or something else answers in place of Peerloom, the script leaves that list as it is, goes on with the next one and ends with status 1.

**The answer in Peerloom counts.** Whoever subscribes at Mailman and never answered here is taken for a subscriber at the next run. Whoever said no here is removed again, and whoever said yes here is added again, whatever they do at Mailman. So tell people to leave a list in **My account**.

## With another program

With the API key of an operator:

| Address | Answer |
|---|---|
| `GET /admin/api/v4/mailing-list/subscribers/{list}` | who belongs on the list, one address on each line |
| `GET /admin/api/v4/mailing-list/unsubscribed/{list}` | who must not be on it. Many of them never were |
| `POST /admin/api/v4/mailing-list/init/{list}` | takes the form field `addresses`, one on each line, with everybody who is on the list now. The answer says what followed from it |

With `/json` before the name of the list, such as `subscribers/json/news`, the answer is JSON. As long as there is no list at all, all of them answer 503, and 404 for a list that does not exist.

The answer to `init` has a line for each address:

| Word | Meaning |
|---|---|
| `skipped` | on the list, and wanted |
| `subscribed` | on the list, and never asked. Counts as wanting it from now on |
| `unsubscribed` | on the list and may not sign in. Or not on the list and never asked, or said no |
| `unknown` | on the list, and nobody here has this address. Such addresses are left alone |

Send everybody in one call. Former addresses that had to leave are forgotten when they are missing in `init`, because they are off the list then.

On the server the same goes without a key: `sudo peerloom-run mailing-list subscribers LIST`, `unsubscribed LIST` and `init LIST`, which reads the addresses from standard input. `--format json` works with each.
