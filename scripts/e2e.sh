#!/usr/bin/env bash
# End-to-end integration check: drives the real TUI in a tmux PTY in a
# throwaway workspace, and asserts a session's create (its record in the
# state db) and its delete. The session's agent is the scripted fake the
# web suite uses, never a real backend. Exits non-zero on any failed
# assertion.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
bin="$root/bin/gummi"
sock="gummi-e2e-$$"
dir="$(mktemp -d "${TMPDIR:-/tmp}/gummi-e2e.XXXXXX")"

cleanup() {
    tmux -L "$sock" kill-server 2>/dev/null || true
    rm -rf "$dir"
}
trap cleanup EXIT

fail() { echo "e2e FAIL: $*" >&2; exit 1; }

[ -x "$bin" ] || fail "bin/gummi not built"
"$root/scripts/demo.sh" "$dir" >/dev/null
# a config.yaml already there, naming the default agent, keeps the
# first-run setup off the workspace
mkdir -p "$dir/.gummi"
printf 'agent:\n  backend: headless\n' > "$dir/.gummi/config.yaml"

k() { tmux -L "$sock" send-keys "$@"; sleep 0.3; }
pane() { tmux -L "$sock" capture-pane -p; }

# wait (bounded) until the pane shows a marker string; on a miss, print
# what the pane shows instead
await() {
    for _ in $(seq 1 50); do
        pane | grep -q "$1" && return 0
        sleep 0.2
    done
    pane >&2
    fail "timed out waiting for: $1"
}

tmux -L "$sock" new-session -d -x 120 -y 34 \
    "cd '$dir' && GUMMI_AGENT=headless GUMMI_AGENT_CMD='$root/scripts/web-e2e-agent.py' '$bin'"
await "What should we work on?"

# create a session straight from the initial new-session draft thread (no modal)
k 'Demo session'; k Enter
await "“Demo session” created"
[ -f "$dir/.gummi/state/gummi.db" ] || fail "state db missing"

# delete from the rail (creating opened the session's thread): confirm
# dialog -> record gone, the workspace itself left as it was
k Escape
k D; await "delete “Demo session”"
k y
await "What should we work on?"
[ -f "$dir/README.md" ] || fail "delete touched the workspace's files"

k Escape
k q
echo "e2e PASS"
