# Gummi Teamwork P1 Design — Autonomy, Ownership, Enforcement, Handoff, Artifacts & Controls

> Status: Proposed (decisions agreed in FF-1417 on top of `main` `71bc91f3`)
> Scope: P1 roadmap items closing the core architectural gaps between Gummi `/teamwork` and Antigravity `/teamwork`, while preserving Gummi's multi-backend heterogeneity, shared budget pool, interrupt steering, and data-not-workflow philosophy.

---

## 1. Goals & Guiding Principles

P0 (`71bc91f3`) fixed correctness, identity, worktree, and projection bugs in Gummi's `/teamwork`. P1 addresses the six structural gaps that still prevent Gummi `/teamwork` from running multi-hour / overnight projects smoothly and safely:

1. **Autonomous milestone execution** (default) with optional human-gated mode.
2. **Real Orchestrator ownership** of the execution ledger (`depends_on`, tracks, assignees, gate evidence).
3. **Structural role enforcement** (`read_only`, exclusive file ownership `owns`, concrete Integrity Mode rules).
4. **Non-destructive Orchestrator handoff** with durable transcript archives and engine-driven nudges.
5. **Structured artifacts directory** (`.gummi/teamwork/<slug>/`) with engine-projected `PLAN.md` / `PROGRESS.md` and agent-maintained `KNOWLEDGE.md` / `PITFALLS.md`.
6. **Interactive Web Teamwork controls** plus a **lightweight TUI Teamwork/Swarm view**.

**Invariants preserved from `DESIGN.md §3y`:**
- **Data, never a workflow:** SQLite rows and projected Markdown files remain declarative state; the engine validates invariants (overlap checks, dependency warnings, capability checks) rather than hardcoding a rigid state machine.
- **Heterogeneous multi-backend teams:** Every feature degrades cleanly across `claude`, `codex`, `antigravity`, `opencode`, `copilot`, and local `skoll`/`puder` backends.
- **Stable session IDs & tree-wide budget:** Orchestrator session ID stays stable across handoffs; Sentinel remains the root budget and escalation anchor.

---

## 2. Locked Design Decisions

| Area | Decision |
| --- | --- |
| **P1.1 Gate Mode** | **`autonomous` default**, `human` opt-in per teamwork (chosen during Phase 1 scoping). |
| **P1.2 Milestone Ownership** | **Orchestrator** owns execution ledger (`teamwork_milestone_update`, `teamwork_milestone_add`); **Sentinel** owns `BRIEF.md`, budget/scope changes, `teamwork_plan_set` (initial/reset), and `teamwork_finish`. |
| **P1.3 Enforcement** | **`read_only: true`** via `agent.SessionOpts.ReadOnly` (graceful warning when unsupported) + **hard spawn-time `owns` overlap rejection** + **advisory post-turn diff audit** + concrete Integrity Mode rules injected into Auditor / Success Auditor briefs. |
| **P1.4 Handoff** | **Stable Orchestrator session ID** + full prior generation transcript archived to `.gummi/teamwork/<slug>/handoffs/gen-N.md` before reset + **engine nudge** at milestone close or `>65%` context utilization. |
| **P1.5 Artifacts** | **Engine-projected** `PLAN.md` & `PROGRESS.md` (rendered automatically from SQLite on every mutation) + **agent-maintained** `KNOWLEDGE.md` & `PITFALLS.md`. |
| **P1.6 UI Surface** | **Both** Web Teamwork pane interactive controls **and** a lightweight TUI Teamwork/Swarm view. |

---

## 3. Detailed Design

### 3.1 P1.1 — Autonomous vs. Human-Gated Milestone Mode (`gate_mode`)

#### Data Model (`internal/domain/teamwork.go`, `internal/state/store.go`, `internal/state/teamwork.go`)
Add `GateMode` to `domain.Teamwork` and `teamworks`:
```go
const (
    GateModeAutonomous = "autonomous" // default
    GateModeHuman      = "human"
)

type Teamwork struct {
    // ... existing fields ...
    GateMode   string // "autonomous" (default) | "human"
    Generation int    // orchestrator handoff generation, starts at 1 (see §3.4)
}
```
- SQLite migration (idempotent `ALTER TABLE teamworks ADD COLUMN`):
  - `gate_mode TEXT NOT NULL DEFAULT 'autonomous'`
  - `generation INTEGER NOT NULL DEFAULT 1`
