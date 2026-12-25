#!/bin/sh
# peerloom-router-update: keep BIRD in step with Peerloom.
# SPDX-License-Identifier: GPL-2.0-only
#
# Usage: peerloom-router-update [-f] [-c FILE] HANDLE...
#   -f       reload even when nothing changed
#   -c FILE  settings file (default /etc/peerloom/router-update.conf)
#
# Settings, one NAME=value per line:
#   PEERLOOM_URL       address of Peerloom, for example https://ixp.example.net
#   PEERLOOM_KEY_FILE  file holding an operator's API key, readable by root only
#   BIRD, BIRDC        programs to use            (default bird, birdc)
#   CONF_DIR           where configs live         (default /etc/bird)
#   RUN_DIR            where control sockets live (default /run/bird)
#   SETTLE_TIME        seconds that BIRD must keep running after it has loaded a
#                      config before the config counts as good    (default 5)
#   SESSION_TIME       seconds to wait for BGP sessions that a change has reset,
#                      before the paired router may update        (default 90)
#
# Every router is updated on its own. When a config is refused or a reload
# fails, the update lock stays in place on purpose: the paired router then keeps
# the last config known to work until an operator has looked at the problem.
#
# When BIRD is not running, the script starts it with the config on this host,
# or with the one before it if that does not start, even if the router is paused
# or Peerloom cannot be reached. To keep BIRD off, stop the timer that runs this
# script.
#
# Exit status: 0 all routers are current or busy, 1 at least one failed, 2 usage.

set -u
umask 077

settings=/etc/peerloom/router-update.conf
force=no
while getopts fc: opt; do
  case $opt in
    f) force=yes ;;
    c) settings=$OPTARG ;;
    *) sed -n '5,8s/^# \{0,1\}//p' "$0" >&2; exit 2 ;;
  esac
done
shift $((OPTIND - 1))
[ $# -gt 0 ] || { sed -n '5,8s/^# \{0,1\}//p' "$0" >&2; exit 2; }

[ -r "$settings" ] || { echo "cannot read $settings" >&2; exit 2; }
# shellcheck disable=SC1090
. "$settings"
: "${PEERLOOM_URL:?is not set in $settings}" "${PEERLOOM_KEY_FILE:?is not set in $settings}"
BIRD=${BIRD:-bird} BIRDC=${BIRDC:-birdc} CONF_DIR=${CONF_DIR:-/etc/bird} RUN_DIR=${RUN_DIR:-/run/bird}
RETRIES=${RETRIES:-10} RETRY_WAIT=${RETRY_WAIT:-30}
SETTLE_TIME=${SETTLE_TIME:-5} SESSION_TIME=${SESSION_TIME:-90}
[ -s "$PEERLOOM_KEY_FILE" ] || { echo "cannot read $PEERLOOM_KEY_FILE" >&2; exit 2; }

work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
# curl reads the key from a file, so it never shows in the process list.
printf 'header = "X-IXP-Manager-API-Key: %s"\n' "$(tr -d '[:space:]' <"$PEERLOOM_KEY_FILE")" >"$work/curl"

say() { echo "$handle: $*"; }

# api METHOD PATH OUTPUT [CURL OPTION...]: prints the HTTP status, 000 if none.
api() {
  method=$1 path=$2 output=$3
  shift 3
  curl --silent --show-error --config "$work/curl" --connect-timeout 10 --max-time 120 \
    --request "$method" --output "$output" --write-out '%{http_code}' "$@" \
    "${PEERLOOM_URL%/}/admin/api/v4/router/$path" 2>>"$work/log" || :
}

# tell CALL: repeats a call for a while, so that a short outage of Peerloom does
# not leave the lock behind.
tell() {
  tries=0
  until [ "$(api POST "$1/$handle" /dev/null)" = 200 ]; do
    tries=$((tries + 1))
    [ $tries -lt "$RETRIES" ] || return 1
    sleep "$RETRY_WAIT"
  done
}

release() { tell release-update-lock || say "the update lock could not be returned" >&2; }

# failed STAGE MESSAGE: tell the operator why, then give up on this router.
failed() {
  say "$2" >&2
  # BIRD 2.17 says this about every MD5 key when its version is not entered in
  # Peerloom. It is harmless and would hide the real reason.
  grep -v 'Missing authentication option' "$work/log" >"$work/kept"
  mv "$work/kept" "$work/log"
  { echo "$2"; tail -c 6000 "$work/log"; } >"$work/report"
  status=$(api POST "update-failed/$handle?stage=$1" /dev/null --header 'Content-Type: text/plain' --data-binary "@$work/report")
  [ "$status" = 204 ] || say "the failure could not be reported (HTTP $status)" >&2
  tail -c 2000 "$work/log" >&2
}

# A BIRD that hangs must not hang this script too.
limit=
command -v timeout >/dev/null 2>&1 && limit='timeout 120'

# look: sets bird to up, busy (still loading, or no answer in time) or down.
look() {
  $limit "$BIRDC" -s "$socket" show status >"$work/status" 2>&1
  case $? in
    0) if grep -q 'in progress' "$work/status"; then bird=busy; else bird=up; fi ;;
    124 | 143) bird=busy ;;
    *) bird=down ;;
  esac
}

