// rail.js — the session rail: the workspace's rows grouped by status (in the
// server's order within a group), a filter box and one menu for the rest
// (kind, status, what a row shows), a compact form below 1280px or on `[`, and the foot that opens
// the workspace's other surfaces (new session, the new-session form, fleet stats, More).

import { $, h, icon, clear, kindTag, typeName, needsWord, STAGES, cr, isMobile, storage, ref } from './dom.js?v=__ASSET_V__'
import { on, set, state, rows } from './store.js?v=__ASSET_V__'
import { openView, openMenu, retickMenu } from './views.js?v=__ASSET_V__'
import { openPush } from './push.js?v=__ASSET_V__'

const GROUPS = [
  ['needs', 'Needs you'],
  ['running', 'Running'],
  ['watching', 'Watching'],
  ['paused', 'Paused'],
  ['idle', 'Open'],
  ['todo', 'Backlog'],
  ['done', 'Done']
]
const DONE_SHOWN = 3
const KINDS = { FD: 'Feature', BG: 'Bug', RS: 'Research', GL: 'Goal', FF: 'Session' }
// SHOWS is what a row's second line may add to its status word
const SHOWS = [['stage', 'Stage'], ['spend', 'Spend']]
// NEAR is how much of its budget a session has spent before the row says so
const NEAR = 0.8

let selectSession = () => {}

export function initRail ({ select, unpair, newSession }) {
  selectSession = select
  $('#filter-icon').replaceWith(icon('search'))
  $('#filter-menu').append(icon('filter'))
  $('#filter-menu').addEventListener('click', openFilters)
  $('#filter').addEventListener('input', (e) => set({ filter: e.target.value.toLowerCase().trim() }))
  $('#filter').addEventListener('keydown', (e) => {
    if (e.key === 'Escape') { e.target.value = ''; set({ filter: '' }); e.target.blur() }
    if (e.key === 'Enter') { const first = visibleIds()[0]; if (first) selectSession(first) }
  })
  const sessions = $('#sessions')
  sessions.addEventListener('click', (e) => {
    if (e.target.closest('.more-done')) { set({ doneAll: !state.doneAll }); return }
    if (e.target.closest('.clear-filters')) { clearFilters(); return }
    const r = e.target.closest('.row')
    if (r) { hideHover(); selectSession(r.dataset.id) }
  })
  // a row's facts wait behind a pause of the pointer on it; a touch
  // screen has no hover, and its session screen shows them instead
  sessions.addEventListener('pointerover', (e) => { if (e.pointerType === 'mouse') armHover(e.target.closest('.row')) })
  sessions.addEventListener('pointerleave', hideHover)
  sessions.addEventListener('scroll', hideHover, { passive: true })
  // nor does it stand over what a key just opened (the palette, a dialog)
  document.addEventListener('keydown', hideHover)
  $('#filter-tokens').addEventListener('click', (e) => {
    const b = e.target.closest('button')
    if (!b) return
    if (b.dataset.clear) clearFilters()
    else untoken(b.dataset.t, b.dataset.v)
    $('#filter').focus()
  })
  renderFoot(unpair, newSession)
  on(['workspace', 'sel', 'filter', 'kinds', 'statuses', 'doneAll', 'railShow'], renderRail)
  on(['workspace'], retickMenu)
  on(['railManual'], applyRail)
  window.addEventListener('resize', applyRail)
  applyRail()
}

export function toggleRail () {
  if (isMobile()) return
  const compact = document.getElementById('app').classList.contains('rail-compact')
  set({ railManual: !compact })
  storage.set('railManual', !compact)
}

function applyRail () {
  const compact = isMobile() ? false : (state.railManual ?? window.innerWidth < 1280)
  const app = document.getElementById('app')
  hideHover()
  app.classList.toggle('rail-compact', compact)
  const t = $('#rail-toggle')
  t.classList.toggle('on', !compact)
  t.setAttribute('aria-pressed', String(!compact))
}

// quality is the one thing a row's dot says: what the session is waiting on,
// never which stage it is in.
function quality (r) {
  if (r.status === 'needs') {
    if (r.needs?.color === 'err') return 'failed'
    return r.needs?.color === 'ok' && r.stage === 'verify' ? 'ready' : 'needs'
  }
  if (r.status === 'idle' && r.word === 'ready to land') return 'ready'
  if (r.status === 'idle') return r.stage === 'open' || r.kind === 'freeform' ? 'session' : 'idle'
  return r.status
}

