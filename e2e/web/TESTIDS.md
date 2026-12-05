# gummi web: test ids

Every region and control a test targets carries `data-testid` (Playwright's
`page.getByTestId`). Ids with `<…>` are filled per item. The page builds them
in `internal/web/assets/*.js`; keep this list in step when adding one.

## Shell

| id | what |
|---|---|
| `boot` | the "Opening the board…" placeholder |
| `app` | the board (hidden while pairing) |
| `topbar` | the header bar |
| `workspace`, `ws-repo`, `ws-head` | repo and head branch in the header |
| `pill-needs` | "N need you" — click opens the next card that needs you (`n`) |
| `pill-running`, `pill-today` | running count, today's spend |
| `conn` | connection pill; `data-state` = `connecting` \| `live` \| `reconnecting` (a dot alone at ≤ 1100px and on a phone, its words in its label) |
| `presence`, `viewer` | who is viewing; one `viewer` per person |
| `btn-palette`, `btn-keys`, `btn-theme` | ⌘K palette, `?` sheet, theme toggle (`data-theme` = current) |
| `rail-toggle` | compact/full rail (`[`), `aria-pressed` = full |
| `toasts`, `toast` | the toast stack and each toast |
| `toast-show`, `toast-cmds`, `toast-copy`, `toast-close` | on a toast that carries commands to run: unfold the commands, the commands themselves, copy them, dismiss it (it stays a minute, and while pointed at or focused) |

## Pairing

`pair`, `pair-form`, `pair-name` (`pair-name-hint` under it), `pair-code`, `pair-submit`, `pair-error`
(wrong code, with "N tries left"), `pair-note`, `pair-new` (print a new code),
`pair-refused` (the form shown again after a request was rejected or lapsed).

A browser paired while another has the board, with a code other than the one
printed at start, waits to be let in: `pending` (the waiting screen),
`pending-text`, `pending-expires` (m:ss left), `pending-error`,
`pending-cancel` (withdraw the request).

On a page at the board: `approvals-slot` (always present, hidden when nobody
waits), `approvals` (the request banner), `approval-<deviceId>` (one request),
and inside it `approval-person`, `approval-device`, `approval-source`,
`approval-via`, `approval-time`, `approval-ua`, `approval-approve`,
`approval-reject`; `approvals-live` (screen-reader line that says a new
request once).

## Rail

| id | what |
|---|---|
| `rail` | the rail landmark |
| `rail-filter` | filter box |
| `rail-kinds`, `rail-kind-<TAG>` | kind chips (`all`, `FD`, `BG`, `RS`, `FF`, `GL`, `AG` for agents) |
| `rail-repo-<name>` | repo chips (`all`, then each repo; `default` for the default repo); hidden unless the board spans more than one repo |
| `rail-row-repo-<ID>` | a card's repo chip; shown only when the board spans repos and the card is not in the default repo |
| `rail-cards` | the scrolling list |
| `rail-group-<status>` | `needs`, `running`, `paused`, `idle`, `todo`, `done` |
| `rail-row-<ID>` | a card row; `data-status`, `aria-current="true"` when open. It shows the card's number (`#12`), never its id |
| `rail-row-type-<ID>` | what kind of card the row is, in a word (Feature, Bug, Research, Goal, Session, Agent) |
| `rail-more-done`, `rail-empty` | "Show all N" closed ("+N" on the compact rail); no cards / no match |
| `rail-filtered` | compact rail only: a filter still applies; opens the full rail |
| `rail-foot`, `rail-new-session`, `rail-new-agent`, `rail-new`, `rail-fleet`, `rail-more` | foot buttons (`rail-new-session` opens a session draft, `rail-new-agent`, behind the button's arrow, the same draft as an agent's, `rail-new` the new-card form) |
| `rail-group-agents` | the agents' own group, above the status groups |
| `rail-more-menu`, `menu-schedules`, `menu-skills`, `menu-doctor`, `menu-push`, `menu-unpair` | the More menu |

## Notifications

`push-dialog`, `push-body`, `push-state` (`data-state` = `on` | `off` |
`denied` | `unsupported` | `insecure` | `unavailable` | `unknown`),
`push-on`, `push-off`, `push-error`.

## Card head

