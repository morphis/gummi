// rail.js — the session rail: the workspace's rows grouped by status (in the
// server's order within a group), a filter box and one menu for the rest
// (kind, status, what a row shows), a compact form below 900px or on `[`, and the foot that opens
// the workspace's other surfaces (new session, fleet stats, More).

import { $, h, icon, clear, kindTag, typeName, needsWord, cr, isMobile, storage, ref, ago, until } from './dom.js?v=__ASSET_V__'
import { makeHandle, bindSplitter } from './splitter.js?v=__ASSET_V__'
import { get, post, sessionPath } from './api.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { isRecommended, plainLabel, splitQuestion, answerBody } from './question.js?v=__ASSET_V__'
import { on, set, state, rows } from './store.js?v=__ASSET_V__'
import { openView, openMenu, retickMenu } from './views.js?v=__ASSET_V__'
import { openPush } from './push.js?v=__ASSET_V__'
import { isDark, toggle as toggleTheme } from './theme.js?v=__ASSET_V__'

// GROUPS are the rail's, each with the statuses it holds: everything at
// rest that is not closed is Open.
const GROUPS = [
  ['needs', 'Needs you', ['needs']],
  ['running', 'Running', ['running']],
  ['idle', 'Open', ['idle', 'watching', 'paused']],
  ['done', 'Done', ['done']],
  // a row of a retired kind (feature, bug, research, goal) left in an old
  // database: shown, read-only, never run
  ['retired', 'Retired', ['retired']]
]
// FOLDS are the groups that keep only their first DONE_SHOWN rows until
// asked for all of them
const FOLDS = ['done', 'retired']
const DONE_SHOWN = 2
const KINDS = { FD: 'Feature', BG: 'Bug', RS: 'Research', GL: 'Goal', FF: 'Session' }
const groupOf = (status) => GROUPS.find(g => g[2].includes(status))

let selectSession = () => {}
let openNew = () => {}
let openChan = () => {}
let openNewChan = () => {}
let more = () => {}
let railSync = () => {}

export function initRail ({ select, unpair, newSession, palette, openChannel, openNewChannel }) {
  selectSession = select
  openNew = newSession
  openChan = openChannel || (() => {})
  openNewChan = openNewChannel || (() => {})
  $('#filter-icon').replaceWith(icon('search'))
  $('#filter-menu').append(icon('funnel'))
  $('#filter-menu').addEventListener('click', openFilters)
  $('#rail-new').append(icon('plus'), h('span', null, 'New session'), h('kbd', null, 'N'))
  $('#rail-new').addEventListener('click', () => openNew())
  $('#fab').append(icon('plus'), h('span', null, 'New session'))
  $('#fab').addEventListener('click', () => openNew())
  $('#m-search').append(icon('search'), h('span', null, 'Search sessions and threads'))
  $('#m-search').addEventListener('click', palette)
  $('#filter').addEventListener('input', (e) => set({ filter: e.target.value.toLowerCase().trim() }))
  $('#filter').addEventListener('keydown', (e) => {
    if (e.key === 'Escape') { e.target.value = ''; set({ filter: '' }); e.target.blur(); $('#rail-find').hidden = true }
    if (e.key === 'Enter') { const first = visibleIds()[0]; if (first) selectSession(first) }
  })
  const sessions = $('#sessions')
  sessions.addEventListener('click', (e) => {
    if (e.target.closest('.more-done')) { set({ doneAll: !state.doneAll }); return }
    if (e.target.closest('.clear-filters')) { clearFilters(); return }
    const fold = e.target.closest('.famtog')
    if (fold) {
      unfolded.set(fold.dataset.fam, fold.getAttribute('aria-expanded') !== 'true')
      renderRail()
      return
    }
    const chNew = e.target.closest('[data-new-channel]')
    if (chNew) { openNewChan(); return }
    const ch = e.target.closest('[data-channel]')
    if (ch) { openChan(ch.dataset.channel); return }
    const r = e.target.closest('[data-id]')
    if (r) selectSession(r.dataset.id)
  })
  sessions.addEventListener('keydown', (e) => {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.classList.contains('ncard')) { e.preventDefault(); selectSession(e.target.dataset.id) }
  })
  $('#filter-tokens').addEventListener('click', (e) => {
    const b = e.target.closest('button')
    if (!b) return
    if (b.dataset.clear) clearFilters()
    else untoken(b.dataset.t, b.dataset.v)
    $('#filter').focus()
  })
  renderFoot()
  initRailResizer()
  $('#ws-menu').addEventListener('click', () => openMore($('#ws-menu'), unpair))
  more = (anchor, up) => openMore(anchor, unpair, up)
  on(['workspace', 'sel', 'filter', 'kinds', 'statuses', 'doneAll', 'page', 'channel'], renderRail)
  on(['workspace', 'sel', 'page', 'channel'], renderStrip)
  on(['workspace'], renderSpend)
  on(['workspace'], retickMenu)
  on(['railManual'], applyRail)
  window.addEventListener('resize', () => { applyRail(); renderRail(); railSync() })
  applyRail()
}

