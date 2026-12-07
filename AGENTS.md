# AGENTS.md

Guidance for AI agents working on **gummi**. Read this first, then
`docs/DESIGN.md` before making non-trivial changes.

## What gummi is

gummi is a **meta-harness for coding agents**: a single binary that
runs a fleet of coding agent sessions in one shared workspace, and lets
an **agent** orchestrate them. It orchestrates other
agents — it is not itself a coding agent. A person drives it from the
keyboard in the TUI or from a browser through its web face, `gummi web`.
A script, an eval or CI runs one session unattended with
`gummi run "<prompt>"` (`internal/driver`), which answers on the
person's behalf and streams NDJSON. An agent working *inside* a session
reaches gummi's tools only through that session's own MCP endpoint
(§16).

- **Language:** Go 1.26, single module `github.com/morphis/gummi`.
- **Binary:** `cmd/gummi` → `bin/gummi`. Run with no args in any directory: that directory is the workspace.
- **TUI stack:** Bubbletea v2 / Lipgloss v2 / Bubbles v2 (Charm).
- **Storage:** SQLite (`modernc.org/sqlite`, pure-Go, no cgo).
- **Runtime workspace:** a `.gummi/` dir created lazily in the target
  workspace (state DB, `config.yaml`, `memory/`, `skills/`), with a
  `.gitignore` of its own that ignores all of it.

The mental model (DESIGN §29–§33, decisions 33–38):

- The **workspace** is the one directory gummi was started in (any
  directory, a git checkout or not; DESIGN §30). Every session works in it,
  beside every other. gummi does no git at all: no worktree, no branch,
  no repository settings. Where a session works, planning, committing,
  pushing and opening a pull request are the session's own harness's,
  with whatever git, `gh` and credentials its environment has.
- A **session** is a freeform record (`FF`, `KindFreeform`) holding
  `StageOpen` until it is closed at `StageDone`: a coding agent in the
  workspace. What earlier sessions learned reaches it through project
  memory, the skill pack and `past_search` over every past thread.
- Any session that is not itself a child may be an **agent**: under a
  person's standing allowance it starts sessions with a prompt and an envelope carved out of its own
  pool, reads, steers, stops and closes them, and answers their
  questions or hands them to the person (`engine/orchestrate.go`). It is
  woken when one of its sessions ends a turn, asks, spends its envelope
  or closes. No session starts another.
