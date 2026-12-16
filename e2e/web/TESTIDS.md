# gummi web: test ids

Every region and control a test targets carries `data-testid` (Playwright's
`page.getByTestId`). Ids with `<…>` are filled per item. The page builds them
in `internal/web/assets/*.js`; keep this list in step when adding one.

## Shell

| id | what |
|---|---|
| `boot` | the "Opening the workspace…" placeholder |
| `app` | the workspace (hidden while pairing) |
| `topbar` | the header bar (no cost is shown in it) |
| `workspace`, `ws-name`, `ws-repo` | the workspace's name in the header; it opens the More menu (`rail-more`) |
| `pill-needs` | "N needs you", shown above zero — click opens the next session that needs you (`n`) |
| `pill-running` | "N running", shown above zero |
| `conn` | connection pill, hidden while live; `data-state` = `connecting` \| `live` \| `reconnecting` |
| `presence`, `viewer` | who is viewing; one `viewer` per person |
| `btn-palette`, `btn-theme` | the wide ⌘K box, theme toggle (`data-theme` = current) |
| `rail-toggle` | strip/full rail (`[`), `aria-pressed` = full |
| `toasts`, `toast` | the toast stack and each toast |
| `toast-show`, `toast-cmds`, `toast-copy`, `toast-action`, `toast-close` | on a sticky toast: unfold/copy commands, run a one-tap action (e.g. iOS PWA Save), or dismiss it (stays a minute, and while pointed at or focused) |
| `lightbox`, `lightbox-download`, `lightbox-close` | fullscreen image lightbox overlay, its in-place download button, and its close button |

## Pairing

`pair`, `pair-form`, `pair-name` (`pair-name-hint` under it), `pair-code`, `pair-submit`, `pair-error`
(wrong code, with "N tries left"), `pair-note`, `pair-new` (print a new code),
`pair-refused` (the form shown again after a request was rejected or lapsed).

A browser paired while another has the workspace, with a code other than the one
printed at start, waits to be let in: `pending` (the waiting screen),
`pending-text`, `pending-expires` (m:ss left), `pending-error`,
`pending-cancel` (withdraw the request).

On a page at the workspace: `approvals-slot` (always present, hidden when nobody
waits), `approvals` (the request banner), `approval-<deviceId>` (one request),
and inside it `approval-person`, `approval-device`, `approval-source`,
`approval-via`, `approval-time`, `approval-ua`, `approval-approve`,
`approval-reject`; `approvals-live` (screen-reader line that says a new
request once).

## Rail

| id | what |
|---|---|
| `rail` | the rail landmark |
| `rail-new-session` | "New session (N)": opens a session draft |
| `rail-filters`, `rail-filter-menu` | the filter button and its menu: `rail-find` (reveals `rail-filter`, the find box), `rail-kind-<TAG>` (retired kinds only, when any are on the rail), `rail-status-<status>`, `rail-clear` |
| `rail-tokens`, `rail-token-<t>-<v>`, `rail-tokens-clear` | the filters in force |
| `rail-sessions` | the scrolling list |
| `rail-group-<status>` | `needs`, `running`, `idle` (headed Open: idle, watching and paused), `done`, `retired` |
| `rail-row-<ID>` | a session row; `data-status`, `aria-current="true"` when open |
| `rail-row-word-<ID>` | the row's one live line (a question, what it is doing, the last reply's first line, a schedule's cadence; `via <agent> · …` on a session an agent started that needs you) |
| `rail-fold-<ID>`, `rail-kids-<ID>` | on an agent: the chevron, and the sessions it started, nested under it |
| `rail-child-<ID>` | the nested copy of a started session that is also in Needs you |
| `rail-more-done`, `rail-more-retired` | "Show N more" / "Show fewer" |
| `rail-empty`, `rail-empty-clear` | no sessions / no match |
| `rail-strip`, `strip-new`, `strip-row-<ID>`, `strip-expand` | the collapsed rail: initials tiles (no tiles for started sessions), tooltip on each |
| `rail-foot`, `rail-fleet`, `rail-week` | the footer link to the Spend page and the week's figure |
| `rail-resizer` | the rail's drag edge: drag, arrow keys and a double click reset the rail's width |
| `quick-<ID>-<n>`, `quick-<ID>-more` | a phone's needs-you card: answer from the list |
| `rail-more-menu`, `menu-schedules`, `menu-skills`, `menu-memory`, `menu-spend`, `menu-doctor`, `menu-settings`, `menu-push`, `menu-theme`, `menu-unpair` | the More menu |

