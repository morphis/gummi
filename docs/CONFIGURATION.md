# Backends and configuration

This page holds every backend's specifics, every key in the config
file, and the full environment table. Design rationale lives in `DESIGN.md` §4.4, §29, §30 and §31.

## Agent backends

Sessions and agents are run by a pluggable agent layer. The workspace's
default agent and model are `config.yaml`'s `agent:` block (`GUMMI_AGENT`
and `GUMMI_MODEL` override it for one process); a session may pick
another at creation, an agent may name one for a session it starts, and
the model picker switches one mid-conversation.

- **copilot** *(default)*: the official Copilot SDK for Go, driving the
  `copilot` CLI in server mode. Full duplex: streaming, tool-call
  visibility, client tools, session resume — including across gummi
  processes, through the SDK's own `ResumeSession`, which keeps the
  conversation history a restored question would otherwise have to
  rediscover. A conversation the server no longer has falls back to a
  fresh session.
- **claude**: the Claude Code CLI in streaming print mode
  (`GUMMI_CLAUDE_BIN` overrides the binary). Claude Code manages its own endpoint
  routing through its native config (`ANTHROPIC_BASE_URL`, login).
  Two things gummi asks of the CLI that are worth knowing: it narrows the
  built-in **tool roster** (`--tools`) to the surface the session's
  allowlist actually permits — measured on CLI 2.1.x this removes ~35% of
  every request's prompt and the extra turn the CLI otherwise spends
  looking up gummi's deferred MCP tools — and, when a session continues a
  conversation the CLI still holds (a restored question, a reattached
  chat), it passes `--resume` so that session keeps what it had already
  read. Both degrade silently: a CLI whose `--help` does not advertise
  `--tools` keeps the full roster, and a conversation the CLI no longer
  holds is simply not resumed.
- **opencode**: the opencode CLI, 1.x or 2.x (`GUMMI_OPENCODE_BIN`
  overrides the binary). gummi reads `opencode --version` once and speaks
  that version's server API; nothing needs setting. Provider and model
  config is owned by opencode itself (`opencode auth`, `opencode.json`).
  Conversations carry across gummi processes by their opencode session
  id; a session opencode cannot find is dropped and the turn re-runs on a
  fresh one. opencode's own `question`
  tool is always denied; agents ask through gummi's `ask_user`.
- **antigravity**: Google's Antigravity CLI, 1.5 or newer
  (`GUMMI_ANTIGRAVITY_BIN` overrides the binary, default `agy`). gummi runs
  `agy acp` and speaks the Agent Client Protocol to it: one child per
  session, the person's own sign-in, settings, skills and MCP servers, with
  gummi's tools added for that session alone. A model is one of the ids
  `agy models` lists (e.g. `gemini-4-neon-high`); empty is agy's default.
  Conversations resume by agy's session id. agy reports tokens, not money, so spend is priced at the
  default token rate. It cannot run a read-only session (triage,
  the auditor, the curator), and its file tools are not caged to the
  workspace. The skill pack reaches it as a per-session copy under
  `.agents/skills/` in an extra workspace directory, beside agy's own
  `~/.gemini` and `~/.agents` skills.
- **codex**: OpenAI's Codex CLI (`GUMMI_CODEX_BIN` overrides the binary,
  default `codex`). gummi runs `codex app-server` and speaks its JSON-RPC
  protocol over stdio: one child per session, the person's own sign-in
  (`codex login` or `OPENAI_API_KEY`), `~/.codex/config.toml`, skills and
  MCP servers, with gummi's tools injected via `-c mcp_servers.gummi=…`
  for that process alone. Models come from `model/list`; conversations
  resume by thread id (`thread/resume`) and support `/compact`
  (`thread/compact/start`) and image attachments. Codex reports tokens,
  not money, so spend is priced at the default token rate. It cannot run
  a read-only session, its file tools are reported as uncaged, and
  gummi's workspace skill pack does not reach it (`SkillDirs` is false).
  Unlike the others its shell is sandboxed: gummi asks codex for
  `workspace-write` unless `codex.sandbox` says `danger-full-access`.
