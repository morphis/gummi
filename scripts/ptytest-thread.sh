#!/usr/bin/env bash
# regression suite for the SESSION THREAD view — the surface the session
# page opens onto (internal/ui/thread.go, threadinput.go, decision.go).
# Everything here runs against a real gummi binary inside tmux and
# asserts on what the pane actually shows; nothing is stubbed at the
# render layer, because the whole class of defect this hunts (a key the
# composer swallows, a hint the bar sheds, a row a short terminal drops)
# only exists once a real terminal is holding the frame.
#
#   scripts/ptytest-thread.sh
#
# It is deliberately separate from ptytest-tui.sh, which owns the workspace,
# the command menu and the creation forms. This one owns the thread.
#
# It began as a defect ledger — twenty-one findings from a pty drive of
# the new session page, each one asserted as an xfail so that fixing it
# would say so out loud. All of them are fixed, and every xfail has been
# promoted to a real assertion. The `known` helpers below are kept
# rather than deleted: the next drive that finds something will want
# them, and a defect recorded as a passing-by-omission comment is a
# defect nobody re-checks.
#
# Three verdicts, not two:
#   ok        the behaviour is right and asserted
#   FAIL      a regression — the run exits non-zero
#   KNOWN     a defect recorded on purpose (xfail). It does not fail the
#             run; when it stops reproducing the line flips to "FIXED,
#             promote this assertion", which is the signal to turn it
#             into an expect.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SC="$(mktemp -d)"
S=ptythread
trap 'tmux kill-session -t $S 2>/dev/null; rm -rf "$SC"' EXIT
BIN="$SC/gummi"
WS="$SC/ws"

command -v tmux   >/dev/null || { echo "ptytest-thread: tmux is required";    exit 2; }

echo "building gummi…"
go build -C "$ROOT" -o "$BIN" ./cmd/gummi || exit 2

PASS=0; FAIL=0; KNOWN=0; FAILED_NAMES=()

pane()  { tmux capture-pane -t $S -p 2>/dev/null; }
bar()   { pane | tail -1; }
send()  { tmux send-keys -t $S "$@"; sleep 0.3; }
lit()   { tmux send-keys -t $S -l "$1"; sleep 0.35; }
clear_composer() { tmux send-keys -t $S C-u; sleep 0.3; }
size()  { tmux resize-window -t $S -x "$1" -y "$2" 2>/dev/null ||
          tmux resize-pane   -t $S -x "$1" -y "$2"; sleep 0.7; }
section() { printf '\n== %s ==\n' "$1"; }
dump()  { pane | sed 's/^/       | /' | head -40; }

# expect <name> <regex> — poll until the pane matches.
expect() {
  local name="$1" re="$2" i
  for i in $(seq 1 20); do
    pane | grep -qE -- "$re" && { PASS=$((PASS+1)); printf '  ok    %s\n' "$name"; return 0; }
    sleep 0.25
  done
  FAIL=$((FAIL+1)); FAILED_NAMES+=("$name")
  printf '  FAIL  %s   (no match for: %s)\n' "$name" "$re"; dump; return 1
}

# refute <name> <regex> — pane must NOT match, checked after settling.
refute() {
  local name="$1" re="$2"
  sleep 0.4
  if pane | grep -qE -- "$re"; then
    FAIL=$((FAIL+1)); FAILED_NAMES+=("$name")
    printf '  FAIL  %s   (unexpectedly matched: %s)\n' "$name" "$re"; dump; return 1
  fi
  PASS=$((PASS+1)); printf '  ok    %s\n' "$name"; return 0
}

# known <name> <regex> <note> — a defect this suite documents. Matching
# means the defect is still present (reported, run stays green); NOT
# matching means it was fixed and the assertion should be promoted.
known() {
  local name="$1" re="$2" note="$3"
  sleep 0.4
  if pane | grep -qE -- "$re"; then
    KNOWN=$((KNOWN+1)); printf '  KNOWN %s\n        ↳ %s\n' "$name" "$note"
  else
    PASS=$((PASS+1)); printf '  ok    %s — FIXED, promote this assertion\n' "$name"
  fi
}

# known_count <name> <regex> <min> <note> — the defect is "this line
# appears more than once", which a line-oriented grep can only see as a
# count.
known_count() {
  local name="$1" re="$2" min="$3" note="$4" n
  sleep 0.4
  n=$(pane | grep -cE -- "$re")
  if [ "$n" -ge "$min" ]; then
    KNOWN=$((KNOWN+1)); printf '  KNOWN %s   (%d occurrences)\n        ↳ %s\n' "$name" "$n" "$note"
  else
    PASS=$((PASS+1)); printf '  ok    %s — FIXED, promote this assertion\n' "$name"
  fi
}

# known_absent <name> <regex> <note> — the defect is something MISSING.
known_absent() {
  local name="$1" re="$2" note="$3"
  sleep 0.4
  if pane | grep -qE -- "$re"; then
    PASS=$((PASS+1)); printf '  ok    %s — FIXED, promote this assertion\n' "$name"
  else
    KNOWN=$((KNOWN+1)); printf '  KNOWN %s\n        ↳ %s\n' "$name" "$note"
  fi
}