export function openFilter () {
  $('#rail-find').hidden = false
  const box = $('#filter')
  box.focus()
  box.select()
}

export function openMore (anchor, unpair, up = false) {
  const item = (name, label, ic) => ({ label, icon: ic, testid: `menu-${name}`, onClick: () => openView(name) })
  const items = [
    item('schedules', 'Schedules', 'clock'),
    item('skills', 'Skills', 'skill'),
    item('memory', 'Global memory', 'memory'),
    { label: 'Spend', icon: 'bars', testid: 'menu-spend', onClick: () => set({ page: 'spend' }) },
    'sep',
    item('doctor', 'Doctor', 'doctor'),
    item('settings', 'Settings', 'settings'),
    // a phone's top bar has no toggle of its own
    { label: isDark() ? 'Light theme' : 'Dark theme', icon: isDark() ? 'sun' : 'moon', testid: 'menu-theme', onClick: toggleTheme },
    { label: 'Notifications on this device', icon: 'bell', testid: 'menu-push', onClick: openPush }
  ]
  if (unpair && !state.identity?.openAccess) items.push('sep', { label: 'Unpair this browser', icon: 'unpair', danger: true, testid: 'menu-unpair', onClick: unpair })
  openMenu(anchor, items, { up, testid: 'rail-more-menu' })
}
export const openMoreFrom = (anchor, up) => more(anchor, up)

export function toggleRail () {
  if (isMobile()) return
  const compact = document.getElementById('app').classList.contains('rail-compact')
  set({ railManual: !compact })
  storage.set('railManual', !compact)
}

function applyRail () {
  const compact = isMobile() ? false : (state.railManual ?? window.innerWidth < 900)
  const app = document.getElementById('app')
  app.classList.toggle('rail-compact', compact)
  applyRailW(compact)
  const t = $('#rail-toggle')
  t.classList.toggle('on', !compact)
  t.setAttribute('aria-pressed', String(!compact))
  renderStrip()
}

// ---- the rail's width: dragged at its right edge (splitter.js) and kept per
// browser, between the room a list needs and the room the window has ----
const RAIL_W_MIN = 200
const RAIL_W_MAX = 560
function railBounds () {
  // the conversation keeps 400px and the surface beside it 304 more (its own
  // 260px floor), so a wide rail only goes as far as the window has room for
  return [RAIL_W_MIN, Math.max(RAIL_W_MIN, Math.min(RAIL_W_MAX, window.innerWidth - 704))]
}
function applyRailW (compact) {
  const app = document.getElementById('app')
  const saved = compact || isMobile() ? null : storage.get('railW', null)
  if (saved == null) { app.style.removeProperty('--rail-w'); return }
  const [min, max] = railBounds()
  app.style.setProperty('--rail-w', Math.min(Math.max(saved, min), max) + 'px')
}
function initRailResizer () {
  const rail = $('.rail')
  const handle = makeHandle({ label: 'Resize the session rail', testid: 'rail-resizer' })
  rail.prepend(handle)
  const s = bindSplitter(handle, rail, {
    side: 'right',
    bounds: railBounds,
    apply: (w) => { storage.set('railW', w); applyRailW(false) },
    reset: () => { storage.set('railW', null); applyRailW(false) }
  })
  railSync = s.sync
}