`card-head`, `card-kind` (the type word; `data-kind` = `FD` | `BG` | `RS` | `GL` | `FF` | `AG`),
`card-id` (shows the card's number, `#12`; `data-id` = its id — read the id from there), `card-title`, `card-stages`,
`stage-<stage>` (a past stage jumps to it in the thread), `card-branch`, `card-scratch` (a research card: scratch tree, no branch), `card-home` (an agent: its home's path),
`card-spend`, `card-context` (context-window meter, shown once the running
session reports a limit), `card-error`, `toggle-panel` (`]`), `card-actions` (menu),
`card-actions-menu`, `action-<id>` (menu item), `action-btn-<id>` (pause/resume
shown as a button), `action-dialog`, `action-question` (what it asks, or the
server's question (a 202) — verbatim, line breaks kept; an action that asks a
yes is sent bare first and never pre-confirmed, and its yes is the token the
question came with), `action-input` (the field its `needs` asks for,
prefilled with its default), `action-error` (the board's refusal, in the
dialog), `action-confirm`, `action-cancel`.

## Thread

| id | what |
|---|---|
| `conversation` | the centre landmark |
| `thread` | the scroller |
| `thread-items` | the polite live region holding items |
| `stage-group-<stage>` | a stage segment (`<details>`; `open` when unfolded; the current one has class `cur`) |
| `thread-item` | an item without a more specific id; `data-key`, `data-type` on every item |
| `receipt`, `verify` (`verify-avatar` its avatar), `check-<name>`, `activity` (a run of tool calls, open while it is being added to and folded after; `activity-last` the step its folded line ends on), `thread-decision`, `thread-consult` (a consult question or answer, where it was asked) | item kinds |
| `verify-no-checks` | a verify item's head when gummi had no gummi-checks to run (never "all passed") |
| `thread-loading`, `thread-empty`, `thread-unavailable`, `thread-error` | empty states |
| `thread-live` | the live block's container |
| `live`, `live-streaming`, `live-interrupted`, `live-elsewhere`, `live-error`, `live-consult`, `live-consult-head`, `live-consult-notice`, `live-freeform`, `live-freeform-head`, `live-freeform-earlier` | live block parts |
| `thinking` | the agent's reasoning, folded |

## Decision and composer

| id | what |
|---|---|
| `decision-slot`, `decision` | the pinned decision (`data-kind`, `data-ref`) |
| `decision-question`, `decision-against`, `decision-more` | its parts |
| `decision-option-<optionId>` | a numbered answer (`aria-pressed` = highlighted; on a multi-pick question, picked) |
| `decision-all` | a phone's "More answers": the pinned decision shows its first answer alone until pressed |
| `decision-note` and its kinds `decision-answered`, `decision-moved`, `decision-needs`, `decision-busy`, `decision-newcard`, `decision-error`, `decision-pick` | what happened to the last answer (a 409 said who got there first or that the card moved; a 202 question what it still needs; enter with nothing highlighted) |
| `decision-confirm`, `decision-confirm-question`, `decision-confirm-yes`, `decision-confirm-no` | a confirmation an answer's flow asked for (a 202 `confirm` question), drawn beside the decision (never inside its capped box) and focused when it appears; the question is the server's, verbatim (line breaks kept); yes sends the answer again with the token it came with as `confirm` |
| `nextup-slot`, `nextup` | "X also needs you" chip after an answer (on a phone's document tab, in the docked bar) |
| `dock`, `composer`, `composer-input`, `composer-says`, `composer-send` | composer; `composer-says` is the enter line (the server's reading of the line, or the decision's answer) |
| `composer-model`, `model-picker-btn` | a session's model beside Send (a draft's, or an open session's); absent on a card of the retired kinds |
| `model-picker`, `model-search`, `model-<agent>-<model>`, `model-typed-<agent>`, `model-recent-<agent>-<model>` | the picker: search or type an id; a suggested model (`default` for the agent's own), a typed id, a recent pair |
| `composer-draft`, `draft-repo`, `draft-base`, `draft-budget`, `draft-budget-pop`, `draft-budget-<n>`, `draft-budget-input`, `draft-budget-set`, `draft-budget-error` | a session draft's row above the line: repository, base, budget (`0` is uncapped) |
| `draft-hero`, `draft-starter`, `draft-cancel` | a session draft's empty conversation, its starter lines, and leaving the draft |
| `composer-note` | a line about the last send: handed back mid-turn, or refused |

## Panel

| id | what |
|---|---|
| `panel` | the right landmark |
| `panel-tabs`, `tab-memory`, `tab-stats` | tabs (`aria-selected`) |
| `tab-terminal` | the Terminal tab (a board served with `--terminal`, an open session or a card with a worktree); a phone reaches it from the card's menu, `action-terminal`, and shows the tab only while it is open |
| `terminal`, `terminal-screen`, `terminal-note`, `terminal-again`, `terminal-off` | the shell (`data-state` = `open` \| `closed`), xterm's screen, the note over it (opening, reconnecting, exited), its retry / new-shell button, and the pane on a card with no worktree |
| `terminal-end` | end the shell (a second press confirms) |
| `terminal-keys`, `terminal-key-<id>` | a touch screen's key bar and its keys: `esc`, `tab`, `ctrl`, `alt` (`aria-pressed` while held), `left`, `down`, `up`, `right`, `home`, `end`, `pgup`, `pgdn`, `dash`, `slash`, `pipe`, `tilde` |
| `panel-close` | hide the panel |
| `panel-pane` | the tab body; `data-tab` = open tab |
| `panel-loading`, `panel-unavailable`, `panel-error` | tab states (unavailable = the route answers 501) |
| `panel-draft` | the pane under a new session's draft (no tabs: nothing has documents yet) |
| `resizer` | panel resizer (drag, ←/→, double-click resets) |

Memory: `memory`, `memory-src` (where the files live), `memory-global`,
`memory-plan`, `memory-dead-ends` (a document's title and its rendered
markdown; nothing written yet reads as a placeholder), `memory-none`
(why a card has none — the answer for a card of the retired kinds).

Stats: `stats`, `stats-spent`, `stats-left` (a session's), `stats-passes`,
`stats-rework`, `stats-models` (a session's), `stats-table`, `stats-none`,
`stats-bars` (`-stage`, `-role`, `-model`), `stats-redo`, `stats-clock`
(`-agent`, `-you`, `-idle`, its segments), `stats-hands`, `stats-tools`,
`stats-no-tools` (the backend reports no tool calls), `stats-checks`,
`stats-judgment` (`stats-gates`, `stats-asks`), `stats-envelope`.

## Phone (≤ 760px)

`mobile-card` (a card's screen bar: hidden over the cards), `card-back` (back
to the cards), `card-back-needs` (its count of cards that need you),
`tab-thread` (the card's thread, first in its tab row; `aria-selected` on the
shown one), `mdec-card` (the card the docked decision bar is for, over the
cards), `mobile-decision` (docked decision bar), `mdec-toggle`, `mdec-go` (the
first answer as one button, while the bar is folded),
`mdec-option-<optionId>`, `mdec-note`, `mdec-confirm`, `mdec-confirm-question`,
`mdec-confirm-yes`, `mdec-confirm-no` (the bar's own copy of the confirmation).

## Overlays and views

| id | what |
|---|---|
| `scrim` | any overlay's backdrop |
| `palette`, `palette-input`, `palette-results`, `palette-row-<ID>`, `palette-view-<name>` (a view, or `newsession`, `push`) | ⌘K |
| `keys-help` | the `?` sheet |
| `menu` | a popup menu opened with `openMenu` (its `testid` option overrides `menu`, e.g. `rail-more-menu`, `card-actions-menu`) |
| `modal`, `modal-close` | a dialog opened with `openModal` (its `testid` option overrides `modal`) |
| `view-<name>`, `view-<name>-body` | a registered view (`newcard`, `fleet`, `schedules`, `doctor`) |
| `not-available` | body of a view nobody registered yet |
| `unpair-dialog`, `unpair-confirm` | unpairing |

## First-run setup (`views/firstrun.js`)
`view-firstrun` (the view, opened on the start that seeded config.yaml),
`firstrun-step` (`n/m`), `firstrun-agent-<name>` (one agent, its radio,
status and hint), `firstrun-model` (the model select),
`firstrun-skip`, `firstrun-back`, `firstrun-continue`, `firstrun-save`,
`firstrun-error`.

## Schedules (`views/schedules.js`)
`schedules-list`, `schedules-count`, `schedules-new`, `schedules-empty`,
`schedules-notice`; form `schedule-form` (create and edit — the same one),
`schedule-form-name`, `schedule-form-kind-mint`/`-heartbeat`,
`schedule-form-kind-fixed` (an edit's read-only kind),
`schedule-form-target`, `schedule-form-repo`, `schedule-form-pair` (the
agent and model: opens the composer's `model-picker`, its first row
`model-blank` the workspace's default; `data-backend`/`data-model` the pick),
`schedule-form-envelope`, `schedule-form-every`,
`schedule-form-cron`, `schedule-form-tz`, `schedule-form-prompt`,
`schedule-form-preview` (`-cron`, `-fires`, `-error` and
`schedule-form-envelope-hint` inside it), `schedule-form-error`,
`schedule-form-error-detail`, `schedule-form-cancel`, `schedule-form-submit`.
One row: `schedule-<id>` (`data-enabled`), `schedule-<id>-state`,
`schedule-<id>-next`, `schedule-<id>-status`, `schedule-<id>-orphan`,
`schedule-<id>-toggle`, `schedule-<id>-edit`, `schedule-<id>-run`,
`schedule-<id>-rm`,
`schedule-<id>-confirm` (`-yes`/`-no` via the shared strip),
`schedule-<id>-result`.

## Skills (`views/skills.js`)
`skills-config`, `skills-spend`, `skills-next`, `skills-running`,
`skills-published`, `skills-run`, `skills-run-confirm` (`-yes`/`-no` via the
shared strip), `skills-notice`, `skills-error`, `skills-count`,
`skills-empty`, `skills-table`. The curator's settings: `skills-configure`,
`skills-form`, `skills-form-pair` (the agent and model, through the
composer's `model-picker`; `data-backend`/`data-model` the pick),
`skills-form-schedule`, `skills-form-budget`, `skills-form-monthly`,
`skills-form-error`, `skills-form-save`, `skills-form-cancel`,
`skills-form-off`, `skills-off-confirm`. One skill: `skill-<name>` (`data-owner`),
`skill-<name>-owner`, `skill-<name>-standing`, `skill-<name>-pin` /
`skill-<name>-unpin` (curator skills only). Runs: `curator-runs`,
`curator-runs-empty`, one run `curator-run-<id>` (`data-outcome`),
`curator-run-<id>-digest`, `curator-run-<id>-revert` (runs that changed the
pack), `curator-run-<id>-confirm`.

## Tool views
Shared by the views below: `view-error` (a refusal, as the server said it),
`<prefix>-confirm`, `<prefix>-confirm-yes`, `<prefix>-confirm-no` (an inline
confirm strip).
Doctor (`doctor`): `doctor-ready` (`data-ready`), `doctor-rerun`,
`doctor-deep`, `doctor-deep-confirm` (+ `-yes`/`-no`), `doctor-checks`,
`doctor-check-<name>` (`data-status` = `ok` | `warn` | `fail` | `unknown`),
`doctor-loading`.
Fleet stats (`fleet`): `fleet`, `fleet-window` (the window switch),
`fleet-window-24h` / `-7d` / `-30d` / `-all`
(`aria-pressed`), `fleet-span`, `fleet-headline`, `fleet-spent`, `fleet-tokens`, `fleet-busiest`,
`fleet-estimated`, `fleet-alltime`, `fleet-rework`, `fleet-lanes`,
`fleet-clock`, `fleet-clock-agent` / `-you` / `-idle`, `fleet-by-stage`,
`fleet-stage-bars`, `fleet-by-model`, `fleet-model-bars`, `fleet-timeline`,
`fleet-timeline-scroll`, `fleet-legend`, `fleet-lane-<ID>` (marks inside:
`.blk.st-<stage>` a session, `.open` still running; `.wait` / `.wait.open`
on you; `.gate`; `.land`), `fleet-lane-curator` (the skill curator's
lane, above the cards'; `.blk.cur` a run), `fleet-curator-spent`,
`fleet-tip`, `fleet-empty`, `fleet-error`.
New card (`view-newcard`): `newcard-loading`, `newcard-form`,
`newcard-about`, `newcard-title`, `newcard-desc`,
`newcard-agent`, `newcard-model`, `newcard-envelope`, `newcard-repo`, `newcard-base`
(`newcard-base-hint` under it),
`newcard-error` (a refusal no field owns), `newcard-error-<field>` (beside
its field: `title`, `desc`, `envelope`, `repo`,
`base`), `newcard-create`, `newcard-cancel`.