// word is the row's status in words, the second line's lead.
function word (r) {
  if (r.status === 'needs') return needsWord(r.needs, r.stage)
  if (r.status === 'running') return r.running?.pausing ? 'pausing' : (r.running?.verb || 'working')
  if (r.status === 'watching') return 'watching'
  if (r.status === 'paused') return 'paused'
  // an idle session says what it holds (the server's word) rather than its
  // type a second time
  if (r.word) return r.word
  if (r.status === 'done') return 'closed'
  return (r.stage === 'open' || r.kind === 'freeform') ? '' : 'idle'
}

// isAgent is a session that orchestrates sessions of its own: one the person
// let start them, or one that has. It heads its own group on the rail.
const isAgent = (r) => !r.dispatchedBy && (r.mayStartSessions || r.dispatched > 0)

function matches (r) {
  if (state.kinds.length && !state.kinds.includes(kindTag(r))) return false
  if (state.statuses.length && !state.statuses.includes(r.status)) return false
  if (!state.filter) return true
  const group = GROUPS.find(g => g[0] === r.status)?.[1] || ''
  return `${r.id} ${ref(r.id)} ${typeName(r)} ${r.title} ${r.stage} ${word(r)} ${group} ${KINDS[kindTag(r)] || ''}`.toLowerCase().includes(state.filter)
}

// visibleIds is the rail's rows in on-screen order: what j and k walk.
export function visibleIds () {
  return [...document.querySelectorAll('#sessions .row')].map(r => r.dataset.id)
}

function clearFilters () {
  $('#filter').value = ''
  set({ filter: '', kinds: [], statuses: [] })
}

function untoken (t, v) {
  if (t === 'kind') set({ kinds: state.kinds.filter(k => k !== v) })
  if (t === 'status') set({ statuses: state.statuses.filter(k => k !== v) })
}

const flip = (list, v) => list.includes(v) ? list.filter(x => x !== v) : [...list, v]

// openFilters drops the one menu that holds what the chips used to: how
// which kinds and statuses show (each
// with how many sessions it has), and what a row's second line adds.
function openFilters () {
  const all = rows()
  // read when drawn and again while the menu stays open (retickMenu)
  const n = (fn) => () => rows().filter(fn).length
  const items = [
    ...(all.length ? [{ head: 'Kind' }] : []),
    ...[...new Set(all.map(kindTag))].map(k => ({
      label: KINDS[k] || k, count: n(r => kindTag(r) === k), testid: `rail-kind-${k}`, checked: () => state.kinds.includes(k), onClick: () => set({ kinds: flip(state.kinds, k) })
    })),
    ...(all.length ? [{ head: 'Status' }] : []),
    ...GROUPS.filter(([k]) => all.some(r => r.status === k)).map(([k, label]) => ({
      label, count: n(r => r.status === k), testid: `rail-status-${k}`, checked: () => state.statuses.includes(k), onClick: () => set({ statuses: flip(state.statuses, k) })
    }))
  ]
  items.push({ head: 'A row shows' }, ...SHOWS.map(([k, label]) => ({
    label, testid: `rail-show-${k}`, checked: () => state.railShow.includes(k), onClick: () => { const next = flip(state.railShow, k); set({ railShow: next }); storage.set('railShow', next) }
  })))
  items.push('sep', { label: 'Clear filters', testid: 'rail-clear', onClick: clearFilters })
  openMenu($('#filter-menu'), items, { testid: 'rail-filter-menu' })
}

const filtersOn = () => state.kinds.length + state.statuses.length

// renderTokens names every filter that applies under the box, each with
// its own way off — a filter is never on without saying so.
function renderTokens () {
  const box = $('#filter-tokens')
  clear(box)
  const tok = (t, v, label) => h('span', { class: 'tok', testid: `rail-token-${t}-${v || 'default'}` }, label,
    h('button', { type: 'button', data: { t, v }, 'aria-label': `Remove the filter ${label}`, title: 'Remove this filter' }, '×'))
  const toks = [
    ...state.kinds.map(k => tok('kind', k, (KINDS[k] || k).toLowerCase())),
    ...state.statuses.map(k => tok('status', k, (GROUPS.find(g => g[0] === k)?.[1] || k).toLowerCase())),
  ].filter(Boolean)
  if (toks.length > 1) toks.push(h('button', { class: 'tok clear', type: 'button', data: { clear: '1' }, testid: 'rail-tokens-clear' }, 'clear'))
  box.append(...toks)
  box.hidden = !toks.length
  const n = filtersOn()
  const btn = $('#filter-menu')
  btn.classList.toggle('on', n > 0)
  btn.querySelector('.n')?.remove()
  if (n) btn.append(h('span', { class: 'n', 'aria-hidden': 'true' }, String(n)))
  btn.setAttribute('aria-label', n ? `Group, filter and row display — ${n} filter${n === 1 ? '' : 's'} on` : 'Group, filter and row display')
}