// quality is the one thing a row's dot says: what the session is waiting on.
function quality (r) {
  if (r.status === 'needs') return r.needs?.color === 'err' ? 'failed' : 'needs'
  if (r.status === 'idle') return 'session'
  return r.status
}

// word is the row's status in words.
function word (r) {
  if (r.status === 'needs') return needsWord(r.needs)
  if (r.status === 'running') return r.running?.verb || 'working'
  if (r.status === 'watching') return 'watching'
  if (r.status === 'paused') return 'paused'
  if (r.status === 'done') return 'closed'
  if (r.status === 'retired') return 'retired'
  return ''
}

const via = (r) => `via ${r.dispatchedByTitle || ref(r.dispatchedBy)}`

// ---- an agent's sessions, under its row ----
const unfolded = new Map() // agent id -> the person's own choice

// families maps each agent that can hold others (shown, and not closed) to
// the sessions it started that are shown too.
function families (list) {
  const parents = new Map(list.filter(r => r.status !== 'done' && r.status !== 'retired').map(r => [r.id, r]))
  const out = new Map()
  for (const r of list) {
    if (!r.dispatchedBy || !parents.has(r.dispatchedBy)) continue
    out.set(r.dispatchedBy, [...(out.get(r.dispatchedBy) || []), r])
  }
  return out
}

const isOpen = (id, kids) => kids.some(k => k.id === state.sel) || (unfolded.get(id) ?? kids.some(k => k.status === 'needs' || k.status === 'running'))

function famEl (r, kids, card) {
  // the fold sits on the second line: an agent's row always has one
  const own = card ? needsCard(r) : rowEl(r, 'rail-row', kids && `${kids.length} ${kids.length === 1 ? 'session' : 'sessions'}`)
  if (!kids) return own
  const open = isOpen(r.id, kids)
  const what = `${open ? 'Hide' : 'Show'} the ${kids.length === 1 ? 'session' : `${kids.length} sessions`} it started`
  return h('div', { class: ['fam', open && 'open'] }, own,
    h('button', { class: 'famtog', type: 'button', testid: `rail-fold-${r.id}`, data: { fam: r.id }, 'aria-expanded': String(open), 'aria-label': what, title: what }, icon(open ? 'chev' : 'right')),
    open ? h('div', { class: 'kids', testid: `rail-kids-${r.id}` }, kids.map(k => rowEl(k, k.status === 'needs' ? 'rail-child' : 'rail-row'))) : null)
}

// liveLine is the line under a row's title.
export function liveLine (r) {
  if (r.status === 'done' || r.status === 'retired') return ''
  if (r.status === 'needs') {
    const q = String(r.needs?.question || '').replace(/^asks:\s*/i, '')
    const said = r.needs?.kind !== 'question' ? q || needsWord(r.needs) : `Asks: ${/^[A-Z][a-z]/.test(q) ? q[0].toLowerCase() + q.slice(1) : q}`
    // a session an agent started says whose it is, first so a long
    // question never cuts it off
    return r.dispatchedBy ? `${via(r)} · ${said}` : said
  }
  if (r.status !== 'running' && r.schedule) {
    return `⟳ ${r.schedule.cadence} · ${r.schedule.next ? 'next ' + until(r.schedule.next) : 'off'}`
  }
  return r.line || (r.status === 'running' ? 'Working…' : word(r))
}

function matches (r) {
  if (state.kinds.length && !state.kinds.includes(kindTag(r))) return false
  if (state.statuses.length && !state.statuses.includes(r.status)) return false
  if (!state.filter) return true
  const group = groupOf(r.status)?.[1] || ''
  return `${r.id} ${ref(r.id)} ${typeName(r)} ${r.title} ${word(r)} ${liveLine(r)} ${group} ${KINDS[kindTag(r)] || ''}`.toLowerCase().includes(state.filter)
}