alive() {
  if tmux has-session -t $S 2>/dev/null; then
    PASS=$((PASS+1)); printf '  ok    %s\n' "$1"
  else
    FAIL=$((FAIL+1)); FAILED_NAMES+=("$1"); printf '  FAIL  %s   (the TUI died)\n' "$1"
  fi
}

# ------------------------------------------------------------- workspace
# Every agent turn here is the scripted fake the web suite uses
# (scripts/web-e2e-agent.py), never a real backend: the seed's `gummi run`
# and the TUI below both see these variables.
export GUMMI_AGENT=headless
export GUMMI_AGENT_CMD="$ROOT/scripts/web-e2e-agent.py"
export GUMMI_E2E_FAST=1

rm -rf "$WS"; mkdir -p "$WS"
printf '# demo\n' > "$WS/README.md"; printf 'package demo\n' > "$WS/demo.go"
# a config.yaml already there, naming the default agent, keeps the
# first-run setup off the workspace
mkdir -p "$WS/.gummi"
printf 'agent:\n  backend: headless\n' > "$WS/.gummi/config.yaml"

# FF-001 and FF-002 are seeded unattended, one quiet turn each; FF-001's
# fourteen follow-ups are sent through its composer below, each a real
# turn, so a body taller than any window exists.
seed() { ( cd "$WS" && "$BIN" "$@" >/dev/null 2>&1 ) || { echo "seed failed: gummi $*"; exit 2; }; }
seed run --envelope 5 "Seeded session 1 for the thread drive"
seed run --envelope 5 "Seeded session 2 for the thread drive"

tmux kill-session -t $S 2>/dev/null
tmux new-session -d -s $S -x 120 -y 40 \
  "cd '$WS' && GUMMI_AGENT=headless GUMMI_AGENT_CMD='$GUMMI_AGENT_CMD' '$BIN'"
sleep 1.8

# FF-003 asks a question with options. It is created here, through the
# form, rather than seeded: an ask's options live in the process that
# asked it, and one seeded by an earlier `gummi run` comes back as a bare
# "answer in your own words".
send n
lit 'Live question for the thread drive [ask-where]'
send Enter
expect "the asking session was created"       'Where should FF-003.s helper live\?'
send Escape

# goto <title> — move the workspace cursor onto a session by its title.
goto() {
  local want="$1" i
  for i in $(seq 1 8); do
    pane | grep -qE -- "▸[0-9]+ .* $want" && return 0
    send Up
  done
  for i in $(seq 1 8); do
    pane | grep -qE -- "▸[0-9]+ .* $want" && return 0
    send Down
  done
  return 1
}

# reopen <title> — return to a known state from wherever the last section
# left the UI: back out to the workspace, land on the session, open its page,
# and empty the composer. Sections are not allowed to inherit each
# other's focus, draft, or overlay stack — a suite that let state leak
# between sections could not tell a leaking flag apart from its own
# sloppiness.
reopen() {
  local want="$1" i
  for i in 1 2 3 4; do
    pane | grep -qE 'WORKSPACE  3 sessions' && break
    send Escape
  done
  goto "$want" || { echo "reopen: could not reach $want"; exit 2; }
  send Enter
  clear_composer
}

# FF-001's follow-ups, through its own composer: each waits for the one
# before it to show on the page.
goto 'Seeded session 1' || { echo "seed: could not reach Seeded session 1"; exit 2; }
send Enter
for i in $(seq 1 14); do
  lit "follow-up turn $i"
  send Enter
  for _ in $(seq 1 40); do pane | grep -q "follow-up turn $i\$" && break; sleep 0.25; done
  sleep 0.5
done
send Escape

# ============================================================ 1. opening
section "1. opening a session lands on the composer, at the newest event"
reopen 'Seeded session 1'
expect "the session page opened"                 'esc workspace'
expect "the crumb names the session's position"  '·  [0-9]+ of 3'
expect "the crumb names the step key in force" 'alt\+j/k prev/next session'
expect "the masthead names the session"          'FF-001 · Seeded session 1'
expect "the composer is present and focused"  '┃ '
expect "it opens anchored at the newest event" 'follow-up turn 14'
alive  "still alive after opening a session"

section "2. the composer holds the keyboard — typing is text, not accelerators"
lit 't'
expect "t types rather than toggling anything" '┃ t'
clear_composer
lit 'dmh'
expect "the workspace's own accelerators type too" '┃ dmh'
clear_composer

section "3. esc leaves in one press, and the draft is kept"
lit 'a draft that must survive'
send Escape
expect "esc left the session page"                'WORKSPACE  3 sessions'
send Enter
expect "reopening finds the draft intact"      '┃ a draft that must survive'

