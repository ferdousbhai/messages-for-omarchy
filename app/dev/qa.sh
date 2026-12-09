#!/usr/bin/env bash
set -Eeuo pipefail

# omui's dev/qa.sh for Messages: runs the app, built with feature `qa`, through QA scripts (the protocol is in omui's
# README) against dev/fake-tool's made-up chats, on a broadway display of its own with a private HOME and XDG
# directories and no session bus. No window opens anywhere visible, nothing of the desktop this is run from is read,
# and no messenger is reached: the only wacli, tgcli and sigcli the app looks for are the stand-in. Prints each
# command with its answer; fails when a command fails or GLib logs a warning or a critical. Each script gets a fresh
# app and fresh chats.
#
# A file `<script>.log` beside `<script>.jsonl` is what the app must have asked the tools to change by the time it
# quits (a send, a mark-read, a decision in the Screener), one command a line, in order: the stand-in's own log.
# A file `<script>.tools` names the tools installed for that script, one a line (default: all three); an empty one
# is a computer with no messenger set up. A file `<script>.args` holds the arguments the app is started with, one a
# line: a link, as the bar widget's card hands it one. A file `<script>.fake` gives the stand-in more to do (others
# writing, a sync that starts late, more chats; dev/fake-tool says how), its times counted from the app's start.
# A file `<script>.seconds` is the longest the script may take, where taking longer is the failure (a window that
# stops answering for a while still answers each command in time once it answers again).
#
#   dev/qa.sh <app-binary> <script.jsonl>...
#   MESSAGES_QA_SHOTS=<dir>   where a script's `shot` paths are written (default: a scratch directory, removed)
#   OMUI_QA_TIMEOUT=120       seconds before one script's run is stopped
(( $# >= 2 )) || { echo "usage: dev/qa.sh <app-binary> <script.jsonl>..." >&2; exit 2; }
app=$(realpath -- "$1")
shift
here=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
command -v gtk4-broadwayd >/dev/null || { echo "qa: gtk4-broadwayd is required" >&2; exit 1; }
command -v python3 >/dev/null || { echo "qa: python3 is required (dev/fake-tool)" >&2; exit 1; }

root=""
shots_root=""
broadway_pid=""
app_pid=""
stop() {
  # Only the app and the display this script started.
  [[ -z $app_pid ]] || kill -TERM "$app_pid" 2>/dev/null || true
  [[ -z $app_pid ]] || wait "$app_pid" 2>/dev/null || true
  [[ -z $broadway_pid ]] || kill -TERM "$broadway_pid" 2>/dev/null || true
  [[ -z $broadway_pid ]] || wait "$broadway_pid" 2>/dev/null || true
  app_pid="" broadway_pid=""
  [[ -z $root ]] || rm -rf -- "$root"
  root=""
}
trap 'status=$?; stop; [[ -z $shots_root ]] || rm -rf -- "$shots_root"; exit "$status"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
if [[ -n ${MESSAGES_QA_SHOTS:-} ]]; then
  mkdir -p "$MESSAGES_QA_SHOTS"
  shots=$(realpath -- "$MESSAGES_QA_SHOTS")
else
  shots_root=$(mktemp -d /tmp/messages-qa-shots.XXXXXX)
  shots=$shots_root
fi

run() {
  local script=$1 index=$2
  root=$(mktemp -d /tmp/messages-qa.XXXXXX)
  mkdir -p "$root"/{home,config,state,data,cache,runtime/messages,bin,fake}
  chmod 700 "$root/runtime"
  [[ ! -f ${script%.jsonl}.fake ]] || cp -- "${script%.jsonl}.fake" "$root/fake/script"
  local tools=(wacli tgcli sigcli) tool args=() seconds=${OMUI_QA_TIMEOUT:-120}
  [[ ! -f ${script%.jsonl}.seconds ]] || seconds=$(<"${script%.jsonl}.seconds")
  [[ ! -f ${script%.jsonl}.args ]] || mapfile -t args < "${script%.jsonl}.args"
  [[ ! -f ${script%.jsonl}.tools ]] || mapfile -t tools < "${script%.jsonl}.tools"
  for tool in "${tools[@]}"; do
    [[ -z $tool ]] || ln -s "$here/fake-tool" "$root/bin/$tool"
  done

  # A display number and input port from this script's PID and the script's place, so that two runs do not share one.
  local display=$(( 100 + ($$ + index * 7) % 800 ))
  local port=$(( 8080 + display ))
  XDG_RUNTIME_DIR=$root/runtime gtk4-broadwayd --address 127.0.0.1 --port "$port" ":$display" \
    >"$root/broadwayd.log" 2>&1 &
  broadway_pid=$!
  for _ in {1..50}; do
    [[ -S $root/runtime/broadway$((display + 1)).socket ]] && break
    kill -0 "$broadway_pid" 2>/dev/null || { cat "$root/broadwayd.log" >&2; return 1; }
    sleep 0.1
  done

  # The stand-in tools are the only ones the app looks for (MESSAGES_TOOLS_DIR), whatever else is installed here.
  # The window is started as from a command Ghost ran, with GHOST_SOURCES set: the stand-in fails where the window
  # hands that on to a tool it runs, since what the window lists is no answer of Ghost's.
  local status=0
  date +%s.%N > "$root/fake/start"
  ( cd "$shots" && env -u WAYLAND_DISPLAY -u DISPLAY -u DBUS_SESSION_BUS_ADDRESS -u GTK_THEME \
      -u HYPRLAND_INSTANCE_SIGNATURE \
      HOME="$root/home" XDG_CONFIG_HOME="$root/config" XDG_STATE_HOME="$root/state" XDG_DATA_HOME="$root/data" \
      XDG_CACHE_HOME="$root/cache" XDG_RUNTIME_DIR="$root/runtime" PATH="$root/bin:/usr/bin:/bin" \
      MESSAGES_TOOLS_DIR="$root/bin" MESSAGES_FAKE_STATE="$root/fake" MESSAGES_SETUP="$root/no-setup" \
      GHOST_SOURCES="$root/sources" MESSAGES_FAKE_NO_SOURCES=1 \
      GDK_BACKEND=broadway BROADWAY_DISPLAY=":$display" OMUI_QA=1 OMUI_QA_INPUT="127.0.0.1:$port" OMUI_QA_FD=3 \
      OMUI_QA_SCRIPT="$script" \
      timeout "$seconds" "$app" "${args[@]}" <"$script" 3>"$root/answers" ) &
  app_pid=$!
  wait "$app_pid" || status=$?
  app_pid=""
  # However the app ended, no command of the tools outlives it (tools.rs asks the kernel to end each watch with it).
  local left=""
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    left=$(pgrep -f -- "$root/bin/" || true)
    [[ -z $left ]] && break
    sleep 0.2
  done
  if [[ -n $left ]]; then
    echo "qa: ${script##*/}: commands of the tools outlived the app:" >&2
    pgrep -af -- "$root/bin/" >&2 || true
    pkill -f -- "$root/bin/" || true
    status=1
  fi
  kill -0 "$broadway_pid" 2>/dev/null || { echo "qa: the broadway display ended:" >&2; cat "$root/broadwayd.log" >&2; }

  echo "== ${script##*/}"
  grep -Ev '^[[:space:]]*(#|$)' "$script" | awk -v answers="$root/answers" '
    { if ((getline answer < answers) > 0) { print "> " $0; print "< " answer } else { print "> " $0 " (not run)" } }
    END { while ((getline answer < answers) > 0) print "< " answer }'
  local want=${script%.jsonl}.log
  if (( status == 0 )) && [[ -f $want ]]; then
    touch "$root/fake/log"
    if ! diff -u "$want" "$root/fake/log"; then
      echo "qa: ${script##*/}: the tools were not asked what ${want##*/} says" >&2
      status=1
    fi
  fi
  (( status == 0 )) && echo "qa: ${script##*/} passed" || echo "qa: ${script##*/} failed with status $status"
  stop
  return "$status"
}

failed=0
index=0
for script in "$@"; do
  index=$((index + 1))
  run "$(realpath -- "$script")" "$index" || failed=1
done
exit "$failed"
