// mobile.js — the phone layout (≤ 760px): the sessions are the root screen,
// and opening one moves to that session's own screen. The session screen keeps
// its identity on top — a back to the sessions (which counts what needs you),
// the session's head, and one row of tabs: its Thread beside its documents
// (Memory or Spec, Changes, Run, and Terminal where served; panel.js draws
// the row). The pinned decision
// follows into the documents as a docked bar (decision.js draws it).

import { $, h, clear, icon, isMobile } from './dom.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'
import { write as writeHash } from './router.js?v=__ASSET_V__'

export function initMobile () {
  const bar = $('#msession')
  bar.append(h('button', { class: 'mback', type: 'button', testid: 'session-back', title: 'Back to the sessions', 'aria-label': 'Back to the sessions', onclick: () => set({ view: 'sessions' }) },
    icon('back'), h('span', { class: 'dotn', id: 'm-needs', testid: 'session-back-needs', 'aria-hidden': 'true' })))
  on(['view'], apply)
  on(['view'], layer)
  on(['view'], address)
  on(['workspace'], count)
  window.addEventListener('resize', () => { place(); apply(); layer() })
  place()
  apply()
  layer()
}

// place moves the session's head and the panel's tabs into the session screen's
// bar on a phone, so both views of a session show whose they are, and puts
// them back where the desktop draws them when the window widens.
let home = null
function place () {
  const head = $('#head')
  const tabs = $('#tabs')
  home ||= { head: [head.parentNode, head.nextSibling], tabs: [tabs.parentNode, tabs.nextSibling] }
  const bar = $('#msession')
  if (isMobile()) {
    if (head.parentNode !== bar) bar.append(head, tabs)
  } else if (head.parentNode === bar) {
    home.head[0].insertBefore(head, home.head[1])
    home.tabs[0].insertBefore(tabs, home.tabs[1])
  }
}

// On a phone the sessions are the root, and a session's screen sits on them as
// one layer (back.js): back from it returns to the sessions, and back from
// the sessions leaves the page. Moving between a session's tabs is not a step back.
let viewDone = null
function layer () {
  const up = isMobile() && state.view !== 'sessions'
  if (up && !viewDone) {
    viewDone = pushLayer(() => { viewDone = null; set({ view: 'sessions' }) })
  } else if (!up && viewDone) {
    const done = viewDone
    viewDone = null
    done()
  }
}

// address keeps the hash on what a session's screen shows: its thread is the
// session alone (#FD-001), a document names its tab (#FD-001/diff) — so a
// reload on the thread opens the thread, not the document seen before it.
function address () {
  if (!isMobile() || !state.sel) return
  if (state.view === 'thread') writeHash(state.sel, null)
  else if (state.view === 'panel') writeHash(state.sel, state.tab)
}

function apply () {
  $('#app').dataset.view = state.view
  if (isMobile() && state.view === 'thread') {
    const sc = $('#thread')
    requestAnimationFrame(() => { sc.scrollTop = sc.scrollHeight })
  }
}

function count () {
  const el = $('#m-needs')
  if (!el) return
  const n = state.workspace?.counts?.needs || 0
  clear(el).append(String(n))
  el.hidden = !n
  $('#msession .mback').setAttribute('aria-label', n ? `Back to the sessions, ${n} need you` : 'Back to the sessions')
}