// visibleIds is the rail's rows in on-screen order: what j and k walk.
export function visibleIds () {
  return [...new Set([...document.querySelectorAll('#sessions .row')].map(r => r.dataset.id))]
}

function clearFilters () {
  $('#filter').value = ''
  $('#rail-find').hidden = true
  set({ filter: '', kinds: [], statuses: [] })
}

function untoken (t, v) {
  if (t === 'kind') set({ kinds: state.kinds.filter(k => k !== v) })
  if (t === 'status') set({ statuses: state.statuses.filter(k => k !== v) })
}

const flip = (list, v) => list.includes(v) ? list.filter(x => x !== v) : [...list, v]

// openFilters drops the funnel's menu: find by words, and which kinds and
// statuses show, each with how many sessions it has.
function openFilters () {
  const all = rows()
  const n = (fn) => () => rows().filter(fn).length
  const items = [
    { label: 'Find by title', testid: 'rail-find', hint: '/', onClick: () => setTimeout(openFilter, 0) },
    // only the retired kinds are worth a word: a session needs none
    ...(all.some(r => kindTag(r) !== 'FF') ? [{ head: 'Kind' }] : []),
    ...[...new Set(all.map(kindTag))].filter(k => k !== 'FF').map(k => ({
      label: KINDS[k] || k, count: n(r => kindTag(r) === k), testid: `rail-kind-${k}`, checked: () => state.kinds.includes(k), onClick: () => set({ kinds: flip(state.kinds, k) })
    })),
    ...(all.length ? [{ head: 'Status' }] : []),
    ...[...new Set(all.map(r => r.status))].map(k => ({
      label: k === 'needs' ? 'Needs you' : k[0].toUpperCase() + k.slice(1), count: n(r => r.status === k), testid: `rail-status-${k}`, checked: () => state.statuses.includes(k), onClick: () => set({ statuses: flip(state.statuses, k) })
    })),
    'sep', { label: 'Clear filters', testid: 'rail-clear', onClick: clearFilters }
  ]
  openMenu($('#filter-menu'), items, { testid: 'rail-filter-menu' })
}

// renderTokens names every filter that applies under the head, each with
// its own way off — a filter is never on without saying so.
function renderTokens () {
  const box = $('#filter-tokens')
  clear(box)
  const tok = (t, v, label) => h('span', { class: 'tok', testid: `rail-token-${t}-${v || 'default'}` }, label,
    h('button', { type: 'button', data: { t, v }, 'aria-label': `Remove the filter ${label}`, title: 'Remove this filter' }, '×'))
  const toks = [
    ...state.kinds.map(k => tok('kind', k, (KINDS[k] || k).toLowerCase())),
    ...state.statuses.map(k => tok('status', k, k))
  ]
  if (toks.length > 1) toks.push(h('button', { class: 'tok clear', type: 'button', data: { clear: '1' }, testid: 'rail-tokens-clear' }, 'clear'))
  box.append(...toks)
  box.hidden = !toks.length
  if (state.filter) $('#rail-find').hidden = false
  $('#filter-menu').classList.toggle('on', toks.length > 0 || !!state.filter)
}