- gummi keeps **money** (every session's envelope; no agent raises one) and
  **the person's say** (the allowance; a question an agent hands on)
  and nothing else. There is no workflow, spec, profile, landing, stack,
  diff review, publishing, worktree or repository any more.
- The workspace has one **default agent and model**, `config.yaml`'s
  `agent:` block, written by the first-run setup; a session may pick
  another, and switch mid-conversation.

Sessions of the retired workflow kinds (feature, bug, research, goal) may
still sit in an old database: they are read-only, and gummi refuses to
run them. The tables of the removed features are left in place and
never read.

Read `README.md` for the user-facing overview; the full key table is `?`
(or `alt+/` while composing) in the TUI.

## Package map (`internal/`)

Each package has a real doc comment at the top of its lead file — read it
before touching the package. Dependency flow is roughly
domain → state → engine → ui, with agent as a leaf service.

| package | responsibility |
|---|---|
| `domain` | Core types: sessions (plus the read-only rows of the retired workflow kinds), stages, schedules, objectives. No I/O. |
| `state` | SQLite store: sessions, their conversations, session events and the search over them (`pastsearch.go`), decisions, sequences, schedules, the sessions an agent started (`dispatch.go`, the parent link) and whether an agent may start them (`allowance.go`), the workspace's layout (`workspace.go`). |
| `engine` | The orchestrator. Runs sessions on agent backends, routes turns, streams activity. Start here to trace behavior. `freeformsession.go` is a session's whole working life — its per-session lock and its envelope. `orchestrate.go` is an agent's tools (`session_start`, `session_list`, `session_status`, `session_send`, `session_stop`, `session_close`, `session_answer`, `session_escalate`, `schedule_propose`), the allowance, the envelope carving and the wakes. `sessionmodel.go` is the agent and model a session picks, starting a backend the workspace did not launch and switching mid-conversation; `triage.go` names a session from its first request, `objective.go` audits a session's objective, `pastsearch.go` is `past_search`. |
| `agentcli` | Detects which coding-agent CLIs are installed on this machine; shared by the first-run setup and `cmd/gummi`'s default-backend fallback. |
| `agent` | Adapter layer over concrete agents. Interfaces hide the backend: `copilot` (default), `claude`, `opencode`, `antigravity` (agy over ACP), `codex` (Codex CLI over `app-server`) — the five supported agents — plus `headless` (the line protocol the TUI and web e2e scripts drive) and `fake.go` for tests. |
| `sessionmint` | The one recipe for minting a session. Refuses the retired kinds. |
| `schedule` | Pure policy for **schedules and heartbeats** — sessions that come back on a clock. Cron parse, compile, `Due`, `Next` and `Advance` (missed fires coalesce). No clock, no IO, no store. |
| `sessionrun` | Pure read model: one session's record → how it ran (its passes, what each cost, how long it waited). Shared by per-session spend summaries and `fleetrun`. |
| `fleetrun` | Pure fold at the workspace scale: every session's run → the Spend page and TUI Spend overlay report. Reuses `sessionrun` per session. |
| `skillpack` | The workspace skill pack (DESIGN §23): `.gummi/skills`, its curator's writes, a session's staged changes and their delivery to claude, copilot, opencode and antigravity. |
| `firstrun` | Pure rules of the first-run setup: which agents are usable, the preselected model, and the `agent:` block it writes. |
| `config` | Loads `.gummi/config.yaml` (the default agent, triage, instructions, hooks, curator). |
| `notify` | Terminal bell / desktop notification on needs-attention. |
| `hooks` | Runs `hooks:` scripts when the workspace changes. |
| `atomicfile` | Crash-safe file writes. |
| `attachment` | The content-addressed store for images a person attaches through the web page, under `.gummi/attachments`, keyed by the sha256 of their bytes. |
| `gummidir` | Where a workspace keeps its gummi directory: `<root>/.gummi`, or the directory `$GUMMI_DIR` names. A leaf every other package asks. |
| `rmtree` | `RemoveAll` that also takes read-only trees (a Go module cache in a session's scratch directory) without following links. Use it for any per-session directory an agent may have built in. |
| `childproc` | How gummi starts a process it supervises: `Group` (own process group, killed whole on cancel) and `Start` (on Linux, dies with gummi even when gummi is killed outright). Use both for any agent backend or watch you spawn. |
| `term` | A person's own shell on a pty in the workspace, for the web face's Terminal panel (`gummi web --terminal`). Not an agent surface and not sandboxed; `web/routes_term.go` decides who may open one (DESIGN §20.5). |
| `gittest` | Blank-imported by every test package that builds a git repository in a `t.TempDir`: switches off git's detached auto-maintenance, which otherwise outlives the command a test ran and fails the TempDir cleanup. |
| `ui` | The Bubbletea v2 TUI (split priority rail + inline new-session draft, session thread, inbox, Focus Mode, command palette, model/budget/spend overlays, inline `/` and `@` completion in `complete.go`, live web-host attachment in `remote.go`) and `ui.Bridge`, which runs the model headlessly for `internal/web`; `web*.go` is what the web page is told, `bridge.go` routes its writes, and `allowance.go` is the agent's start-sessions switch. |
| `web` | `gummi web`: serves the workspace to a browser as a page of its own (DESIGN §20, §33). Holds no workspace: it asks the TUI's model, run headless behind `ui.Bridge`, for every read and write. Pairing and device tokens (`pair.go`), same-origin and auth (`auth.go`), the SSE hub (`hub.go`), one `routes_*.go` per area, and the page itself under `assets/` (plain ES modules, no build step, strict CSP — no inline script or style). |
| `web/push` | Web Push from the host with the standard library alone. |
| `webapi` | The JSON contract between `internal/web` and its page: types only, golden-tested shapes. Change a shape here first. |
| `webclient` | Go HTTP + SSE client for `gummi web`'s `webapi` contract, plus `TokenStore` (`$XDG_CONFIG_HOME/gummi/tui-tokens.json`, mode `0600`). Lets a local TUI attach to a running `gummi web` host (`cmd/gummi/attach.go`, `internal/ui/remote.go`). |
| `threadfold` | Pure fold of a session's event log into what a thread draws — its conversations, answered decisions, and the structured `Items` the web page renders — in the words the TUI thread uses. Both faces read it. |
| `decisions` | Pure rules for a session's open decisions: which one a session shows (`Rank`), its attention lane, how an `ask_user` question is offered as options, and what an answer says. Both faces read it. |
| `driver` | The unattended session loop behind `gummi run`: mints a session from a prompt and drives it to its end with no person present — a question is answered with its recommended option, each answer put on the NDJSON stream. Money is never decided: a spent envelope stops it as `exhausted`. Exit statuses are `driver.Status.ExitCode`. |
| `mcp` | Backs the hidden `gummi __mcp` shim: bridges an agent backend's MCP stdio calls to a live session's tools (`--session <id>`). |

`cmd/gummi` holds `main.go` and the few commands there are: the TUI (no
arguments), `web` (with `pair`, `devices` and `unpair`), `run` (one session,
unattended), `doctor`, `version` and the hidden `__mcp` shim. Everything else
a person does is in the TUI or on the web page; do not add a command-line
verb for it.

**Flags are declared once.** Cobra owns routing, help, completion *and*
parsing: every flag is declared in `cobra.go`'s `bind*Flags` functions, and a
command body reads what cobra parsed through `cliFlags`. Do not add a
`flag.NewFlagSet` to a command — `TestNoCommandParsesItsOwnFlags` fails if you
do. Tests drive commands through the real tree via `runCLI` rather than
calling `runXxx` directly.

`internal/deps.go` (build tag `pin`) blank-imports the pinned Charm stack
— that's why `make build` runs `go build -tags pin ./...` too.

## Build, test, lint

Use the Makefile targets — don't hand-roll `go` invocations:

```sh
make build          # go build -o bin/gummi ./cmd/gummi  (+ -tags pin ./...)
make test           # go test ./...
make lint           # go vet + golangci-lint (v2 config in .golangci.yml)
make ci             # build + test + lint — run this before considering work done
make golden-update  # regenerate UI snapshot goldens (see below)
```

Scoped iteration while developing:

```sh
go test ./internal/engine/...          # one package
go test ./internal/ui/ -run TestWorkspaceView80  # one test
go test -tags pin ./...                # match the build tag when compiling everything
```

## Testing conventions

- **No network, no real agents.** Tests use the in-process
  `internal/agent/fake.go` — never spawn `copilot`
  or hit an API in a test. Follow that pattern for new engine/UI tests.
- **UI golden files.** Several `internal/ui/...` packages snapshot
  rendered output into `testdata/` via `x/exp/golden`. After an
  intentional UI change, run `make golden-update`, then **inspect the
  diff** before committing — goldens are the review surface.
- **SQLite store** is pure-Go; tests spin up throwaway DBs. Injectables
  like `CreatedAt at time.Time` exist so tests stay deterministic — use them.
- `_test.go` files are exempted from `gosec`/`errcheck` in the linter
  config; don't paper over real issues by moving code into tests.

## Running / trying it live

```sh
make demo   # throwaway directory to start gummi in — safe sandbox to poke the TUI
make e2e    # scripted TUI drive asserting the full lifecycle (needs tmux)
```

Running the real TUI (`bin/gummi`) works in any directory; the default
backend needs an authenticated GitHub Copilot CLI. To drive agents without
Copilot auth, set `GUMMI_AGENT=headless` with `GUMMI_AGENT_CMD` pointed at
a BYOK/local endpoint's adapter (`GUMMI_HEADLESS_CREDITS_PER_1K` prices its
spend into credits). To try `gummi run` without spending money, point it
at the scripted agent: `GUMMI_AGENT=headless
GUMMI_AGENT_CMD=$PWD/scripts/web-e2e-agent.py GUMMI_E2E_FAST=1 bin/gummi run
--envelope 5 "<prompt>"` in a throwaway directory (a `[keyword]` in the
prompt picks its scenario). With no usable agent, creating sessions
still works — the workspace just stays static. Key env vars are tabled in
`docs/CONFIGURATION.md`.

## Conventions & guardrails

- **gummi keeps money and the person's say, and nothing else**
  (decisions 33, 34 and 35, DESIGN §29, §30 and §31). There is no stage graph,
  workflow, spec, landing or review gate, and no configuration adds one
  back. gummi does no git: no worktree, branch, commit, rebase, push,
  merge or PR is gummi's to make — the session's harness does those with
  its own environment, wherever in the workspace it chooses to work.
- **An agent's power over its sessions has two limits, and they do not
  bend**: it starts one only under the person's standing allowance, and
  a child's envelope comes out of the agent's pool and never past what
  that pool has left. Only a person raises an envelope. A question an
  agent hands on reaches the person, who may always answer on the
  session's own page; the first answer wins.
- **The retired kinds are read-only.** A feature, bug, research or goal
  session left in an old database is shown but never run, minted or copied
  again; gummi refuses with a sentence naming it as retired. Do not add
  a path that drives one.
- **Every session works in the one workspace** (DESIGN §30): `Engine.locate`
  answers the workspace root for every session. Do not add a per-session
  directory, repository choice or home back.
- **A person reads a session as its title and its type, not its id.** The
  id (`FF-178`) stays the stored key and the machine
  contract (NDJSON, `--json`, the web API). Where a sentence names a
  session, say `f.Name()` (its title, quoted and cut short; `Shell.sessionName`
  from an id alone, `sessionName` on the page) and `f.TypeName()` (Session,
  Agent, Feature …). The number, `id.Ref()` (`#178`), is the handle for
  typing a session: it belongs on the session's own head, not on a workspace row or
  in a notice. Where one is typed, read it through
  `Store.ResolveSession`, which takes `178`, `#178` or the id. Never put a `Ref` in a commit message or
  anything else bound for GitHub — `#178` is an issue there — or in a
  printed shell command, where `#` starts a comment.
- **Formatting:** `gofumpt` + `goimports` (enforced by golangci-lint v2).
- **Errors on cleanup paths** (`Close`, `os.Remove` in defer) are
  intentionally unchecked per the linter's `exclude-functions` — match
  that; don't add noise elsewhere.
- Commit style follows the existing log: `type(scope): summary`
  (e.g. `feat(engine,ui): ...`, `fix(ui): ...`).
- **Never commit or reference plans.** Do not add planning documents,
  scratch plans, or TODO/plan files to the repo, and do not reference a
  plan (yours or the user's) in code comments or commit messages. Commit
  messages describe the change itself, not the process that produced it.
- **Never mention the model or agent in commit messages.** No model
  names, no "generated by", no co-authored-by/attribution trailers, no
  reference to an AI or agent having made the change. Write commits as a
  human author would. (This is about *authorship metadata* — gummi's
  product domain legitimately talks about agents and roles; that
  vocabulary belongs in code and messages when it describes the feature.)

## Where to look first

- What a session does → `internal/engine/freeformsession.go`, then
  `engine.go`.
- What an agent may do to its sessions, how a child's envelope is carved,
  how a question reaches the agent first and when it is woken →
  `internal/engine/orchestrate.go`; its switch is `internal/ui/allowance.go`
  and `internal/state/allowance.go`.
- A TUI bug → `internal/ui` (`shell.go`, `workspace.go`, `thread.go`, `threadinput.go`, `draft.go`, `complete.go`, `remote.go`, `inbox.go`).
- TUI attaching to a running `gummi web` host → `cmd/gummi/attach.go`, `internal/webclient`, `internal/ui/remote.go`.
- A web face bug → `internal/web` for the server and page, `internal/ui/web*.go`
  and `internal/ui/bridge.go` for what the page is told and how its writes
  reach the workspace. The web face never decides anything itself: if a web
  answer differs from the TUI's, the fix belongs in the shared code
  (`threadfold`, `decisions`, the Shell), and `TestWebDecisionsMatchThePicker`
  is the test that should have caught it. Browser tests live in `e2e/web`
  (`scripts/web-e2e.sh`, Playwright). A UX review is `scripts/web-ux.sh`: a
  Playwright tour of the page's journeys, photographed and probed into
  `e2e/web/ux-out/` (not a test, not in CI).
- "what did this session cost / how did it run" → `internal/sessionrun`, then its
  readers (`internal/fleetrun`, `internal/ui/wsstats.go`). The derivation lives in one place on purpose: two
  surfaces that disagree about what a session cost are worse than one.
- "how is the whole workspace running / the timeline" → `internal/fleetrun`,
  then its one reader (`internal/ui/wsstats.go`).
- Agent/model wiring → `internal/agent`, `internal/engine/sessionmodel.go`
  and `cmd/gummi`'s `defaultAgent` (env, then `config.yaml`'s `agent:`).
- Anything architectural or a "why is it this way" question →
  `docs/DESIGN.md` (its **Decisions** list in §10 is binding; §29–§33,
  decisions 33–38, are the current model and supersede the
  workflow, publishing, landing, stack, worktree and repository
  sections, which are kept as history).