running() { look; [ $bird != down ]; }

# deaf: BIRD runs but could not open its port, mostly because another BIRD has
# the address. All its sessions stay down until it loads a config again. The
# error alone proves nothing: BIRD goes on showing it until a session is up.
deaf() { $limit "$BIRDC" -s "$socket" show protocols 2>/dev/null | awk '$4 == "down" && /No listening socket/ { no = 1 } END { exit !no }'; }

# logged: adds the end of BIRD's own log to the report, where it says what is wrong.
logged() { sed -n 's|^log "\(/.*\)".*|\1|p' "$live" | while IFS= read -r file; do tail -n 5 "$file"; done >>"$work/log" 2>&1; }

# settled: BIRD can accept a config and die of it a moment later, so it has to
# keep running for a while.
settled() {
  good=0 end=$(($(date +%s) + 300))
  while [ $good -lt "$SETTLE_TIME" ]; do
    sleep 1
    look
    case $bird in
      up) good=$((good + 1)) ;;
      busy) good=0; [ "$(date +%s)" -lt $end ] || return 1 ;;
      down) echo "BIRD stopped soon after it had loaded the configuration" >>"$work/log"; logged; return 1 ;;
    esac
  done
}

# load: makes BIRD use the live file, and checks that it survives that and
# listens. birdc exits with 0 even when BIRD refuses the file, so read its
# answer. The file is named, because a BIRD that something else started would
# read its own again.
load() {
  # BIRD does not create the directory of its log, and does not work without.
  sed -n 's|^log "\(/.*\)/[^/"]*".*|\1|p' "$live" | while IFS= read -r dir; do mkdir -p "$dir"; done
  started=no
  if running; then
    $limit "$BIRDC" -s "$socket" configure "\"$live\"" >"$work/answer" 2>&1
    cat "$work/answer" >>"$work/log"
    grep -q '^Reconfigur' "$work/answer" || return 1
  else
    "$BIRD" -c "$live" -s "$socket" >>"$work/log" 2>&1 9>&- || return 1
    started=yes
  fi
  settled || return 1
  deaf || return 0
  echo "BIRD cannot listen on its address, so no session can come up. If another BIRD on this host uses the address, such as that of a former handle, stop that one" >>"$work/log"
  logged
  # Left beside the other one, the next run would take it for the one in use.
  if [ $started = yes ]; then
    $limit "$BIRDC" -s "$socket" down >>"$work/log" 2>&1
    left=30
    while running && [ $left -gt 0 ]; do sleep 1; left=$((left - 1)); done
  fi
  return 1
}

# keep: puts the config that BIRD runs aside before it is replaced. While the
# mark exists, that is the old one already and the live file is not to be trusted.
keep() {
  if [ ! -f "$live" ] || { [ -e "$mark" ] && [ ! -f "$live.old" ]; }; then
    # BIRD may run a file of the tools that were here before: on the first run,
    # and on the one after it when the first did not find BIRD.
    other=$($limit "$BIRDC" -s "$socket" configure check 2>/dev/null | sed -n 's/^Reading configuration from //p')
    [ ! -f "$other" ] || cp "$other" "$live.old" 2>>"$work/log"
    return
  fi
  [ ! -e "$mark" ] || return 0
  rm -f "$live.old"
  { ln "$live" "$live.old" || cp -p "$live" "$live.old"; } 2>>"$work/log"
}

# back: returns to the last config that worked. The copy and the mark stay until
# BIRD runs it, so that the next run can try again. A full disk has no room for
# a copy, but for a second name.
back() {
  [ -f "$live.old" ] || return 1
  touch "$mark"
  rm -f "$next"
  { cp -p "$live.old" "$next" || { rm -f "$next"; ln "$live.old" "$next"; }; } 2>>"$work/log"
  mv "$next" "$live" && load && rm -f "$mark"
}

# revive: BIRD is down after a restart of this host. Starting it with what is on
# disk loads nothing new, so it needs neither the lock nor Peerloom.
revive() {
  [ -f "$live" ] || return 0
  running && return 0
  which="the configuration on this host"
  if [ -e "$mark" ] && [ -f "$live.old" ]; then
    back
  elif ! load; then
    which="the one before it, because the last configuration does not start"
    back
  fi
  if [ $? = 0 ]; then
    say "BIRD was not running; it runs again with $which"
  else
    say "BIRD was not running and did not start with the configuration on this host" >&2
    cat "$work/log" >&2
  fi
}