function renderRail () {
  const all = rows()
  renderTokens()
  const vis = all.filter(r => matches(r))
  const box = $('#sessions')
  const top = box.scrollTop
  // the rows are drawn anew on every change, the one a keyboard just
  // activated included: focus goes back to that row (or the fold button)
  const a = document.activeElement
  const had = box.contains(a) ? (a.classList.contains('more-done') ? { more: true } : { id: a.dataset?.id }) : null
  clear(box)
  if (!state.workspace) {
    box.append(h('div', { class: 'empty' }, h('span', { class: 'spinner' })))
    return
  }
  const channels = state.workspace.channels || []
  const chSec = h('section', { class: ['ch-rail-group', channels.length > 0 && 'has-ch'], testid: 'rail-channels', 'aria-label': 'Channels' },
    h('div', { class: 'ch-rail-sec' },
      h('span', { class: 'ch-rail-title' }, 'Channels', channels.length ? h('span', { class: 'ch-rail-total' }, String(channels.length)) : null),
      h('button', {
        class: ['ch-rail-add', state.page === 'channel' && state.channel === '__new__' && 'ch-on'],
        type: 'button',
        title: 'New channel',
        'aria-label': 'New channel',
        testid: 'rail-new-channel',
        data: { newChannel: '1' }
      }, '+ New')),
    channels.map(c => {
      const sel = state.page === 'channel' && state.channel === c.id
      const { sub, cue } = channelRowMeta(c, all)
      return h('button', {
        class: [
          'ch-rail-row',
          sel && 'ch-sel',
          c.needs > 0 && 'ch-needs',
          !c.needs && c.running > 0 && 'ch-run',
          (c.needs > 0 || c.running > 0) && 'ch-unread'
        ],
        type: 'button',
        data: { channel: c.id },
        testid: `rail-channel-${c.id}`,
        title: [ `#${c.id}`, c.topic ].filter(Boolean).join(' — '),
        'aria-current': sel ? 'page' : null
      },
      h('span', { class: 'ch-rail-hash', 'aria-hidden': 'true' }, '#'),
      h('span', { class: 'ch-rail-lbl' }, c.id),
      cue ? h('span', { class: 'ch-rail-cue' }, cue) : null,
      sub ? h('span', { class: 'ch-rail-sub' }, sub) : null)
    }))
  box.append(chSec)

  const directVis = vis.filter(r => !r.channelId)
  const fams = families(directVis)
  // a session an agent started stands under the agent's row; one that needs
  // the person is in Needs you as well
  const nested = new Set([...fams.values()].flat().filter(r => r.status !== 'needs').map(r => r.id))
  for (const [k, label, statuses] of GROUPS) {
    let list = directVis.filter(r => statuses.includes(r.status) && !nested.has(r.id))
    if (!list.length) continue
    // closed sessions read newest first: only a couple show
    if (k === 'done') list.sort((a, b) => String(b.activeAt || '').localeCompare(String(a.activeAt || '')))
    const total = list.length
    const folds = FOLDS.includes(k) && total > DONE_SHOWN && !state.filter
    if (folds && !state.doneAll) {
      // a folded session that is open (from the palette, a link) still shows
      const open = list.slice(DONE_SHOWN).find(r => r.id === state.sel)
      list = list.slice(0, DONE_SHOWN)
      if (open) list.push(open)
    }
    const label2 = state.doneAll ? 'Show fewer' : `Show ${total - DONE_SHOWN} more`
    box.append(h('section', { class: ['group', k], testid: `rail-group-${k}`, 'aria-label': label },
      h('h3', null, label, h('span', null, String(total))),
      h('div', { class: 'rows' }, list.map(r => famEl(r, fams.get(r.id), k === 'needs' && isMobile()))),
      folds ? h('button', { class: 'more-done', testid: `rail-more-${k}`, type: 'button' }, label2) : null))
  }
  const directAll = all.filter(r => !r.channelId)
  if (!box.querySelector('[data-id]')) {
    box.append(h('div', { class: 'empty', testid: 'rail-empty' }, directAll.length
      ? h('span', null, 'No sessions match.', h('br'), h('button', { class: 'link clear-filters', type: 'button', testid: 'rail-empty-clear' }, 'Clear filters'))
      : h('span', null, h('b', null, 'No sessions yet'), h('br'), 'Start a session: say what you want done, and an agent works on it in this workspace.')))
  }
  box.scrollTop = top
  box.querySelector('.row.sel')?.scrollIntoView?.({ block: 'nearest' })
  if (had) {
    const back = had.more ? box.querySelector('.more-done') : had.id && box.querySelector(`[data-id="${CSS.escape(had.id)}"]`)
    back?.focus({ preventScroll: true })
  }
}