- **headless**: a generic subprocess adapter for any agent binary speaking
  a small stdio JSON protocol. It is what gummi's own TUI and browser
  tests drive, not a supported agent. `GUMMI_AGENT_CMD` is its command line. The
  child inherits gummi's environment and reads its own provider config from
  there. `GUMMI_HEADLESS_CREDITS_PER_1K` prices a local endpoint's token
  spend into credits so it meters against the same envelope.

Each backend keeps its own discovery of skills, plugins and extensions,
at user and at repo scope, exactly as when you run that CLI yourself; no
adapter disables `AGENTS.md`, `CLAUDE.md`, project skills or the
operator's own skills and plugins. Beyond its skill pack (DESIGN §23),
gummi adds none: a
skill reaches a session when the session's backend finds it — in the
repository, or in your user directory for that agent. Which directories
those are is each CLI's own business. See DESIGN §4.1a.

Your MCP servers load too: claude's sessions add gummi's server
beside yours. Only a read-only session on claude runs with
`--strict-mcp-config`, since its tool roster is its cage. The session
env is scrubbed.

No usable agent leaves the workspace static. Creating sessions still works.

**The workspace** is the directory gummi starts in, or the nearest one
above it holding a `.gummi` — any directory, a git checkout, a folder of
checkouts or neither. Every session works in it, beside the others.
gummi does no git at all: no worktree, no branch, no repository
settings. Where a session works, and how it keeps out of another's way
(a worktree or clone of its own), and committing, pushing and opening
pull requests, are the session's agent's, with the git, `gh` and
credentials its environment already has. `.gummi/` carries a
`.gitignore` of `*`, so nothing of gummi's is committed where the
workspace is a checkout. A `repo:`, `repos:` or `discover:` key left in
an old config is ignored (DESIGN §30).

## `.gummi/config.yaml`

Scaffolded on first run. Every key is optional.