function renderRail () {
  const all = rows()
  renderTokens()
  const vis = all.filter(r => matches(r))
  const box = $('#sessions')
  const top = box.scrollTop
  // the rows are drawn anew on every change, the one a keyboard just
  // activated included: focus goes back to that row (or the fold button),
  // not to <body> and the top of the page
  const a = document.activeElement
  const had = box.contains(a) ? (a.classList.contains('more-done') ? { more: true } : { id: a.dataset?.id }) : null
  const hovered = hoverFor?.dataset.id
  clear(box)
  if (!state.workspace) {
    box.append(h('div', { class: 'empty' }, h('span', { class: 'spinner' })))
    return
  }
  // the compact rail has no room for the filter box and its menu: a filter
  // still applying says so at its top, and opens the full rail to change it
  const filtered = [state.filter && `“${state.filter}”`, ...state.kinds, ...state.statuses].filter(Boolean)
  if (filtered.length) {
    box.append(h('button', {
      class: 'rail-filtered', type: 'button', testid: 'rail-filtered',
      title: `Filtered: ${filtered.join(' · ')} — show the filters`,
      'aria-label': `Sessions filtered by ${filtered.join(', ')}. Show the filters`,
      onclick: () => { set({ railManual: false }); storage.set('railManual', false) }
    }, icon('search'), h('span', null, state.kinds[0] || '…')))
  }
  // agents first, in a group of their own whatever their status: the
  // status groups reorder with every turn, and an agent is there for months.
  // A closed one goes to Done with every other closed session.
  const agents = vis.filter(r => isAgent(r) && r.status !== 'done')
  // an open session an agent dispatched stands directly under that agent
  // when the agent is in this group; otherwise it keeps its own place
  // and its "from <agent>" badge
  const nestedUnder = new Map()
  for (const r of vis) {
    if (r.dispatchedBy && r.status !== 'done' && agents.some(a => a.id === r.dispatchedBy && a.status !== 'done')) nestedUnder.set(r.id, r.dispatchedBy)
  }
  const notNested = (r) => !nestedUnder.has(r.id)
  if (agents.length) {
    box.append(h('section', { class: 'group agents', testid: 'rail-group-agents', 'aria-label': 'Agents' },
      h('h3', null, 'Agents', h('span', null, String(agents.length))),
      agents.flatMap(r => [rowEl(r), ...vis.filter(c => nestedUnder.get(c.id) === r.id).map(c => rowEl(c, true))])))
  }
  for (const [k, label] of GROUPS) {
    let list = vis.filter(r => r.status === k && !(isAgent(r) && k !== 'done') && notNested(r))
    if (!list.length) continue
    const total = list.length
    const fold = k === 'done' && !state.doneAll && !state.filter && total > DONE_SHOWN
    if (fold) {
      // a folded session that is open (from the palette, a link) still shows,
      // highlighted, under the ones the fold keeps: j and k walk on from it
      const open = list.slice(DONE_SHOWN).find(r => r.id === state.sel)
      list = list.slice(0, DONE_SHOWN)
      if (open) list.push(open)
    }
    const more = state.doneAll ? 'Show fewer' : `Show all ${total}`
    box.append(h('section', { class: ['group', k], testid: `rail-group-${k}`, 'aria-label': label },
      h('h3', null, label, h('span', null, String(total))),
      list.map(r => rowEl(r)),
      k === 'done' && total > DONE_SHOWN && !state.filter
        ? h('button', { class: 'more-done', testid: 'rail-more-done', type: 'button', 'aria-label': more, title: more },
          h('span', { class: 'lbl' }, more), h('span', { class: 'cmp', 'aria-hidden': 'true' }, state.doneAll ? '−' : `+${total - DONE_SHOWN}`))
        : null))
  }
  if (!box.querySelector('.row')) {
    box.append(h('div', { class: 'empty', testid: 'rail-empty' }, all.length
      ? h('span', null, 'No sessions match.', h('br'), h('button', { class: 'link clear-filters', type: 'button', testid: 'rail-empty-clear' }, 'Clear filters'))
      : h('span', null, h('b', null, 'No sessions yet'), h('br'), 'Start a session: say what you want done, and an agent works on it in this workspace.')))
  }
  // a workspace that changed under a resting pointer keeps that row's session up
  const still = hovered && box.querySelector(`.row[data-id="${CSS.escape(hovered)}"]`)
  if (still) hoverFor = still
  else hideHover()
  box.scrollTop = top
  box.querySelector('.row.sel')?.scrollIntoView?.({ block: 'nearest' })
  if (had) {
    const back = had.more ? box.querySelector('.more-done') : had.id && box.querySelector(`.row[data-id="${CSS.escape(had.id)}"]`)
    back?.focus({ preventScroll: true })
  }
}