// channelRowMeta computes a channel's single right-hand cue and second-line
// subtitle without duplicating counts.
function channelRowMeta (c, allRows) {
  const chRows = allRows.filter(r => r.channelId === c.id)
  let cue = null
  if (c.needs > 0) {
    cue = h('span', { class: 'ch-rail-badge ch-needs' }, String(c.needs))
  } else if (c.running > 0) {
    cue = h('span', { class: 'ch-rail-badge ch-run' }, String(c.running))
  } else if (c.topic && c.threadCount > 0) {
    cue = h('span', { class: 'ch-rail-cnt' }, String(c.threadCount))
  }

  let sub = ''
  if (c.needs > 0) {
    const asking = chRows.find(r => r.status === 'needs' && r.title)
    sub = asking ? `Needs you · ${asking.title}` : (c.topic || 'Needs your call')
  } else if (c.topic) {
    sub = c.topic
  } else if (c.running > 0) {
    const active = chRows.find(r => r.status === 'running' && r.title)
    sub = active ? active.title : 'Working…'
  } else if (c.threadCount > 0) {
    sub = c.threadCount === 1 ? '1 thread' : `${c.threadCount} threads`
  } else {
    sub = 'No threads yet'
  }
  return { sub, cue }
}

function rowEl (r, tid = 'rail-row', spare = '') {
  const sel = r.id === state.sel && !state.page
  const q = quality(r)
  const line = liveLine(r) || spare
  return h('button', {
    class: ['row', sel && 'sel', r.status, r.status === 'retired' && 'retired'],
    data: { id: r.id, status: r.status, q },
    testid: `${tid}-${r.id}`,
    title: [r.title, word(r)].filter(Boolean).join(' — '),
    'aria-current': sel ? 'true' : null,
    type: 'button'
  },
  h('span', { class: ['dot', `q-${q}`], 'aria-hidden': 'true' }, r.status === 'done' ? '✓' : ''),
  h('span', { class: 't' }, r.title),
  h('span', { class: 'when' }, ago(r.activeAt)),
  line || r.objective
    ? h('span', { class: 's', testid: `rail-row-word-${r.id}` },
      // an objective that is stuck, capped or failed is the thing to see first
      r.objective ? h('span', { class: ['obj', r.objective], testid: `rail-row-objective-${r.id}`, title: `Objective: ${r.objective}` }, `◎ ${r.objective}`) : null,
      r.objective && line ? ' · ' : null, line)
    : null)
}

// ---- a phone's needs-you card: the question, answered from the list ----
const decisions = new Map() // id -> { key, d }

function needsCard (r) {
  const key = `${r.needs?.question}|${r.activeAt}`
  let have = decisions.get(r.id)
  if (!have || have.key !== key) {
    have = { key, d: null }
    decisions.set(r.id, have)
    const mine = have
    get(sessionPath(r.id)).then(c => { mine.d = c.decision || false; renderRail() }).catch(() => decisions.delete(r.id))
  }
  const d = have.d
  const quick = d && !d.multi ? d.options.filter(o => !o.words && !o.chat && !o.danger).slice(0, 2) : []
  return h('div', { class: ['ncard', 'row', r.status], data: { id: r.id, status: r.status }, testid: `rail-row-${r.id}`, role: 'button', tabindex: '0' },
    h('div', { class: 'h' }, h('span', { class: 'dot q-needs', 'aria-hidden': 'true' }), h('span', { class: 't' }, r.title), h('span', { class: 'when' }, ago(r.activeAt))),
    h('div', { class: 'q' }, d?.question ? `${r.dispatchedBy ? via(r) + ' · ' : ''}${splitQuestion(d.question)[0]}` : liveLine(r)),
    h('div', { class: 'qa' },
      quick.map((o, i) => h('button', {
        class: ['qb', isRecommended(o) && 'rec'], type: 'button', testid: `quick-${r.id}-${i + 1}`, title: plainLabel(o),
        onclick: (e) => { e.stopPropagation(); quickAnswer(r.id, d, o) }
      }, `${i + 1} · ${short(plainLabel(o))}`)),
      h('button', { class: 'qb', type: 'button', testid: `quick-${r.id}-more` }, 'More…')))
}

const short = (s) => s.length > 12 ? s.slice(0, 11).trimEnd() + '…' : s