| key | meaning |
|---|---|
| `name` | what this gummi instance is called: shown in the TUI's status bar and the web page's header and tab title, so several workspaces running side by side can be told apart. One line, at most 40 characters; empty means unnamed. Workspace-only: a `name` in the user config is an error. Settings on the web page writes it |
| `permissions` | ignored: guarded permission mode is gone; sessions always run allow-all. An existing config that has it still loads |
| `agent` | the workspace's default agent: `backend` (`copilot`, `claude`, `opencode`, `antigravity`, `codex`, `headless`) and `model` (forwarded verbatim; empty is the model the first-run setup would preselect for the backend, which gummi pins on each session as it starts and shows by name — gummi never runs a session on an agent's unnamed default). The first-run setup writes it and settings on the web page change it. `GUMMI_AGENT` and `GUMMI_MODEL` win over it |
| `sandbox` | ignored: the sandbox mode is gone. Nothing confines a session but its backend's own file-tool policy (the `write-cage` line of `gummi doctor`), and no backend but codex (`codex.sandbox`) confines the shell. An existing config that has it still loads |
| `codex` | settings for the codex backend. `sandbox` is the codex sandbox mode gummi asks for on every thread: `workspace-write` (default) keeps codex's shell commands and file writes inside the session's working directory, with the network off; `danger-full-access` turns codex's own sandbox off, so codex reaches the whole system like the other backends — for a gummi that already runs inside a container or VM. Workspace wins over user. `gummi doctor` shows it as `config:codex.sandbox`. A running codex session keeps the mode it started with until gummi restarts |
| `triage` | `on` (default) or `off`: whether a session's first request is read by a cheap one-shot, before its agent hears it, for a name for the session (its title). Runs on the session's own agent and model and is charged to it |
| `coauthors` | ignored: the co-author hook is gone. An existing config that has it still loads |
| `checks` | ignored: nothing has read it since the workflow was retired. an existing config that has it still loads |
| `env` | ignored: environment prerequisite probes are gone. An existing config that has it still loads |
| `instructions` | extra instruction files (absolute paths) appended to the workspace environment note, user then workspace |
| `curator` | turns on the skill curator (DESIGN §23.4), the background job that distils what sessions recorded into the workspace's skill pack. Absent, nothing curates and nothing spends. Keys: `backend` (required; the agent it runs on), `model` (empty: the one gummi pins for the backend, as for `agent`), `budget` (required; positive credits per run), `monthly` (a cap across every run in a calendar month, at least one run's `budget`; 0 or unset is no monthly cap), `schedule` (when it runs, a cron expression or a shorthand such as `@daily`, the default) and `review_gap` (the least time between the last run's start and a run a staged change starts, a duration such as `6h`, the default, at least `30m`; `off` leaves staged changes to the schedule). Workspace-only: a `curator` in the user config is an error |

## Model ids

Model ids are forwarded verbatim, so their spelling is the backend's: the
claude CLI takes `claude-haiku-4-5`, while Copilot's spells the same
model `claude-haiku-4.5`. `gummi doctor` fails a claude-backed default
spelled the dotted way without needing `--deep`.

## Hooks

`hooks:` in either config file runs a script when the workspace changes —
the script surface beside `GUMMI_NOTIFY`'s bell/desktop toast. Each
entry is a shell **command line**, executed via `sh -c` in the workspace
root, with:

- a **JSON payload** on stdin (flat, `event`/`id`/`stage`/`title`/… —
  every field but `event` is omitempty),
- `GUMMI_EVENT`, `GUMMI_SESSION` and `GUMMI_WORKSPACE` in the environment,
- the event name as the **shell's** `"$1"`.

```yaml
hooks:
  - run: ~/bin/gummi-notify "$1"       # every event
  - run: page-oncall.sh "$1"
    events: [question.waiting, budget.exhausted]
```

`"$1"` is the shell's first argument, not the script's: `run:` is a
command line, so a line naming a script and nothing else hands that
script **no arguments**. Forward it, as above, if the script wants it as
`argv[1]` — or just read `GUMMI_EVENT`, which needs no forwarding.

An entry without `events:` fires on every event; with it, only on the
events named. User-level and workspace entries **both** run, in that
order — a personal pager beside the workspace's own pipeline.

The event vocabulary (closed; a config typo is rejected at load):

| event | fires when |
|---|---|
| `session.created` | a session was minted (a new-session draft, an agent, or a schedule) |
| `session.parked` | the session stopped and waits (`reason`: needs-you, gave-up, blocked, quit) |
| `session.merged` | raised by nothing since gummi stopped landing branches (DESIGN §29); still accepted in `events:` so an existing config loads |
| `question.waiting` | the session's agent asked and awaits an answer |
| `budget.exhausted` | the session's envelope is spent |
| `session.failed` | a session that could not run, or an idle stop (`decision_kind` distinguishes) |
| `stage.enter`, `session.verified`, `gate.waiting` | raised by nothing since the workflow was retired (DESIGN §24); still accepted in `events:` so an existing config loads |

A stop raises **two** events, general first: `session.parked` (the session
stopped) then the decision that says how — `question.waiting`,
`budget.exhausted` or `session.failed`. Key a pager on the decision, not on
the park.

The contract is advisory end to end: hooks run detached from the caller's
path (a full queue drops the event, a hung script is killed after 15
seconds), a hook's exit status is its own business, stdout goes nowhere,
and no hook failure can fail the run that raised the event. Exiting is
bounded too: whatever is still queued when the process closes gets 15
seconds in total to run, and the rest is abandoned rather than held
against a process that is done. Advisory is not silent, though — failed
runs and undelivered events are counted and printed in one line at exit:

```
gummi: hooks: 1 script run failed (last: page-oncall.sh "$1" on budget.exhausted:
exit status 127: sh: page-oncall.sh: not found); 3 queued events abandoned at
exit (15s drain budget)
```

`gummi doctor` reports each configured hook and stats the script when the
line begins with a path or a bare command name, so a typo is visible
before an event needs it.

Events fire where they are committed — the store reports parks,
decisions and creations — so a hook fires once per committed row, from
whichever process drove it, and the store's dedupe keys apply (a
re-raised decision that deduped to a no-op raises nothing).

## Environment variables

