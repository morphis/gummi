// mobile.js — the phone layout (≤ 760px): the sessions are the root screen
// over a bar of tabs (Sessions, Schedules, Spend, Skills, More); opening a
// session moves to its own screen, and starting one opens a screen of its
// own the same way, its thread empty until the first message starts it.

import { $, h, icon, isMobile } from './dom.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'
import { write as writeHash } from './router.js?v=__ASSET_V__'
import { openView, closeOverlay, overlayOpen } from './views.js?v=__ASSET_V__'
import { openSpend } from './spend.js?v=__ASSET_V__'
import { cancelDraft } from './session.js?v=__ASSET_V__'

export function initMobile ({ more }) {
  const bar = $('#tabbar')
  const tab = (name, label, ic, run) => h('button', { type: 'button', data: { tab: name }, testid: `tabbar-${name}`, onclick: (e) => run(e.currentTarget) },
    icon(ic), h('span', null, label), name === 'sessions' ? h('b', { class: 'bd', testid: 'tabbar-needs', hidden: true }) : null)
  bar.append(
    tab('sessions', 'Sessions', 'list', () => { closeOverlay(); set({ page: null, view: 'sessions' }) }),
    tab('schedules', 'Schedules', 'clock', () => openView('schedules')),
    tab('spend', 'Spend', 'bars', openSpend),
    tab('skills', 'Skills', 'star', () => openView('skills')),
    tab('more', 'More', 'more', (b) => more(b, true)))
  // escape leaves the draft's screen, once nothing stands over it
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || e.defaultPrevented || !isMobile() || !state.sessionDraft || overlayOpen() || document.querySelector('.mpick, .menu')) return
    e.preventDefault()
    cancelDraft()
  })
  on(['view', 'page', 'sessionDraft', 'sel'], apply)
  on(['view'], layer)
  on(['view'], address)
  on(['workspace'], count)
  window.addEventListener('resize', () => { place(); apply(); layer() })
  place()
  apply()
  layer()
}

// place moves the session's head into the session screen's bar on a phone,
// and puts it back where the desktop draws it when the window widens.
let home = null
function place () {
  const head = $('#head')
  home ||= [head.parentNode, head.nextSibling]
  const bar = $('#msession')
  if (isMobile()) {
    if (head.parentNode !== bar) bar.append(head)
  } else if (head.parentNode === bar) {
    home[0].insertBefore(head, home[1])
  }
}

// On a phone the sessions are the root, and a session's screen sits on them as
// one layer (back.js): back from it returns to the sessions, and back from
// the sessions leaves the page.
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
// session alone (#FF-001), the terminal names itself.
function address () {
  if (!isMobile() || !state.sel) return
  if (state.view === 'thread') writeHash(state.sel, null)
  else if (state.view === 'panel') writeHash(state.sel, state.tab)
}

function apply () {
  // back from a new session's screen leaves it: the draft goes with it
  if (isMobile() && state.view === 'sessions' && state.sessionDraft && !state.sel) { cancelDraft(); return }
  const app = $('#app')
  app.dataset.view = state.view
  app.classList.toggle('drafting', !!state.sessionDraft && !state.sel)
  app.classList.toggle('on-page', !!state.page?.startsWith('view:'))
  const v = state.page?.startsWith('view:') ? state.page.slice(5) : null
  const cur = state.page === 'spend' ? 'spend' : v ? ([...$('#tabbar').children].some(b => b.dataset.tab === v) ? v : 'more') : 'sessions'
  for (const b of $('#tabbar').children) {
    b.classList.toggle('on', b.dataset.tab === cur)
    if (b.dataset.tab === cur) b.setAttribute('aria-current', 'page'); else b.removeAttribute('aria-current')
  }
  if (isMobile() && state.view === 'thread') {
    const sc = $('#thread')
    requestAnimationFrame(() => { sc.scrollTop = sc.scrollHeight })
  }
}

function count () {
  const el = $('#tabbar .bd')
  if (!el) return
  const n = state.workspace?.counts?.needs || 0
  el.textContent = String(n)
  el.hidden = !n
}