# established: prints the BGP sessions that are up.
established() { $limit "$BIRDC" -s "$socket" show protocols 2>/dev/null | awk '$2 == "BGP" && /Established/ { print $1 }'; }

# missing: prints the sessions that were up before the change, still exist and
# are not up.
missing() {
  $limit "$BIRDC" -s "$socket" show protocols 2>/dev/null >"$work/now"
  awk 'NR == FNR { up[$1]; next } $2 == "BGP" && $1 in up && !/Established/ { print $1 }' "$work/up" "$work/now"
}

# returned: some changes reset every session. As long as this router holds the
# lock, the paired one keeps its sessions, so members never lose both. A member
# that stays away does not hold it up for ever. Fails only when BIRD is gone.
returned() {
  waited=0
  while away=$(missing) && [ -n "$away" ] && [ $waited -lt "$SESSION_TIME" ]; do
    sleep 1
    waited=$((waited + 1))
  done
  # shellcheck disable=SC2086
  [ -z "$away" ] || say "these sessions have not come back yet:" $away
  running
}

update() {
  handle=$1
  case $handle in
    '' | *[!a-z0-9-]*) echo "$handle: not a router handle" >&2; return 1 ;;
  esac
  live=$CONF_DIR/bird-$handle.conf socket=$RUN_DIR/bird-$handle.ctl
  # The new file sits beside the live one, so replacing it is a single step.
  next=$live.new
  # This file exists from the moment the live file is replaced until BIRD has
  # proven that it runs well with it. If the script is killed in between, the
  # next run knows that the live file is not what BIRD runs.
  mark=$live.unproven
  : >"$work/log"
  mkdir -p "$CONF_DIR" "$RUN_DIR" || { say "cannot create $CONF_DIR and $RUN_DIR" >&2; return 1; }

  # Two runs at once would start BIRD twice.
  if command -v flock >/dev/null 2>&1; then
    touch "$RUN_DIR/bird-$handle.lock" || return 1
    exec 9>"$RUN_DIR/bird-$handle.lock"
    flock -n 9 || { say "another run is at work, nothing done"; return 0; }
  fi
  revive

  status=$(api POST "get-update-lock/$handle" "$work/answer")
  case $status in
    200) ;;
    423)
      if running; then
        say "busy or paused, nothing done"
        return 0
      fi
      say "busy or paused, and BIRD is not running" >&2
      return 1
      ;;
    *) say "no update lock (HTTP $status) $(head -c 300 "$work/answer" 2>/dev/null)" >&2; cat "$work/log" >&2; return 1 ;;
  esac

  rm -f "$next"
  status=$(api GET "gen-config/$handle" "$next")
  if [ "$status" != 200 ]; then
    [ ! -f "$next" ] || head -c 2000 "$next" >>"$work/log"
    failed fetch "the configuration could not be fetched (HTTP $status)"
    rm -f "$next"
    release
    return 1
  fi
  if [ "$(grep -c "END_OF_CONFIG_MARKER_FOR_$handle\$" "$next")" != 1 ]; then
    failed fetch "the configuration arrived incomplete"
    rm -f "$next"
    release
    return 1
  fi

  if ! "$BIRD" -p -c "$next" >>"$work/log" 2>&1; then
    failed check "BIRD refused the configuration; the running one is unchanged"
    return 1
  fi

  # Lines that start with # carry the time of generation and nothing else that matters.
  sed '/^#/d' "$next" >"$work/a"
  sed '/^#/d' "$live" >"$work/b" 2>/dev/null || :
  if [ $force = no ] && [ ! -e "$mark" ] && cmp -s "$work/a" "$work/b" && running && [ $bird = up ] && ! deaf; then
    rm -f "$next"
    say "already current"
  else
    established >"$work/up"
    if ! keep || ! touch "$mark" || ! mv "$next" "$live" 2>>"$work/log"; then
      failed check "the configuration could not be stored in $CONF_DIR; the running one is unchanged"
      release
      return 1
    fi
    if ! load || ! returned; then
      if [ -f "$live.old" ]; then
        back && note="the previous one is running again" || note="the previous one could not be loaded either"
      else
        note="there was no previous one"
      fi
      failed reload "the new configuration did not load; $note"
      return 1
    fi
    rm -f "$mark"
    say "updated"
  fi

  if ! tell updated; then
    failed confirm "the router is current, but Peerloom could not be told"
    return 1
  fi
}

result=0
for name in "$@"; do
  update "$name" || result=1
done
exit $result