## Notifications

`push-dialog`, `push-body`, `push-state` (`data-state` = `on` | `off` |
`denied` | `unsupported` | `insecure` | `unavailable` | `unknown`),
`push-on`, `push-off`, `push-error`.

## Session head

`session-head`, `session-title`, `session-status` (the chip; `session-closed`
on a closed session, `session-retired` on a row of a retired kind),
`session-id` (the number, `#12`; `data-id` = its id), `session-model-name`,
`session-started`, `session-parent` / `session-parent-link` ("started by
<agent>"), `session-started-sessions` / `session-children-link` (on an agent;
`session-children` is the list, `child-<ID>` each entry),
`session-spend` (the budget ring and figure), `budget-pop` (`budget-left`,
`budget-last`, `budget-tokens`, `budget-raise`, `budget-all`),
`session-terminal` (where the server allows one), `session-error`,
`session-actions` (menu), `session-actions-menu`, `action-<id>` (menu item),
`action-btn-resume`, `action-dialog`, `action-question`, `action-input`,
`action-error`, `action-confirm`, `action-cancel`.

## Thread

| id | what |
|---|---|
| `conversation` | the centre landmark |
| `thread` | the scroller |
| `thread-items` | the polite live region holding items |
| `agent-head` | the marker, "Agent", model and time over an agent's turn |
| `reply-foot`, `reply-copy`, `reply-rewind`, `turn-rewind` | what is under a reply or a person's line |
| `thread-relay`, `thread-relay-open` | the one line an agent gets about a session it started, and the way to it |
| `thread-none`, `thread-new-session`, `thread-gone` | nothing open; the open session was deleted |
| `thread-item` | an item without a more specific id (a `note`: one plain line of a retired row's history); `data-key`, `data-type` on every item |
| `reply`, `bubble`, `activity` (a run of tool calls, open while it is being added to and folded after; `activity-last` the step its folded line ends on) | item kinds |
| `thread-loading`, `thread-empty`, `thread-unavailable`, `thread-error` | empty states |
| `thread-live` | the live block's container |
| `live`, `live-streaming`, `live-interrupted`, `live-freeform`, `live-freeform-head`, `live-freeform-earlier` | live block parts |
| `thinking` | the agent's reasoning, folded |

## Decision and composer

| id | what |
|---|---|
| `decision-slot`, `decision` | the question card at the end of the thread, docked above the composer on a phone (`data-kind`, `data-ref`) |
| `decision-question`, `decision-context`, `decision-against` ("asked 2m ago"), `decision-more` | its parts |
| `decision-option-<optionId>` | a numbered answer (`aria-pressed` = highlighted; on a multi-pick question, picked) |
| `decision-all` | a phone's "More answers": the pinned decision shows its first answer alone until pressed |
| `decision-note` and its kinds `decision-answered`, `decision-moved`, `decision-needs`, `decision-busy`, `decision-newsession`, `decision-error`, `decision-pick` | what happened to the last answer (a 409 said who got there first or that the session moved; a 202 question what it still needs; enter with nothing highlighted) |
| `decision-confirm`, `decision-confirm-question`, `decision-confirm-yes`, `decision-confirm-no` | a confirmation an answer's flow asked for (a 202 `confirm` question), drawn beside the decision (never inside its capped box) and focused when it appears; the question is the server's, verbatim (line breaks kept); yes sends the answer again with the token it came with as `confirm` |
| `nextup-slot`, `nextup` | "X also needs you" chip after an answer (on a phone's document tab, in the docked bar) |
| `dock`, `composer`, `composer-input`, `composer-attach`, `composer-chips`, `composer-file`, `composer-complete`, `composer-hints`, `composer-says`, `composer-send` | composer; `composer-says` is the enter line, for screen readers; `composer-send` becomes stop while a turn runs and the line is empty |
| `queued`, `queued-edit`, `queued-cancel` | a message queued while a turn is running |
| `composer-model`, `model-picker-btn` | a session's model beside Send (a draft's, or an open session's); absent on a session of the retired kinds |
| `model-picker`, `model-search`, `model-<agent>-<model>`, `model-typed-<agent>`, `model-recent-<agent>-<model>` | the picker: search or type an id; a suggested model (`default` for the agent's own), a typed id, a recent pair |
| `composer-draft`, `draft-budget`, `draft-budget-pop`, `draft-budget-<n>`, `draft-budget-input`, `draft-budget-set`, `draft-budget-error` | a session draft's row above the line: its budget (`0` is uncapped) |
| `draft-hero`, `draft-starter`, `draft-cancel`, `draft-back` | a session draft's empty conversation, its starter lines, leaving the draft, and the phone back button |
| `composer-note` | a line about the last send: handed back mid-turn, or refused |

## Terminal beside the thread

`panel` (the right landmark, there only while the terminal is open),
`surface-head`, `surface-title`, `panel-close`, `resizer`,
`terminal`, `terminal-screen`, `terminal-note`, `terminal-again`,
`terminal-off`, `terminal-end`, `terminal-keys`, `terminal-key-<id>`
(`esc`, `tab`, `ctrl`, `alt`, `left`, `down`, `up`, `right`, `home`, `end`,
`pgup`, `pgdn`, `dash`, `slash`, `pipe`, `tilde`), `panel-pane`,
`panel-loading`, `panel-unavailable`, `panel-error`.

## Channels (`channels.js`)

`channel-side-threads`, `channel-side-info`, `channel-side-thread` — the
channel view's right sidebar — and `side-resizer`, its drag edge: drag, arrow
keys and a double click reset the sidebar's width.

## Spend page (`spend.js`)

`spend`, `spend-range-<today|week|month|all>`, `spend-kpi-period`,
`spend-kpi-today`, `spend-kpi-running`, `spend-kpi-each`, `spend-byday`,
`spend-days`, `spend-bymodel`, `spend-bysession`, `spend-row-<ID>`,
`spend-raise-<ID>`, `spend-alert-<ID>` (phone), `spend-more`,
`spend-loading`, `spend-error`.

## Global memory (`views/memory.js`)

`view-memory`, `memory`, `memory-src`, `memory-global`.

## Phone (≤ 760px)

`tabbar`, `tabbar-sessions` / `-schedules` / `-spend` / `-skills` / `-more`,
`tabbar-needs` (its badge), `mobile-search`, `mobile-new` (the floating
button), `mobile-session` (a session's screen head), `session-back`,
`draft-back`, `viewpage` (a workspace view opened as its own page),
`mobile-decision` (`mdec-toggle`, `mdec-go`, `mdec-send`).

## Overlays and views

| id | what |
|---|---|
| `scrim` | any overlay's backdrop |
| `palette`, `palette-input`, `palette-results`, `palette-row-<ID>`, `palette-view-<name>` (a view such as `schedules`; or `draft`, a new session in the conversation column; or `push`) | ⌘K |
| `keys-help` | the `?` sheet |
| `menu` | a popup menu opened with `openMenu` (its `testid` option overrides `menu`, e.g. `rail-more-menu`, `session-actions-menu`) |
| `modal`, `modal-close` | a dialog opened with `openModal` (its `testid` option overrides `modal`) |
| `view-<name>`, `view-<name>-body` | a registered view (`memory`, `schedules`, `skills`, `doctor`, `settings`) |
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
`schedule-form-target`, `schedule-form-pair` (the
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
`skills-form-review-gap`, `skills-form-error`, `skills-form-save`, `skills-form-cancel`,
`skills-form-off`, `skills-off-confirm`. Staged changes: `staged`, `staged-count`, `staged-empty`. One skill: `skill-<name>` (`data-owner`),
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
Settings (`settings`): `settings-name`, `settings-save`, `settings-pair`
(default agent and model via the shared `model-picker`), `settings-agent-save`,
`settings-restart`, `settings-restarting`, and field help tooltips
`settings-name-tip`, `settings-agent-tip`, `settings-restart-tip`.

## Edit diffs and the todo panel

| id | what |
|---|---|
| `tool-diff` | one file's compact diff inside an edit / write / patch step of a turn's activity (its lines carry classes `tdiff-add` / `tdiff-del` / `tdiff-ctx`) |
| `tool-diff-more` | "Show N more lines" / "Show fewer lines" on a diff longer than 40 lines |
| `todo-slot` | the (usually empty) slot above the composer |
| `todo-panel` | the agent's todo list, present only while it is not all done (or the session is busy) |
| `todo-toggle`, `todo-title` | the head that folds the list ("Todo 3/7"); a phone starts folded |
| `todo-now` | folded head's "· ▸ <step>": the in-progress item, else the next pending one |
| `todo-list`, `todo-item` | the list and each entry; `data-status` = `pending` \| `active` \| `done` |
