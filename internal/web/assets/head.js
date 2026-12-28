// head.js — the open session's head: its title; then its status, number,
// model and start; and on the right its budget (a dial that opens what was
// spent), the terminal where the server allows one, and the session's menu.
// A phone's head has the way back to the sessions and the same in two lines.

import { $, h, icon, clear, append, cr, money, ring, nearBudget, modelName, clock, ago, isMobile, ref } from './dom.js?v=__ASSET_V__'
import { on, set, state, row, rows } from './store.js?v=__ASSET_V__'
import { openMenu } from './views.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'
import { stepBack } from './mobile.js?v=__ASSET_V__'
import { openSpend } from './spend.js?v=__ASSET_V__'
import { liveLine } from './rail.js?v=__ASSET_V__'
import { runAction } from './actions.js?v=__ASSET_V__'
import { draftHead } from './session.js?v=__ASSET_V__'
import { get, sessionPath } from './api.js?v=__ASSET_V__'

let ctx = {}
let popOpen = false
let popDone = null
let tokens = { id: null, data: null }

function setPopOpen (on) {
  if (on === popOpen) return
  popOpen = on
  if (on) {
    popDone = pushLayer(() => { popDone = null; popOpen = false; render() })
  } else if (popDone) {
    const d = popDone
    popDone = null
    d()
  }
}

export function initHead (c) {
  ctx = c
  on(['sel', 'view'], () => { setPopOpen(false) })
  on(['session', 'sel', 'workspace', 'sessionErr', 'view', 'sessionDraft', 'live'], render)
  window.addEventListener('resize', render)
  document.addEventListener('pointerdown', (e) => { if (popOpen && !e.target.closest('.budget')) { setPopOpen(false); render() } })
  document.addEventListener('keydown', (e) => { if (popOpen && e.key === 'Escape') { setPopOpen(false); render() } })
}

let drawn = ''

function render () {
  const el = $('#head')
  const draft = !state.sel && state.sessionDraft
  const c = state.session || row(state.sel)
  const sig = JSON.stringify([draft && state.sessionDraft, state.sel, state.view, c && [c.title, c.status, c.spend, c.envelope, c.model, c.started, c.terminal, c.running?.verb],
    state.session?.swarm, state.session?.teamwork, state.session?.actions, lineageKey(), state.sessionErr?.message, popOpen, popOpen && tokens, state.live?.freeform?.lastTurn, isMobile(), state.workspace?.repo])
  if (sig === drawn && el.firstChild) return
  drawn = sig
  const focused = el.contains(document.activeElement) ? document.activeElement.dataset.testid : null
  clear(el)
  if (draft) {
    append(el, draftHead())
    return
  }
  const backLabel = state.view === 'panel' ? 'Back to the thread' : 'Back to the sessions'
  const back = isMobile()
    ? h('button', { class: 'iconbtn mback', type: 'button', testid: 'session-back', title: backLabel, 'aria-label': backLabel, onclick: stepBack }, icon('back'))
    : null
  if (!c) {
    append(el, [back, h('div', { class: 'who' }, h('h1', { testid: 'session-title' }, !state.sel ? 'No session open' : state.gone === state.sel ? `${ref(state.sel)} · deleted` : ref(state.sel)))])
    return
  }
  const actions = state.session?.actions || []
  const hasSwarm = !!(state.session?.swarm || state.session?.teamwork)
  const resume = actions.find(a => a.id === 'resume')
  const menuBtn = actions.length || (isMobile() && hasSwarm)
    ? h('button', { class: 'btn icon', id: 'session-actions', testid: 'session-actions', title: 'Session actions', 'aria-label': 'Session actions', 'aria-haspopup': 'menu', 'aria-expanded': 'false', type: 'button' }, icon('more'))
    : null
  menuBtn?.addEventListener('click', () => openActions())
  const model = state.session?.model?.model || ''
  const meta = [
    status(c),
    h('span', { class: 'cid mono', testid: 'session-id', title: c.id, data: { id: c.id } }, ref(c.id)),
    model ? h('span', { class: 'model', testid: 'session-model-name', title: model }, h('i', { 'aria-hidden': 'true' }), modelName(model, !isMobile())) : null,
    c.started && !isMobile() ? h('span', { testid: 'session-started', title: new Date(c.started).toLocaleString() }, `started ${startedAt(c.started)}`) : null,
    lineage()
  ].filter(Boolean)
  const dotted = meta.flatMap((m, i) => i > 1 && !isMobile() ? [h('span', { class: 'sep', 'aria-hidden': 'true' }, '·'), m] : [m])
  append(el, [
    back,
    h('div', { class: 'who' },
      h('h1', { testid: 'session-title', title: c.title }, c.title),
      h('div', { class: 'meta' }, dotted)),
    h('div', { class: 'head-actions' },
      resume ? h('button', { class: 'btn', testid: `action-btn-${resume.id}`, type: 'button', title: resume.detail || resume.label, onclick: () => runAction(state.session, resume) }, resume.label) : null,
      budget(c),
      state.session?.terminal ? h('button', { class: 'btn tbtn', type: 'button', testid: 'session-terminal', title: 'Open a terminal in the workspace (g t)', 'aria-label': 'Terminal', onmousedown: (e) => e.preventDefault(), onclick: () => ctx.setTab('terminal') }, icon('terminal'), h('span', null, 'Terminal')) : null,
      !isMobile() && hasSwarm ? h('button', { class: 'btn tbtn', type: 'button', testid: 'session-swarm', title: 'Open the swarm pane (g w)', 'aria-label': state.session?.teamwork ? 'Teamwork' : 'Swarm', onmousedown: (e) => e.preventDefault(), onclick: () => ctx.setTab('swarm') }, icon('swarm'), h('span', null, state.session?.teamwork ? 'Teamwork' : 'Swarm')) : null,
      menuBtn),
    state.sessionErr && !state.session ? h('div', { class: 'headerr', testid: 'session-error' }, state.sessionErr.message) : null])
  // a press on the Terminal button keeps the focus off the button
  // (onmousedown): the shell it opens takes the keyboard, and the browser's
  // focus-on-press would land on the button after it and take it back
  if (focused) el.querySelector(`[data-testid="${focused}"]`)?.focus({ preventScroll: true })
}