// near says a session has spent most of its budget: the one time a row
// names the budget at all.
const near = (r) => !!r.envelope && r.spend / r.envelope >= NEAR

function rowEl (r, nested = false) {
  const sel = r.id === state.sel
  const q = quality(r)
  const w = word(r)
  const show = state.railShow
  // a session between its stages (or with its stage asked for) names it: the
  // word of a session that needs you or is running already does
  const staged = STAGES.includes(r.stage) && r.stage !== 'todo' && r.stage !== 'done' && (show.includes('stage') || !w)
  const sep = () => h('i', { 'aria-hidden': 'true' }, '·')
  const bits = [
    typeName(r) ? h('span', { class: 'type', testid: `rail-row-type-${r.id}` }, typeName(r)) : null,
    w ? h('span', { class: ['word', `q-${q}`, r.status === 'running' && 'shimmer'], testid: `rail-row-word-${r.id}` }, w) : null,
    staged ? h('span', { class: 'stage' }, r.stage) : null,
    r.severity && r.status === 'todo' ? h('span', null, r.severity) : null,
    r.objective ? h('span', { class: ['badge obj', `obj-${r.objective}`], title: `objective ${r.objective}`, testid: `rail-row-objective-${r.id}` }, `◆ ${r.objective}`) : null,
    r.waits?.length ? h('span', { class: 'waits' }, `waits on ${r.waits.map(ref).join(', ')}`) : null,
    r.dispatchedBy && !nested ? h('span', { class: 'dispatched', title: `Dispatched by ${r.dispatchedByTitle || r.dispatchedBy}`, testid: `rail-row-dispatched-by-${r.id}` }, `from ${r.dispatchedByTitle || r.dispatchedBy}`) : null,
    r.dispatched ? h('span', { class: 'dispatched', title: 'Sessions this agent dispatched that are still open', testid: `rail-row-dispatched-${r.id}` }, `${r.dispatched} dispatched`) : null,
    r.elsewhere ? h('span', { class: 'else', title: 'Another gummi is driving this session' }, 'elsewhere') : null
  ].filter(Boolean)
  // the same figure as the session's head. The budget joins it only once
  // the session is near it; a session that spent nothing says nothing
  const money = near(r)
    ? h('span', { class: 'spend near', testid: `rail-row-spend-${r.id}` }, `${cr(r.spend)} of ${cr(r.envelope)}`)
    : show.includes('spend') && r.spend ? h('span', { class: 'spend', testid: `rail-row-spend-${r.id}` }, cr(r.spend)) : null
  return h('button', {
    class: ['row', sel && 'sel', r.status === 'needs' && 'needs', nested && 'nested'],
    data: { id: r.id, status: r.status, q },
    testid: `rail-row-${r.id}`,
    // a collapsed rail draws the dot alone: the row still names itself
    title: [r.title, w].filter(Boolean).join(' — '),
    'aria-current': sel ? 'true' : null,
    type: 'button'
  },
  h('span', { class: ['dot', `q-${q}`, isAgent(r) && 'home'], 'aria-hidden': 'true' }, q === 'done' ? '✔' : ''),
  h('span', { class: 't' }, r.title),
  h('span', { class: 'meta' }, h('span', { class: 'l' }, bits.flatMap((b, i) => i ? [sep(), b] : [b])), money))
}