async function quickAnswer (id, d, o) {
  try {
    await post(sessionPath(id, 'answer'), answerBody(d, o))
    decisions.delete(id)
    toast(`Answered: ${plainLabel(o)}`)
  } catch (err) {
    toast(err.data?.text || err.message, { err: true })
    decisions.delete(id)
    selectSession(id)
  }
}

// ---- the collapsed rail: a strip of initials ----
const initialsOf = (title) => {
  const w = String(title).split(/[^\p{L}\p{N}]+/u).filter(Boolean)
  return ((w[0]?.[0] || '') + (w[w.length > 2 ? w.length - 1 : 1]?.[0] || '')).toUpperCase()
}

function renderStrip () {
  const box = $('#mrail')
  if (!box) return
  clear(box)
  box.append(h('button', { class: 'mnew', type: 'button', testid: 'strip-new', title: 'New session (N)', 'aria-label': 'New session', onclick: () => openNew() }, icon('plus')))
  let n = 0
  const all = rows()
  const channels = state.workspace?.channels || []
  if (channels.length) {
    n++
    for (const c of channels) {
      const { sub } = channelRowMeta(c, all)
      const sel = state.page === 'channel' && state.channel === c.id
      const st = c.needs > 0 ? 'needs' : c.running > 0 ? 'running' : null
      box.append(h('button', {
        class: ['mt', 'ch-tile', st, sel && 'on'],
        type: 'button',
        testid: `strip-channel-${c.id}`,
        'aria-label': `#${c.id}`,
        onclick: () => openChan(c.id)
      }, `#${c.id.slice(0, 1)}`, st ? h('i') : null, h('span', { class: 'tip', role: 'tooltip' }, `#${c.id}`, h('small', null, sub))))
    }
  }
  const direct = all.filter(r => !r.channelId)
  const fams = families(direct)
  const kids = new Set([...fams.values()].flat().map(r => r.id))
  for (const [k, , statuses] of GROUPS.slice(0, 3)) {
    const list = direct.filter(r => statuses.includes(r.status) && !kids.has(r.id))
    if (!list.length) continue
    if (n++) box.append(h('span', { class: 'msep' }))
    for (const r of list) {
      // its sessions have no tiles: its own says when one of them asks
      const asking = fams.get(r.id)?.find(c => c.status === 'needs')
      box.append(h('button', {
        class: ['mt', asking ? 'needs' : k, r.id === state.sel && !state.page && 'on'], type: 'button', testid: `strip-row-${r.id}`, 'aria-label': r.title,
        onclick: () => selectSession(r.id)
      }, initialsOf(r.title), h('i'), h('span', { class: 'tip', role: 'tooltip' }, r.title, h('small', null, asking ? `${asking.title}: ${liveLine(asking)}` : `${liveLine(r)} · ${ago(r.activeAt)}`))))
    }
  }
  // a tooltip stands beside its tile: the strip scrolls, so it is placed
  // against the window
  for (const t of box.querySelectorAll('.mt')) {
    t.addEventListener('pointerenter', () => { const b = t.getBoundingClientRect(); t.lastChild.style.setProperty('top', `${b.top + b.height / 2}px`) })
  }
  box.append(h('div', { class: 'mfoot' },
    h('button', { class: 'sb2', type: 'button', title: 'Search (⌘K)', 'aria-label': 'Search', onclick: () => $('#btn-palette').click() }, icon('search')),
    h('button', { class: 'sb2', type: 'button', testid: 'strip-expand', title: 'Expand the rail ([)', 'aria-label': 'Expand the rail', onclick: toggleRail }, icon('expand'))))
}

// ---- the foot: the week's spend, and the way to the Spend page ----
function renderFoot () {
  $('#rail-foot').append(h('button', { class: 'spendlink', type: 'button', testid: 'rail-fleet', onclick: () => set({ page: 'spend' }) },
    icon('bars'), h('span', null, 'Spend this week'), h('b', { testid: 'rail-week' }), icon('right')))
}

function renderSpend () {
  const b = $('#rail-foot b')
  if (b) b.textContent = cr(state.workspace?.week?.spent)
}