- Validation helper `domain.ValidGateMode(mode string) bool`.

#### Scoping & Tooling (`internal/engine/teamwork.go`)
- `teamwork_begin` accepts optional `gate_mode: "autonomous" | "human"` (defaults to `"autonomous"`).
- `teamworkSentinelHint` instructs Sentinel to confirm gate mode alongside integrity mode during Phase 1 scoping (defaulting to autonomous unless the person asks to approve every milestone).
- Prompt behavior split:
  - **`autonomous` mode:** Once the person approves `BRIEF.md` and `teamwork_begin` runs, Project Orchestrator advances milestones autonomously as soon as independent Critic / Challenger / Auditor verification passes on the board, recording gate evidence on the milestone row and marking it `done`. Sentinel is **not** interrupted between milestones; the person is interrupted only for:
    1. Escalated `ask_user` decisions (`worker → orchestrator → sentinel → person`),
    2. Budget exhaustion, or
    3. Final delivery sign-off after `Success Auditor` completes.
  - **`human` mode:** Orchestrator marks a milestone `gated` with verification evidence and `@sentinel` wakes Sentinel, who presents the gate to the person via `ask_user` (or the person approves/holds directly from the Web Milestones tab, see §3.6). Only on approval does the next milestone start.

---

### 3.2 P1.2 — Orchestrator Ownership of the Execution Ledger & Rich Milestones

#### Data Model (`internal/domain/teamwork.go`, `internal/state/store.go`, `internal/state/teamwork.go`)
Extend `domain.Milestone` and `teamwork_milestones`:
```go
type Milestone struct {
    Teamwork  string
    N         int
    Title     string
    State     string   // pending | active | gated | done
    Gate      string   // acceptance criteria
    Notes     string   // status / verification notes
    DependsOn []int    // JSON array of milestone numbers, e.g. [1, 2]
    Track     string   // optional parallel track label, e.g. "backend", "ui"
    Assignees []string // JSON array of @member names, e.g. ["engine-swarm"]
    Evidence  []string // JSON array of links/refs, e.g. ["board:#18", "artifact:PROGRESS.md"]
    UpdatedAt time.Time
}
```
- SQLite columns added via idempotent `ALTER TABLE teamwork_milestones ADD COLUMN`:
  - `depends_on TEXT NOT NULL DEFAULT '[]'`
  - `track TEXT NOT NULL DEFAULT ''`
  - `assignees TEXT NOT NULL DEFAULT '[]'`
  - `evidence TEXT NOT NULL DEFAULT '[]'`
- New store method:
  - `(*Store).AddMilestone(ctx context.Context, m domain.Milestone) (domain.Milestone, error)` — appends with `N = max(N) + 1` (or explicit `N` if unused), preserving all existing rows instead of wiping them like `SetPlan`.
  - `(*Store).UpdateMilestone(...)` extended to optionally patch `Title`, `State`, `Gate`, `Notes`, `DependsOn`, `Track`, `Assignees`, and `Evidence` (nil/omitted fields preserved).

#### Tool Ownership Split (`internal/engine/teamwork.go`, `internal/engine/asktool.go`)

| Tool | Sentinel | Orchestrator | Success Auditor |
| --- | :---: | :---: | :---: |
| `teamwork_brief_draft` | Yes (Scoping) | No | No |
| `teamwork_begin` | Yes (Scoping) | No | No |
| `teamwork_plan_set` | Yes (initial / full reset) | No | No |
| `teamwork_milestone_add` | Yes | **Yes** | No |
| `teamwork_milestone_update` | Yes | **Yes** | No |
| `teamwork_read` | Yes | Yes | Yes |
| `teamwork_handoff` | No | Yes | No |
| `teamwork_audit_start` | Yes | No | No |
| `teamwork_finish` | Yes | No | No |