| variable | effect |
|---|---|
| `GUMMI_AGENT` | default backend, over `agent.backend` in `config.yaml`: `copilot` (default), `claude`, `opencode`, `antigravity`, `codex` (or `headless`, for tests) |
| `GUMMI_AGENT_CMD` | the headless adapter's command line |
| `GUMMI_CLAUDE_BIN`, `GUMMI_OPENCODE_BIN`, `GUMMI_ANTIGRAVITY_BIN`, `GUMMI_CODEX_BIN` | a backend's binary, when it is not the default name on PATH |
| `GUMMI_HEADLESS_CREDITS_PER_1K` | token→credit rate for a local endpoint; 0 uses the engine default |
| `GUMMI_MODEL` | the default model, over `agent.model` in `config.yaml` (unset there too: the backend's own default) |
| `GUMMI_ENVELOPE` | default budget for new sessions, in dollars (`20`, `$12.50`). Unset, the workspace prefills $20. The envelope is checked between turns, so a session stops a little over it — one turn's worth |
| `GUMMI_SESSION_BUDGET` | flat credit cap for a session's conversation when the session has no envelope |
| `GUMMI_TURN_RESERVE` | one turn's credits: the floor under envelope-derived session budgets, and what a curator run must have left to start |
| `GUMMI_COPILOT_HINT` | `off` hides the status-bar Copilot quota pill (needs an authenticated `gh`) |
| `GUMMI_THEME` | `dark` (default), `light`, `neon` |
| `GUMMI_NOTIFY` | needs-attention hook: `bell` (default), `desktop`, `off`; `gummi web` defaults to `off`, since its terminal is the server's log |
| `GUMMI_WEB_ADDR` | where `gummi web` listens when `--addr` is not given (default `127.0.0.1:7878`) |
| `TS_AUTHKEY` | a Tailscale auth key for `gummi web --tailscale` when `--ts-authkey` is not given; skips the browser login on the node's first run |
| `GUMMI_MOTION` | `off` freezes every activity glyph and stops the clock tick |
| `GUMMI_MOUSE` | `off` disables terminal mouse reporting (clicks & scroll wheel); on by default (`Shift+drag` keeps native text copy, and `ctrl+k` / `/mouse` toggles it live) |
| `GUMMI_ZELLIJ` | `on` / `off` overrides Zellij-safe key hint mode (auto-enabled when `$ZELLIJ` or `$ZELLIJ_SESSION_NAME` is set; Zellij-safe chords `ctrl+]`, `ctrl+e`, `ctrl+↑↓`, `ctrl+\`, `f1`–`f8` always work) |

Thread search and copy in the session page (none of these chords is claimed by Zellij, so they need no alternates): `ctrl+f` searches the conversation (`n`/`N` or `enter`/`shift+enter` step, `esc` closes), `alt+y` copies the last agent message, `alt+c` enters select mode over messages and code blocks (`j`/`k` move, `y`/`enter` copy). Copying uses OSC 52, so it works over SSH, tmux and Zellij. Each is also in the `ctrl+k` palette.
| `GUMMI_ATTACH_CMD` | command for the workspace's raw-attach (`a`) |
| `GUMMI_DIR` | the gummi directory itself — state, memory, skills, `config.yaml` — at any path, inside the workspace or not and under any name (`GUMMI_DIR=/data/gummi-custom`). Unset, it is `.gummi` in the workspace. With it set, the workspace is the directory you run in. Set it for every gummi command that should share the workspace |
| `GUMMI_EVENT`, `GUMMI_SESSION`, `GUMMI_WORKSPACE` | exported to `hooks:` scripts: the event name, the session id, the workspace root |

## The web host on a tailnet

`gummi web --tailscale` puts the workspace on your tailnet as a node of its
own, next to the loopback listener. It embeds Tailscale (`tsnet`), so the
host needs no `tailscaled`, no port forwarding and no public address.

| flag | effect |
|---|---|
| `--tailscale` | join the tailnet and serve the workspace there too |
| `--ts-hostname NAME` | the node's name on the tailnet (default `gummi`) |
| `--ts-authkey KEY` | authenticate with an auth key instead of a browser login; falls back to `TS_AUTHKEY`. A flag shows in `ps` and shell history, so prefer the variable |
| `--ts-tls` | serve HTTPS on port 443 with a tailnet certificate; without it the node serves plain HTTP on the loopback listener's port |
| `--verbose` | pass the node's own log through to the server's log |
| `--allow-host a,b` | further names a request's `Host` may carry (see below) |

On the first run without a key, `gummi web` prints one line on stdout and
waits for it, however long that takes:

```
tailscale: open https://login.tailscale.com/a/… to add this workspace to your tailnet
```

Open it on any device logged into the tailnet. Once the node is up it
prints where the workspace is, and records that address, so a second workspace
host started on this workspace names it:

```
gummi web: serving https://gummi.<tailnet>.ts.net
```

The node's identity lives in `.gummi/state/web/tsnet/` (0700). Keep it,
and the workspace keeps its name and login across restarts; delete it to
start as a new node.

If the node's Tailscale key has expiry enabled, `gummi web` logs a warning
when expiry is within 7 days and again within 24 hours. If the key expires
while `gummi web` is running, it requests a fresh login URL from Tailscale
and prints it so you can re-authenticate without restarting. To avoid key
expiry altogether, disable key expiry for the node (or tag it) in the
Tailscale admin console.

`--ts-tls` needs **MagicDNS** and **HTTPS certificates** enabled for the
tailnet, one switch each in the Tailscale admin console (DNS page). It is
also what Web Push needs: notifications and the installed page want a
secure origin, and plain HTTP on a tailnet name is not one. The first
certificate is fetched as soon as the node is up; a failure shows in the
server's log.

Pairing applies on the tailnet exactly as on loopback: being on the
tailnet gets a browser to the pairing screen, not to the workspace.
`--no-pairing` refuses `--tailscale`. If the machine already runs
`tailscaled`, `tailscale serve` in front of a loopback `gummi web` remains
an alternative; pass `--allow-host <name>.<tailnet>.ts.net`, since the
proxy forwards the tailnet name as the request's `Host`. `--no-pairing`
refuses an `--allow-host` that is not loopback for the same reason it
refuses `--tailscale`: through the proxy, the unpaired workspace is open.

A paired device's token is honoured only on the host and port it paired
on. A device paired on `127.0.0.1:7878` and opened through the tailnet
name (or the other way round) pairs again there, as a second device —
which, with a code from `gummi web pair` or one the page asked for, waits
until a browser already paired approves it on its page.
Plain HTTP on an address other than loopback carries the pairing code and
the token in clear; the server warns when it starts that way.

`--terminal` gives paired devices a **Terminal** button in every open session's
header, opening a side panel with your own shell (`$SHELL`) started in the
workspace. It is off by default and refused with `--no-pairing`, because it is
more than the workspace: a paired device can then run any command as you,
outside any agent sandbox. The shell stays running when the page closes and is
replayed when it comes back; it ends on `exit`, with the panel's **End shell**
button (for one that no longer answers), after an hour with no page attached, or
when the server stops. A workspace runs at most four at once. Opening one is
logged by the server and announced on every other open page. On a touch screen a
bar under the shell has the keys a phone's keyboard lacks: esc, tab, the arrows,
home, end, page up and down, a few symbols, and ctrl and alt, which hold for the
next key (ctrl, then c, interrupts).

Every request's `Host` must be one of the server's own names — loopback,
the address it was reached on, the `--addr` name, the `--tls-cert`
certificate's names, the tailnet node's name and addresses once it is up,
and `--allow-host` — or it is answered 421. That is what stops a web page
elsewhere from reaching the workspace through a DNS name it points at
127.0.0.1 (DNS rebinding), where the `Origin` check alone cannot.

## Attaching the TUI to `gummi web`

When `gummi web` is already running in a workspace, running `gummi` in the same
workspace attaches the TUI to the running web host over loopback HTTP+SSE
instead of failing with a workspace lock error. When no web host is running,
`gummi` runs standalone in the terminal.

If the web host has pairing enabled, the TUI pairs once (entering a pairing
code or waiting for approval from an already-paired browser) and stores its
device token in `$XDG_CONFIG_HOME/gummi/tui-tokens.json` (falling back to
`~/.config/gummi/tui-tokens.json`, mode `0600`) so subsequent launches
reconnect silently.