// ---- the hover preview: what the row no longer spells out ----
let hoverT = 0
let hoverFor = null

function armHover (el) {
  if (el === hoverFor) return
  hideHover()
  if (!el) return
  hoverFor = el
  // by id: the workspace may redraw the row before the pause is over
  hoverT = setTimeout(() => showHover(el.dataset.id), 500)
}

function hideHover () {
  clearTimeout(hoverT)
  hoverFor = null
  document.getElementById('rowhover')?.remove()
}

function showHover (id) {
  const r = rows().find(x => x.id === id)
  const el = hoverFor
  if (!r || !el || el.dataset.id !== id || !document.contains(el)) return
  const pct = r.envelope ? Math.min(100, (r.spend / r.envelope) * 100) : 0
  const fact = (k, v) => v ? [h('dt', null, k), h('dd', null, v)] : []
  // told to the eye only: a screen reader has the row and, opened, the session's head
  const hover = h('div', { class: 'rowhover', id: 'rowhover', testid: 'rail-row-hover', 'aria-hidden': 'true' },
    h('b', null, r.title),
    h('dl', null,
      fact('Session', `${typeName(r) || KINDS[kindTag(r)] || r.kind || ''} ${ref(r.id)}`),
      fact('Status', [word(r), STAGES.includes(r.stage) ? r.stage : ''].filter(Boolean).join(' · ')),
      fact('Asks', r.needs?.question),
      fact('Doing', r.running?.why),
      fact('Waits on', r.waits?.map(ref).join(', ')),
      fact('Budget', `${cr(r.spend)} of ${r.envelope ? cr(r.envelope) : 'no cap'}`)),
    r.envelope ? h('span', { class: ['bar', near(r) && 'near'] }, h('i', { style: { '--pct': pct + '%' } })) : null)
  document.body.append(hover)
  const b = el.getBoundingClientRect()
  hover.style.setProperty('left', (b.right + 8) + 'px')
  hover.style.setProperty('top', Math.max(8, Math.min(b.top, window.innerHeight - hover.offsetHeight - 8)) + 'px')
}

function renderFoot (unpair, newSession) {
  const foot = $('#rail-foot')
  const item = (name, label, ic) => ({ label, icon: ic, testid: `menu-${name}`, onClick: () => openView(name) })
  const more = h('button', { class: 'iconbtn', testid: 'rail-more', title: 'More', 'aria-label': 'More', 'aria-haspopup': 'menu', 'aria-expanded': 'false', type: 'button' }, icon('more'))
  more.addEventListener('click', () => {
    const items = [
      item('schedules', 'Schedules', 'clock'),
      item('skills', 'Skills', 'skill'),
      'sep',
      item('doctor', 'Doctor', 'doctor'),
      item('settings', 'Settings', 'settings')
    ]
    items.push({ label: 'Notifications on this device', icon: 'bell', testid: 'menu-push', onClick: openPush })
    if (!state.identity?.openAccess) items.push('sep', { label: 'Unpair this browser', icon: 'unpair', danger: true, testid: 'menu-unpair', onClick: unpair })
    openMenu(more, items, { up: true, testid: 'rail-more-menu' })
  })
  // what else can be started, behind the one button's arrow
  const other = h('button', { class: 'split-more', testid: 'rail-new-menu', title: 'The full form', 'aria-label': 'The full form', 'aria-haspopup': 'menu', 'aria-expanded': 'false', type: 'button' }, icon('chevron'))
  other.addEventListener('click', () => openMenu(other, [
    { label: 'New session…', icon: 'plus', testid: 'rail-new', hint: 'The full form: name, budget, agent', onClick: () => openView('newsession') }
  ], { up: true, testid: 'rail-new-menu-list' }))
  foot.append(
    h('div', { class: 'split' },
      h('button', { class: 'newsession', testid: 'rail-new-session', title: 'New session: one agent in this workspace, no stages', type: 'button', onclick: () => newSession?.() }, h('span', { class: 'plus', 'aria-hidden': 'true' }, '◆'), h('span', { class: 'lbl' }, 'New session')),
      other),
    h('button', { class: 'iconbtn', testid: 'rail-fleet', title: 'Fleet stats (last 7 days)', 'aria-label': 'Fleet stats', type: 'button', onclick: () => openView('fleet') }, icon('fleet')),
    more)
}
