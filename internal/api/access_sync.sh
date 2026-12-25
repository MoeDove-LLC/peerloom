#!/bin/sh
# Keeps mailing lists of Mailman {{.Mailman}} in step with what people chose in Peerloom.
# SPDX-License-Identifier: GPL-2.0-only
#
# Run it by cron on the server of Mailman, with an account that may change its
# lists. Fetch it again after a list was added, renamed or deleted in Peerloom.
# With -n it changes nothing and names the people it would add and remove.
#
# Exit status: 0 all lists are in step, 1 at least one is not, 2 no key.

# The address of Peerloom, and a file that holds the API key of an operator. Only
# this account should be able to read it.
URL=${PEERLOOM_URL:-{{.URL}}}
KEY_FILE=${PEERLOOM_KEY_FILE:-/etc/peerloom/api-key}
{{if eq .Mailman 2}}
# Where the commands of Mailman are.
BIN=${MAILMAN_BIN:-/usr/local/mailman/bin}

# members LIST, add LIST FILE, remove LIST FILE. Neither the people nor the
# administrator of the list get a mail about it.
members() { "$BIN/list_members" "$1"; }
add() { "$BIN/add_members" -r - -w n -a n "$1" <"$2"; }
remove() { "$BIN/remove_members" -f - -n -N "$1" <"$2"; }
{{else}}
MAILMAN=${MAILMAN:-mailman}

# members LIST, add LIST FILE, remove LIST FILE. Neither the people nor the
# administrator of the list get a mail about it.
members() { "$MAILMAN" members "$1"; }
add() { "$MAILMAN" addmembers --no-welcome-msg "$2" "$1"; }
remove() { "$MAILMAN" delmembers --no-goodbye-msg --no-admin-notify --file "$2" --list "$1"; }
{{end}}
set -u
umask 077
export LC_ALL=C

case "$#${1-}" in
0) try= ;;
1-n) try=1 ;;
*) echo "usage: $0 [-n]" >&2; exit 2 ;;
esac
[ -r "$KEY_FILE" ] && [ -s "$KEY_FILE" ] || { echo "cannot read $KEY_FILE" >&2; exit 2; }
work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
# curl reads the key from a file, so it never shows in the process list.
printf 'header = "X-IXP-Manager-API-Key: %s"\n' "$(tr -d '[:space:]' <"$KEY_FILE")" >"$work/curl"

# api FILE PATH [CURL OPTION...] stores the answer of Peerloom. What something in
# between says instead, such as a redirect or a web page, names nobody.
api() {
  file=$1
  path=$2
  shift 2
  said=$(curl --silent --show-error --fail --config "$work/curl" --connect-timeout 10 --max-time 120 --output "$file" --write-out '%{http_code} %{content_type}' "$@" "${URL%/}/admin/api/v4/mailing-list/$path") || { echo "$path: Peerloom did not answer" >&2; return 1; }
  case $said in
  "200 text/plain"*) ;;
  *) echo "$path: this is not an answer of Peerloom: $said" >&2; return 1 ;;
  esac
}

# addresses: one for each line, whether it said "ada@example.net" or "Ada <ada@example.net>".
addresses() {
  sed -e 's/.*<\([^<>]*\)>.*/\1/' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' | tr '[:upper:]' '[:lower:]' | grep '^[^[:space:]]*@[^[:space:]]*$' | sort -u
}

# step HANDLE LIST: LIST is what Mailman calls the list.
step() {
  members "$2" >"$work/members" || { echo "$1: Mailman did not name the members" >&2; return 1; }
  addresses <"$work/members" >"$work/on" || return 1
  # Who joined at Mailman counts as wanting the list, unless they said no in Peerloom.
  [ "$try" ] || api "$work/init" "init/$1" --data-urlencode "addresses@$work/on" || return 1
  api "$work/yes" "subscribers/$1" && api "$work/no" "unsubscribed/$1" || return 1
  addresses <"$work/yes" | comm -13 "$work/on" - >"$work/add" || return 1
  addresses <"$work/no" | comm -12 "$work/on" - >"$work/remove" || return 1
  if [ "$try" ]; then
    sed "s/^/$1: would add /" "$work/add"
    sed "s/^/$1: would remove /" "$work/remove"
    return
  fi
  # Whoever wants to leave does so even when Mailman refuses somebody else.
  result=0
  if [ -s "$work/add" ]; then add "$2" "$work/add" || { echo "$1: Mailman did not add everybody" >&2; result=1; }; fi
  if [ -s "$work/remove" ]; then remove "$2" "$work/remove" || { echo "$1: Mailman did not remove everybody" >&2; result=1; }; fi
  return $result
}

status=0
{{range .Lists}}step {{.Handle}} {{.At}} || status=1
{{end}}exit $status