- **Dependency guard (advisory, not blocking):** When `teamwork_milestone_update` sets a milestone to `active` or `done` while any `depends_on` milestone is not `done`, the tool succeeds (keeping Gummi's non-workflow stance) but includes a clear warning in its tool output naming the unmet dependencies.
- **Human-mode guard:** In `gate_mode == "human"`, if Orchestrator calls `teamwork_milestone_update(..., state="done")` directly, the engine returns an error instructing Orchestrator to set `state="gated"` and mention `@sentinel` (Sentinel or the Web UI approve action transitions `gated → done`). In `autonomous` mode, Orchestrator can transition directly to `done` (requiring at least one `evidence` entry or non-empty `notes` so gates aren't silently rubber-stamped).

---

### 3.3 P1.3 — Structural Role Enforcement (`read_only`, `owns`, Integrity Rules)

#### 1. `read_only: true` on `swarm_member_add`
- Add `read_only` (`bool`, default `false`) to `domain.SwarmMember`, `swarm_members` table (`read_only INTEGER NOT NULL DEFAULT 0`), and `swarm_member_add` schema.
- When `FreeformSession.ensureBackend` constructs `agent.SessionOpts` for a swarm member with `mm.ReadOnly == true`:
  - Check `backend.Capabilities().ReadOnlyEnforce`.
  - If `true`: set `opts.ReadOnly = true` (structurally stripping all write tools).
  - If `false`: do **not** fail the spawn; instead inject a prominent read-only system constraint into `opts.SystemHints` **and** return a clear warning in `swarm_member_add`'s tool result (`"note: backend <name> lacks ReadOnlyEnforce; read-only is prompt-enforced only"`).
- Default `teamwork_audit_start` (Success Auditor) to `read_only: false` (it may need to run tests/benchmarks) unless Sentinel passes `read_only: true`, while `teamworkOrchestratorHint` instructs Orchestrator to spawn Explorers and Critics with `read_only: true`.

#### 2. Exclusive File Ownership (`owns`) on `swarm_member_add`
- Add `owns` (`[]string`, path/glob patterns relative to the workdir, e.g. `["internal/engine/swarm.go", "internal/ui/**"]`) to `domain.SwarmMember`, `swarm_members` (`owns TEXT NOT NULL DEFAULT '[]'`), and `swarm_member_add` schema.
- **Hard spawn-time overlap check:**
  - Before creating the member session, if `read_only` is `false` and `owns` is non-empty, compare each pattern against every **active, non-read-only** roster member's `owns` patterns (unless either member has `copy: true`, since worktree copies are isolated).
  - Overlap detector (`internal/engine/owns.go`): normalize paths, check exact match, prefix/directory containment (`dir/**` vs `dir/file.go`), and `doublestar`/glob overlap.
  - On overlap: **reject `swarm_member_add`** with a clear error naming the conflicting `@member` and overlapping pattern(s).
- **Advisory post-turn diff audit:**
  - When a non-read-only member with non-empty `owns` ends a turn in a git workspace, run `git status --porcelain` (diffed against the pre-turn dirty snapshot recorded at turn start, so pre-existing dirty files aren't false positives).
  - If any newly modified/created file falls outside the member's `owns` globs, post an advisory warning on the board mentioning `@orchestrator` (or `@coordinator`) and `@<member>` listing the out-of-scope paths.
- **UI surfacing:** Expose `ReadOnly bool` and `Owns []string` on `webapi.SwarmMember` so the Web Members card renders a `read-only` pill and owned path chips.

#### 3. Concrete Integrity Mode Rules
- Add `integrityRules(mode string) string` in `internal/engine/teamwork.go` returning concrete, actionable checklists:
  - **`development`** (default): real builds and real tests must run; no mocked/stubbed pass criteria, no `t.Skip` to hide failures, no silently swallowing errors.
  - **`demo`**: all `development` rules, plus no reading or hardcoding against hidden evaluation/test source, end-to-end runnable demo verified from real command output.
  - **`benchmark`**: all `demo` rules, plus strict baseline/reproducibility discipline (no cheating metrics, no overfitting to benchmark inputs, stdlib/allowed dependencies only when specified, report exact commands and variance).
- Inject `integrityRules(tw.Integrity)` directly into:
  1. `teamworkOrchestratorHint` (so Orchestrator includes them in Auditor/Challenger briefs), and
  2. `teamworkSuccessAuditorHint` (so Success Auditor enforces them end-to-end).
- Update `teamworkSentinelHint` with the 4 concise scoping shortcut questions (mocked passes? skipping/weakening tests? peeking at eval tests? external shortcuts vs from-scratch?) so Sentinel maps user answers cleanly to `development` / `demo` / `benchmark`.

---

### 3.4 P1.4 — Non-Destructive Orchestrator Handoff & Auto-Trigger

#### Archiving Before Context Reset (`internal/engine/teamwork.go`, `internal/engine/freeformbuiltins.go`)
Currently `teamwork_handoff` calls `truncateAll()` + `restartBackend()` on the Orchestrator session, erasing the prior generation's transcript.
- Before `truncateAll()`, serialize the Orchestrator's conversation messages for the current generation (`tw.Generation`) to:
  ```
  .gummi/teamwork/<project>/handoffs/gen-<N>.md
  ```
  using `atomicfile.Write` (header with timestamp, generation number, model/backend, spend, handoff summary, followed by ordered turns).
- Increment `tw.Generation` in SQLite (`(*Store).IncrementTeamworkGeneration(ctx, tw.ID)`).
- Keep the **same Orchestrator session ID** so board identity (`orchestrator`), rail rollups, and open browser tabs remain stable.
- Post a board note recording the archive path (`"handed off to generation N+1; archived gen-N transcript to .gummi/teamwork/<project>/handoffs/gen-N.md"`).

#### Engine-Driven Auto-Nudge
- Track per-Orchestrator nudge state in memory (reset on handoff so we don't spam every turn):
  1. **Context threshold trigger:** After an Orchestrator turn completes, check its latest context utilization (`contextPct` from session token metrics). If `contextPct >= 65` and not yet nudged for this generation, append a one-time system/nudge note on the next wake (or immediate hint) advising Orchestrator to call `teamwork_handoff` at the next clean boundary.
  2. **Milestone close trigger:** When a milestone transitions to `done` (or `gated`) and `contextPct >= 45` (or >= 15 orchestrator turns in the current generation), include a handoff reminder in `teamwork_milestone_update`'s return text: `"milestone #N closed — consider calling teamwork_handoff to start the next milestone with a fresh context (gen-M will be archived automatically)."`.

---

### 3.5 P1.5 — Structured Teamwork Artifacts Directory

Standardize `.gummi/teamwork/<project>/` (gitignored under `.gummi/`):
```
.gummi/teamwork/<project>/
├── BRIEF.md                 # Approved brief (written by teamwork_begin)
├── PLAN.md                  # Engine-projected from SQLite (milestones, depends_on, tracks, gates)
├── PROGRESS.md              # Engine-projected from SQLite (live status, assignees, evidence, generation, active roster)
├── KNOWLEDGE.md             # Agent-maintained shared architectural facts & conventions
├── PITFALLS.md              # Agent-maintained dead ends, traps, and failed approaches
└── handoffs/
    ├── gen-1.md             # Archived orchestrator generation 1 transcript
    └── gen-2.md
```

#### Engine Projection (`internal/engine/teamwork_artifacts.go`)
- `(*Engine).projectTeamworkArtifacts(ctx, tw)` atomically renders `PLAN.md` and `PROGRESS.md` from SQLite:
  - Called automatically after `teamwork_begin`, `teamwork_plan_set`, `teamwork_milestone_add`, `teamwork_milestone_update`, `teamwork_handoff`, `teamwork_audit_start`, and `teamwork_finish`.
  - `PLAN.md`: Project metadata (`project`, `dir`, `integrity`, `gate_mode`), milestone table with `N`, `Title`, `Track`, `Depends On`, and `Gate` criteria.
  - `PROGRESS.md`: Current phase, orchestrator generation, milestone completion summary (`done / total`), per-milestone status/assignees/evidence/notes, and active roster snapshot.
- `KNOWLEDGE.md` and `PITFALLS.md`:
  - Seeded with brief header templates on `teamwork_begin` (never overwritten if already present).
  - Add a lightweight `teamwork_note_append` tool (available to Orchestrator, Workers, and Success Auditor) with `file: "knowledge" | "pitfalls"` and `entry: string` that appends a timestamped, attributed bullet (`- [YYYY-MM-DD @member] ...`) atomically under a per-teamwork mutex, preventing concurrent write races between parallel workers.
- Inject the artifact paths into Orchestrator, Worker, and Success Auditor prompts so fresh agents orient in one read instead of scraping board history.

---

### 3.6 P1.6 — Interactive Web Teamwork Controls & Lightweight TUI View

#### Web Teamwork Pane (`internal/web/routes_swarm.go`, `internal/webapi/`, `internal/web/assets/swarmpanel.js`)
1. **Member quick actions** (on each active member card in `Members` tab):
   - **Stop turn** button → `POST /api/sessions/{id}/swarm/members/{name}/stop` (calls engine's `swarmMemberStop` / interrupts current turn).
   - **Retire** button (with inline confirm) → `POST /api/sessions/{id}/swarm/members/{name}/retire` (calls `swarmMemberRemove`, cleans up worktree).
2. **Milestone gate actions** (on `gated` milestone rows in `Milestones` tab, primarily for `human` gate mode):
   - **Approve** button → `POST /api/sessions/{id}/teamwork/milestones/{n}/approve` (marks milestone `done`, re-projects `PROGRESS.md`, posts `@orchestrator Milestone #N approved by user` on the board to wake Orchestrator).
   - **Hold / Request changes** button (optional short note input) → `POST /api/sessions/{id}/teamwork/milestones/{n}/hold` (returns milestone to `active` with note, posts `@orchestrator Milestone #N held: <note>` on the board).
3. **Artifacts tab / drawer** (inside Teamwork pane):
   - `GET /api/sessions/{id}/teamwork/artifacts` lists available files (`BRIEF.md`, `PLAN.md`, `PROGRESS.md`, `KNOWLEDGE.md`, `PITFALLS.md`, `handoffs/gen-*.md`) and `GET /api/sessions/{id}/teamwork/artifacts/{name}` serves their Markdown content rendered with Gummi's existing markdown renderer.
4. **Open `tw.Dir` in Terminal**:
   - Action button in the Teamwork Overview header that opens Gummi's integrated terminal panel (`term`) with `cwd = tw.Dir`.
5. **Display new P1 metadata**:
   - Overview header shows `gate_mode` badge (`autonomous` / `human`) and `gen N` badge.
   - Milestones tab shows `track` pill, `depends_on` badges, `assignees`, and clickable `evidence` links (`board:#N` jumps directly to post `#N` in the Board tab!).
   - Members tab shows `read-only` badge and `owns` path chips.

#### Lightweight TUI Teamwork/Swarm View (`internal/ui/swarmview.go`, `internal/ui/keys.go`, `internal/ui/model.go`)
Match Antigravity CLI's `/agents` + `/swarm board` + `Alt+J` ergonomics without bloating the TUI:
- **Toggle keybinding:** `g w` (matching Web's `g w`!) opens a full-height Teamwork/Swarm overlay when the active session belongs to a swarm or teamwork; `Esc` / `g w` closes it.
- **Three lightweight tabs** (`1`/`2`/`3` or `Tab`):
  1. **Board** — scrollable live feed of board posts (`#N from → @mentions: text`, with `Enter` to expand a long post in full).
  2. **Milestones** (Teamwork only) — compact ledger showing `N`, `State`, `Track`, `Title`, `DependsOn`, `Assignees`.
  3. **Members** — roster table showing `@name`, `role`, `state` (`working` / `waiting` / `needs you`), `read-only`/`owns`, `model`, `spend`; `Enter` switches the TUI to that member's session.
- **Jump-to-question (`Alt+J` / `J` in overlay):** Jumps directly to the first child/member session currently waiting on `Needs you` (`ask_user` / escalated question).

---

## 4. Implementation Plan (Swarm-Ready Slices)

P1 decomposes cleanly into **4 non-overlapping worker slices** + 1 verifier:

1. **`@p1-state-domain`** — `internal/domain/teamwork.go`, `internal/domain/swarm.go`, `internal/state/store.go`, `internal/state/teamwork.go`, `internal/state/swarm.go`, `internal/state/*_test.go`
   - Add `GateMode`, `Generation` on `Teamwork`; `DependsOn`, `Track`, `Assignees`, `Evidence` on `Milestone` + `AddMilestone`; `ReadOnly`, `Owns` on `SwarmMember`; idempotent SQLite migrations + tests.
2. **`@p1-engine-teamwork`** — `internal/engine/teamwork.go`, `internal/engine/teamwork_artifacts.go` (new), `internal/engine/asktool.go`, `internal/engine/freeformbuiltins.go`, `internal/engine/teamwork_test.go`
   - P1.1 `gate_mode` wiring & prompts; P1.2 `teamwork_milestone_add` + Orchestrator ledger ownership + dependency/human-gate guards; P1.3 concrete `integrityRules` + 4 scoping questions; P1.4 transcript archival (`handoffs/gen-N.md`) + `Generation` increment + context/milestone auto-nudge; P1.5 `PLAN.md`/`PROGRESS.md` auto-projection + `teamwork_note_append` for `KNOWLEDGE.md`/`PITFALLS.md`.
3. **`@p1-engine-enforce`** — `internal/engine/swarm.go`, `internal/engine/owns.go` (new), `internal/engine/freeformsession.go`, `internal/engine/swarm_test.go`, `internal/engine/owns_test.go` (new)
   - P1.3 `read_only` flag on `swarm_member_add` wired to `agent.SessionOpts.ReadOnly` with capability check & graceful fallback warning; `owns` glob overlap rejection at spawn time + pre-turn/post-turn git diff advisory audit on turn end.
4. **`@p1-ui-web-tui`** — `internal/webapi/`, `internal/ui/webswarm.go`, `internal/web/routes_swarm.go`, `internal/web/assets/swarmpanel.js`, `internal/ui/swarmview.go` (new), `internal/ui/keys.go`, `internal/ui/model.go`, `internal/ui/webswarm_test.go`
   - P1.6 Web interactive controls (member stop/retire, milestone approve/hold, artifact viewer, open terminal in `tw.Dir`, new P1 badges/links) + TUI `g w` Teamwork/Swarm overlay (`Board`, `Milestones`, `Members`, `Alt+J` jump-to-question).

---

## 5. Verification Strategy

- **Unit & integration tests:**
  - `internal/state`: migration idempotency on pre-P1 SQLite DBs, `AddMilestone`, JSON round-trip for `DependsOn`/`Assignees`/`Evidence`/`Owns`.
  - `internal/engine`:
    - Autonomous vs human gate transitions (including human-mode refusal on direct `done`).
    - `read_only: true` on `ReadOnlyEnforce` backend vs non-enforcing backend (warning emitted, spawn succeeds).
    - `owns` overlap rejection (exact, directory prefix, glob), worktree `copy: true` exemption, and post-turn out-of-scope diff board warning.
    - `teamwork_handoff` archiving `handoffs/gen-1.md`, incrementing `Generation`, and triggering nudge at `>65%` context.
    - `PLAN.md` / `PROGRESS.md` projection + concurrent `teamwork_note_append` into `KNOWLEDGE.md` / `PITFALLS.md`.
  - `internal/ui` & `internal/web`: HTTP endpoint tests for member stop/retire, milestone approve/hold, artifact listing/reading (including path-traversal rejection); TUI overlay render & keybinding tests (`g w`, tab switch, `Alt+J`).
- **CI gate:** `make ci` (`build`, `test`, `vet`, `golangci-lint`) + `node --check` on modified web JS assets.