section "4. the draft is scoped to its own session — alt+j never carries it forward"
clear_composer
lit 'a draft for this session'
expect "a draft types into the composer"       '┃ a draft for this session'
tmux send-keys -t $S M-j; sleep 0.8
expect "alt+j steps to the next session"          'FF-002 · Seeded session 2'
refute "a draft does not follow to the next session" '┃ a draft for this session'
tmux send-keys -t $S M-k; sleep 0.8
expect "alt+k steps back"                      'FF-001 · Seeded session 1'
clear_composer

section "5. paging the conversation, mid-draft, and its clamps"
size 80 24
lit 'mid-draft text'
expect "the window shows the newest events"    'follow-up turn 14'
for _ in $(seq 1 20); do send PPage; done
expect "pgup reaches the opening turn"         '^    Seeded session 1 for the thread drive'
expect "pgup does not disturb the draft"       '┃ mid-draft text'
send PPage
expect "the up clamp holds"                    '^    Seeded session 1 for the thread drive'
expect "at the oldest end, scroll marker shows" '↓ .* more'
for _ in $(seq 1 20); do send NPage; done
expect "pgdn returns to the newest"            'follow-up turn 14'
expect "at the newest end, scroll marker shows" '↑ .* more'
clear_composer
size 120 40

section "6. the decision picker: movement, numbering, and the aimed word"
reopen 'Live question'
expect "a multi-option decision is pinned"     '▸ 1\. A new file \(recommended\)'
expect "option 2 is the other way"             '2\. Extend the existing file'
expect "the last option is your own words"     '3\. Chat about this'
send Down
expect "↓ moves the highlight"                 '▸ 2\. Extend the existing file'
send Up
expect "↑ moves it back"                       '▸ 1\. A new file'
lit '2'
expect "digits select the option"              '▸ 2\. Extend the existing file'
clear_composer
lit 'the repro steps are too thin'
expect "prose aims at the word-consuming option" '▸ 3\. Chat about this'
expect "the decision says the line is the answer" 'your line is the answer'
expect "the bar says what enter does"          'enter answer'
clear_composer

section "7. a bare word is prose; only /verb acts"
reopen 'Seeded session 2'
lit 'park the CSV path for now'
expect "a line starting with a verb word sends" 'enter send'
refute "…and raises no confirm"                'enter confirm'
clear_composer
lit '/park'
send Enter
expect "/park on an idle session says so"      'nothing running to park'
clear_composer
lit '/close'
send Enter
expect "/close opens the close confirm"       'close “Seeded session 2'
expect "…which says the workspace is kept"     'nothing in the workspace is removed'
send Escape
refute "esc cancels it"                        'close “Seeded session 2'
alive  "still alive after the verbs"

section "8. a word no verb covers routes through the command menu"
reopen 'Seeded session 2'
# a word the menu owns rather than the verb vocabulary — budget lives only
# in the session's action inventory — has to find the session's own entry now
# that the menu carries it while a session page is open.
lit '/budget'
send Enter
expect "/<session action> finds the session's own entry" '▸ budget +u'
send Escape
clear_composer
lit '/nosuchverb'
send Enter
expect "an unknown word dead-ends in the menu, said so" 'no commands match'
send Escape
clear_composer

section "9. reaching the session's actions"
reopen 'Seeded session 2'
expect "an idle session pins no decision"      '┃ say what to do next'
send Up
expect "↑ on an empty composer opens actions"  'actions · FF-002'
expect "it carries the keyless actions"        'duplicate'
expect "…and the keyed ones"                   'budget +u'
send Escape
reopen 'Live question'
send Up
expect "↑ on the first option opens actions"   'actions · FF-003'
send Escape

section "10. the outputs toggle"
reopen 'Seeded session 1'
expect "outputs are folded by default"         'alt\+o outputs'
refute "…so a tool's row is hidden"            '✓ edit  NOTES\.md'
tmux send-keys -t $S M-o; sleep 0.7
expect "alt+o unfolds the outputs"             '✓ edit  NOTES\.md'
expect "…and the bar offers to fold them"      'alt\+o fold'
tmux send-keys -t $S M-o; sleep 0.7
refute "alt+o again folds them"                '✓ edit  NOTES\.md'

section "11. the layout under pressure"
for dim in "120 40" "100 30" "80 24" "60 16" "36 9" "24 6" "20 5" "18 4" "120 3"; do
  set -- $dim
  size "$1" "$2"
  alive "survives ${1}x${2}"
done
size 36 9
expect "36x9 keeps the session named"             'FF-001 · Seede'
expect "36x9 keeps the composer"               '┃ '
refute "36x9 spends nothing on the crumb"      'esc workspace  ·'
size 20 5
expect "at h=5 the layout survives"            'FF-001'
size 120 40
alive "still alive after the resize matrix"

# ----------------------------------------------------------------- report
printf '\n============ %d passed, %d failed, %d known defects ============\n' "$PASS" "$FAIL" "$KNOWN"
if [ "$FAIL" -gt 0 ]; then printf 'failed:\n'; printf '  - %s\n' "${FAILED_NAMES[@]}"; fi
tmux kill-session -t $S 2>/dev/null
exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)
