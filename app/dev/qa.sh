#!/usr/bin/env bash
set -Eeuo pipefail

# Messages' QA: runs the app, built with feature `qa`, through QA scripts against dev/fake-tool's made-up chats, each
# by omui's dev/qa.sh, the one beside the omui Cargo.lock pins (the protocol is in omui's README): a broadway display
# of its own, a private HOME and XDG directories and no session bus. No window opens anywhere visible, nothing of the
# desktop this is run from is read, and no messenger is reached: the only wacli, tgcli and sigcli the app looks for
# are the stand-in. Prints each command with its answer; fails when a command fails or GLib logs a warning or a
# critical. Each script gets a fresh app and fresh chats.
#
# A file `<script>.log` beside `<script>.jsonl` is what the app must have asked the tools to change by the time it
# quits (a send, a mark-read, a decision in the Screener), one command a line, in order: the stand-in's own log.
# A file `<script>.tools` names the tools installed for that script, one a line (default: all three); an empty one
# is a computer with no messenger set up. A file `<script>.args` holds the arguments the app is started with, one a
# line: a link, as the bar widget's card hands it one. A file `<script>.fake` gives the stand-in more to do (others
# writing, a sync that starts late, more chats; dev/fake-tool says how), its times counted from the run's start.
# A file `<script>.seconds` is the longest the script may take, where taking longer is the failure (a window that
# stops answering for a while still answers each command in time once it answers again).
#
#   dev/qa.sh <app-binary> <script.jsonl>...
#   MESSAGES_QA_SHOTS=<dir>   where a script's `shot` paths are written (default: a scratch directory, removed)
#   OMUI_QA_TIMEOUT=120       seconds before one script's run is stopped
#   OMUI_QA_BACKTRACE=1       the app runs under gdb, which prints the backtrace of every thread of an app that crashes
(( $# >= 2 )) || { echo "usage: dev/qa.sh <app-binary> <script.jsonl>..." >&2; exit 2; }
app=$(realpath -- "$1")
shift
here=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
command -v python3 >/dev/null || { echo "qa: python3 is required (dev/fake-tool)" >&2; exit 1; }
# rustup's cargo is often not on PATH. The host's packages alone, which a build has fetched: no other is downloaded.
cargo=${CARGO:-$(command -v cargo || echo "$HOME/.cargo/bin/cargo")}
omui=$("$cargo" metadata --manifest-path "$here/../Cargo.toml" --locked --format-version 1 \
    --filter-platform "$("$cargo" -vV | sed -n 's/^host: //p')" |
  python3 -I -c 'import json, sys; print(next(p["manifest_path"] for p in json.load(sys.stdin)["packages"] if p["name"] == "omui"))')
omui_qa=${omui%/*}/dev/qa.sh

root=""
shots_root=""
qa_pid=""
stop() {
  # Only the run this script started: omui's runner stops its app and display as it ends.
  [[ -z $qa_pid ]] || kill -TERM "$qa_pid" 2>/dev/null || true
  [[ -z $qa_pid ]] || wait "$qa_pid" 2>/dev/null || true
  qa_pid=""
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
  local script=$1
  # The root omui's runner makes the app's home and XDG directories in, seeded here and read once it ends.
  root=$(mktemp -d /tmp/messages-qa.XXXXXX)
  mkdir -p "$root"/{runtime/messages,bin,fake}
  [[ ! -f ${script%.jsonl}.fake ]] || cp -- "${script%.jsonl}.fake" "$root/fake/script"
  local tools=(wacli tgcli sigcli) tool args=() seconds=${OMUI_QA_TIMEOUT:-120}
  [[ ! -f ${script%.jsonl}.seconds ]] || seconds=$(<"${script%.jsonl}.seconds")
  [[ ! -f ${script%.jsonl}.args ]] || mapfile -t args < "${script%.jsonl}.args"
  [[ ! -f ${script%.jsonl}.tools ]] || mapfile -t tools < "${script%.jsonl}.tools"
  for tool in "${tools[@]}"; do
    [[ -z $tool ]] || ln -s "$here/fake-tool" "$root/bin/$tool"
  done

  # The stand-in tools are the only ones the app looks for (MESSAGES_TOOLS_DIR), whatever else is installed here.
  # The window is started as from a command Ghost ran, with GHOST_SOURCES set: the stand-in fails where the window
  # hands that on to a tool it runs, since what the window lists is no answer of Ghost's. In the background, waited
  # for, so that a signal to this script stops the run at once.
  local status=0
  echo "== ${script##*/}"
  date +%s.%N > "$root/fake/start"
  env -C "$shots" PATH="$root/bin:/usr/bin:/bin" \
    MESSAGES_TOOLS_DIR="$root/bin" MESSAGES_FAKE_STATE="$root/fake" MESSAGES_SETUP="$root/no-setup" \
    GHOST_SOURCES="$root/sources" MESSAGES_FAKE_NO_SOURCES=1 OMUI_QA_ROOT="$root" OMUI_QA_TIMEOUT="$seconds" \
    "$omui_qa" "$app" "$script" "${args[@]}" &
  qa_pid=$!
  wait "$qa_pid" || status=$?
  qa_pid=""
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
for script in "$@"; do
  run "$(realpath -- "$script")" || failed=1
done
exit "$failed"