function startedAt (t) {
  const d = new Date(t)
  return d.toDateString() === new Date().toDateString() ? clock(t) : ago(t)
}

// status is the session's one status chip.
function status (c) {
  const [cls, word, tid] = {
    needs: ['needs', 'Needs you'],
    running: ['run', 'Running'],
    watching: ['', 'Watching'],
    paused: ['', 'Paused'],
    done: ['', 'Done', 'session-closed'],
    retired: ['', 'Retired', 'session-retired']
  }[c.status] || ['', 'Open']
  return h('span', { class: ['status', cls], testid: tid || 'session-status' }, h('i', { 'aria-hidden': 'true' }), word)
}

const childrenOf = (id) => rows().filter(r => r.dispatchedBy === id)
const lineageKey = () => {
  const r = state.session || row(state.sel)
  return r && [r.dispatchedBy, r.dispatchedByTitle, r.orchestrates, r.dispatched, r.orchestrates && childrenOf(r.id).map(k => [k.id, k.title, k.status])]
}

// lineage is whose a session is, or what it started: on a session an agent
// started, a way to the agent; on an agent, the list of its sessions.
function lineage () {
  const r = state.session || row(state.sel)
  if (r?.dispatchedBy) {
    return h('span', { class: 'lineage', testid: 'session-parent' }, 'started by ',
      h('a', { href: `#${r.dispatchedBy}`, testid: 'session-parent-link', onclick: (e) => { e.preventDefault(); ctx.select(r.dispatchedBy) } }, r.dispatchedByTitle || ref(r.dispatchedBy)))
  }
  if (!r?.orchestrates) return null
  const n = r.dispatched || 0
  const words = n ? `${n} ${n === 1 ? 'session' : 'sessions'}` : 'sessions, none open'
  const btn = h('button', { class: 'link', type: 'button', testid: 'session-children-link', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }, words)
  btn.addEventListener('click', () => {
    const all = childrenOf(r.id)
    const open = all.filter(k => k.status !== 'done' && k.status !== 'retired')
    const base = (open.length ? open : all).map(k => ({ label: k.title, hint: liveLine(k), testid: `child-${k.id}`, onClick: () => ctx.select(k.id) }))
    if (!r.teamwork) {
      openMenu(btn, base, { testid: 'session-children' })
      return
    }
    const seen = new Set(base.map(it => it.testid))
    get(sessionPath(r.id, 'swarm')).then((sw) => {
      const items = [...base]
      const addLead = (id, label, hint) => {
        if (!id || id === r.id) return
        const tid = `child-${id}`
        if (seen.has(tid)) return
        seen.add(tid)
        items.push({ label, hint, testid: tid, onClick: () => ctx.select(id) })
      }
      const roleLabels = { orchestrator: 'Project Orchestrator', 'success-auditor': 'Success Auditor' }
      for (const m of sw?.members || []) {
        if (roleLabels[m.name]) addLead(m.session, roleLabels[m.name], m.state || 'open')
      }
      if (sw?.teamwork?.orchestrator) addLead(sw.teamwork.orchestrator, 'Project Orchestrator', 'open')
      if (!items.length) {
        items.push({ label: 'Open Teamwork pane', hint: r.teamwork.project || r.teamwork.phase, testid: 'child-teamwork-pane', onClick: () => ctx.setTab('swarm') })
      }
      openMenu(btn, items, { testid: 'session-children' })
    }).catch(() => {
      const items = base.length ? base : [{ label: 'Open Teamwork pane', hint: r.teamwork.project || r.teamwork.phase, testid: 'child-teamwork-pane', onClick: () => ctx.setTab('swarm') }]
      openMenu(btn, items, { testid: 'session-children' })
    })
  })
  return h('span', { class: 'lineage', testid: 'session-started-sessions' }, 'started ', btn)
}

// budget is the dial and the figure, and the popover under them.
function budget (c) {
  const shared = !!c.dispatchedBy
  const env = shared ? 0 : (c.envelope || 0)
  const raise = state.session?.actions?.find(a => a.id === 'envelope')
  const label = shared ? `${cr(c.spend)} spent` : `${cr(c.spend)} / ${env ? money(env) : '∞'}`
  const btn = h('button', {
    class: ['bbtn', !shared && nearBudget(c.spend, env) && 'near', popOpen && 'open'],
    type: 'button',
    testid: 'session-spend',
    title: shared ? 'Spend for this session (shares parent budget)' : 'Spend and budget for this session',
    'aria-haspopup': 'dialog',
    'aria-expanded': String(popOpen),
    onclick: () => { setPopOpen(!popOpen); if (popOpen) loadTokens(c.id); render() }
  }, shared ? null : ring(c.spend, env), h('span', null, label))
  return h('div', { class: 'budget' }, btn, popOpen ? popover(c, env, raise, shared) : null)
}

async function loadTokens (id) {
  try {
    const s = await get(sessionPath(id, 'stats'))
    tokens = { id, data: s.money?.tokens || {} }
  } catch { tokens = { id, data: null } }
  render()
}

const kilo = (n) => n >= 1e6 ? `${(n / 1e6).toFixed(1)}M` : n >= 1000 ? `${Math.round(n / 1000)}k` : String(n || 0)

function popover (c, env, raise, shared) {
  const t = tokens.id === c.id ? tokens.data : null
  const last = state.live?.freeform?.lastTurn
  const kv = (k, v, tid) => h('div', { class: 'kv' }, h('span', null, k), h('b', { testid: tid }, v))
  return h('div', { class: 'bpop', role: 'dialog', 'aria-label': 'Spend and budget', testid: 'budget-pop' },
    h('div', { class: 'l' }, 'This session'),
    h('div', { class: 'v' }, cr(c.spend), h('small', null, shared ? ' · shared budget' : (env ? ` of ${cr(env)}` : ' · no cap'))),
    shared ? null : h('div', { class: ['meter', nearBudget(c.spend, env) && 'near'] }, h('i', { style: { '--pct': (env ? Math.min(100, c.spend / env * 100) : 0) + '%' } })),
    shared ? null : kv('Left', env ? cr(Math.max(0, env - c.spend)) : 'no cap', 'budget-left'),
    kv('Last turn', last ? cr(last) : '—', 'budget-last'),
    kv('Tokens', t ? `${kilo((t.input || 0) + (t.cached || 0))} in · ${kilo(t.output)} out` : '—', 'budget-tokens'),
    h('div', { class: 'ra' },
      !shared && raise ? h('button', { class: 'p', type: 'button', testid: 'budget-raise', onclick: () => { setPopOpen(false); render(); runAction(state.session, raise) } }, 'Raise budget') : null,
      h('button', { class: 's', type: 'button', testid: 'budget-all', onclick: () => { setPopOpen(false); render(); openSpend({ keepView: true }) } }, 'All spend')))
}

// openActions drops the session's menu from the head's "⋯". With a line (a
// composer line the server routed to the menu, "/rebase"), the entries
// that line names come first. It answers true when the menu opened — a
// line routed here has nowhere to go when it did not, and stays in the
// composer instead.
export function openActions (line = '') {
  const btn = document.getElementById('session-actions')
  const actions = state.session?.actions || []
  const hasSwarm = !!(state.session?.swarm || state.session?.teamwork)
  if (!btn || (!actions.length && !(isMobile() && hasSwarm))) return false
  const word = String(line).trim().replace(/^\//, '').split(/\s+/)[0].toLowerCase()
  const hit = (a) => word && (a.id.toLowerCase().startsWith(word) || a.label.toLowerCase().startsWith(word))
  const list = word ? [...actions.filter(hit), ...actions.filter(a => !hit(a))] : actions
  // no key hints: the letters are the terminal's, and most of them mean
  // something else on this page
  const items = list.map(a => ({
    label: a.label, danger: a.danger, testid: `action-${a.id}`, hint: a.detail, onClick: () => runAction(state.session, a)
  }))
  if (isMobile() && hasSwarm) {
    const tw = state.session?.teamwork
    const sw = state.session?.swarm
    const entry = {
      label: tw ? 'Teamwork' : 'Swarm',
      icon: 'swarm',
      testid: 'action-swarm',
      hint: tw ? (tw.project || tw.phase) : (sw?.name || ''),
      onClick: () => ctx.setTab('swarm')
    }
    if (items.length) items.unshift(entry, 'sep')
    else items.unshift(entry)
  }
  openMenu(btn, items, { testid: 'session-actions-menu' })
  return true
}
