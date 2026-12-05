// app.js — the page's entry. It asks who this browser is (GET /api/session)
// and shows either the pairing form or the board; for the board it wires
// the modules together, loads the rows and the card the address names, and
// opens the event stream that keeps them current.

import { $, isMobile, ref } from './dom.js?v=__ASSET_V__'
import { get, post, setUnauthorizedHandler, setReadHandlers } from './api.js?v=__ASSET_V__'
import { set, state, rows, on, shownTab } from './store.js?v=__ASSET_V__'
import { connect, close as closeEvents } from './events.js?v=__ASSET_V__'
import { parse, onRoute, restore as restoreHash, clear as clearHash } from './router.js?v=__ASSET_V__'
import { initTheme } from './theme.js?v=__ASSET_V__'
import { initViewport } from './viewport.js?v=__ASSET_V__'
import { initBack } from './back.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { setViewContext, openModal, closeOverlay, openView } from './views.js?v=__ASSET_V__'
import { onEvent } from './events.js?v=__ASSET_V__'
import * as api from './api.js?v=__ASSET_V__'
import { initTop } from './top.js?v=__ASSET_V__'
import { initRail, toggleRail, visibleIds } from './rail.js?v=__ASSET_V__'
import { initHead } from './head.js?v=__ASSET_V__'
import { initThread, jumpToStage } from './thread.js?v=__ASSET_V__'
import { initDecision } from './decision.js?v=__ASSET_V__'
import { initComposer } from './composer.js?v=__ASSET_V__'
import { initSession, newSession } from './session.js?v=__ASSET_V__'
import { initPanel, setTab, togglePanel } from './panel.js?v=__ASSET_V__'
import { initMobile } from './mobile.js?v=__ASSET_V__'
import { initKeys } from './keys.js?v=__ASSET_V__'
import { palette, keysHelp } from './palette.js?v=__ASSET_V__'
import { showPair, showPending } from './pair.js?v=__ASSET_V__'
import { initApprovals } from './approvals.js?v=__ASSET_V__'
import { h } from './dom.js?v=__ASSET_V__'
import {
  initSelection, loadBoard, select, refresh, refreshAll, loadLive, pushLive, setStream, nextNeeding, nextRunning, step
} from './selection.js?v=__ASSET_V__'
import { registerWorker, openPush } from './push.js?v=__ASSET_V__'
import { openCache, forgetAll } from './threadcache.js?v=__ASSET_V__'
import './views/index.js?v=__ASSET_V__'

let started = false

async function boot () {
  initTheme()
  initViewport()
  initBack()
  let session
  try {
    session = await get('/api/session')
  } catch (err) {
    $('#boot').textContent = `The board did not answer: ${err.message}`
    return
  }
  set({ session })
  $('#boot').hidden = true
  if (session.approval === 'pending') {
    // paired, but not let in yet: the wait, until a paired page answers
    $('#app').hidden = true
    showPending(session, () => { $('#pair').hidden = true; boot() })
    return
  }
  if (!session.authed && !session.openAccess) {
    // a browser asked to pair again keeps nothing it was shown before
    forgetAll()
    $('#app').hidden = true
    showPair(session, () => { $('#pair').hidden = true; boot() })
    return
  }
  $('#pair').hidden = true
  $('#app').hidden = false
  startBoard()
}

function focusComposer () {
  if (isMobile()) set({ view: 'thread' })
  $('#composer-input').focus()
}

// focusFilter puts the caret in the rail's filter, opening the rail when
// it is folded and a phone's cards list when it is behind a card.
function focusFilter () {
  if (isMobile()) set({ view: 'cards' })
  else if ($('#app').classList.contains('rail-compact')) set({ railManual: false })
  const box = $('#filter')
  box.focus()
  box.select()
}

async function unpair () {
  openModal({
    title: 'Unpair this browser',
    testid: 'unpair-dialog',
    body: h('p', null, 'This browser forgets its device token. Pairing again needs a new code from the terminal running gummi web.'),
    actions: [
      { label: 'Cancel' },
      {
        label: 'Unpair',
        danger: true,
        primary: true,
        testid: 'unpair-confirm',
        onClick: async () => {
          try { await post('/api/unpair', {}) } catch (err) { toast(err.message, { err: true }); return false }
          forgetAll()
          closeEvents()
          location.hash = ''
          location.reload()
        }
      }
    ]
  })
}

async function startBoard () {
  if (started) return
  started = true
  openCache(`${state.session?.host || ''}/${state.session?.repo || ''}`)
  const ctx = {
    select: (id, o) => select(id, o),
    setTab,
    togglePanel,
    jumpToStage,
    refresh,
    refreshBoard: () => loadBoard(),
    clearComposer: () => {}
  }
  setViewContext(() => ({
    api,
    select: ctx.select,
    toast,
    state,
    onStore: on,
    onEvent,
    openModal,
    refreshBoard: loadBoard
  }))
  // the palette opens what the rail's foot does, besides the cards and views
  const openPalette = () => palette(ctx.select, [
    { id: 'newsession', label: 'New session', run: newSession },
    { id: 'push', label: 'Notifications on this device', run: openPush }
  ])
  initTop({ nextNeeding: () => nextNeeding(toast), nextRunning: () => nextRunning(toast), palette: openPalette, keysHelp, toggleRail })
  initRail({ select: ctx.select, unpair, newSession })
  initHead(ctx)
  initThread()
  initDecision(ctx)
  initComposer(ctx)
  initSession(ctx)
  initPanel(ctx)
  initMobile()
  initSelection()
  initApprovals()
  registerWorker()
  initKeys({
    palette: openPalette,
    keysHelp,
    step: (d) => step(d, visibleIds()),
    nextNeeding: () => nextNeeding(toast),
    setTab,
    toggleRail,
    togglePanel,
    focusComposer,
    focusFilter
  })
  setUnauthorizedHandler(() => { forgetAll(); closeEvents(); closeOverlay(); location.reload() })
  // a read that failed is asked again, everything the page shows, until
  // one goes through: the event that asked for it will not come twice
  let again = 0
  let wait = 1000
  let missedAt = 0
  setReadHandlers({
    missed: () => {
      missedAt = Date.now()
      if (again) return
      again = setTimeout(() => { again = 0; refreshAll() }, wait)
      wait = Math.min(wait * 2, 15000)
    },
    // the backoff starts over once reads have gone through for a while
    ok: () => { if (!again && Date.now() - missedAt > 20000) wait = 1000 }
  })

  let routed = false
  // a card opened before the board's first read answered was read before
  // the id the stream would resume from: that first stream resyncs
  let early = false
  onRoute(async ({ id, tab }) => {
    routed = true
    if (!state.board) early = true
    if (!id) return
    // a hash naming a card the board does not hold (once asked again: a
    // card made a moment ago may not have reached this page yet) says so,
    // as a fresh load does, and leaves the open card open
    if (state.board && !rows().some(r => r.id === id)) {
      await loadBoard()
      if (!rows().some(r => r.id === id)) {
        toast(`${ref(id)} is not on this board`)
        restoreHash()
        return
      }
    }
    // on a phone's cards a link to the card already picked (a boot's
    // pick, kept out of the address) still opens its screen
    const opens = isMobile() && state.view === 'cards'
    // a link naming the tab already waiting behind a closed surface still opens it
    const closed = !!tab && !isMobile() && state.rightHidden
    if (id !== state.sel || (tab && tab !== state.tab) || opens || closed) select(id, { tab })
  }, () => ({ id: state.sel, tab: shownTab() }))
  await loadBoard()
  if (routed && state.sel) { startFocus(); offerFirstRun(); return connectEvents(early) }
  const route = parse()
  if (route.tab) set({ tab: route.tab })
  const first = (route.id && rows().some(r => r.id === route.id) && route.id) ||
    rows().find(r => r.status === 'needs')?.id || rows()[0]?.id
  if (route.id && first !== route.id) toast(`${ref(route.id)} is not on this board`)
  const tab = route.id === first ? route.tab : null
  // a phone opens on the cards; only a route that names the card actually
  // shown (a deep link) moves to its screen — a plain open, and a deep
  // link naming an id that is not on this board, stay there
  const view = !!(route.id && first === route.id)
  // the card a phone's plain open picked is not in the address: written
  // there, a reload of the cards would read it as a deep link and open it.
  // select leaves it out, and a hash that named a card not on this board
  // is taken off in the same task, so a link arriving meanwhile is never
  // mistaken for the address already showing
  const named = !(isMobile() && !view)
  const picking = first ? select(first, { tab, view, named }) : null
  if (!named) clearHash()
  await picking
  startFocus()
  offerFirstRun()

  connectEvents()
}

// offerFirstRun shows the first-run setup when the board says it is still
// pending (the start that seeded config.yaml). The page decides nothing:
// it draws what GET /api/firstrun gives.
async function offerFirstRun () {
  try {
    const wizard = await get('/api/firstrun')
    if (wizard.pending) openView('firstrun', { wizard })
  } catch (err) {
    console.error(err)
  }
}

// startFocus puts a keyboard's start at the top of the board: with nothing
// focused, the first Tab would start from wherever the first draw left the
// browser's starting point (the rail, past the selected card) and skip the
// skip link and the top bar.
function startFocus () {
  const a = document.activeElement
  if (a && a !== document.body) return
  const app = $('#app')
  app.tabIndex = -1
  app.focus({ preventScroll: true })
}

function connectEvents (resync = false) {
  connect({
    board: () => loadBoard(),
    // a card that is gone has nothing to refetch: the board change that
    // comes with it moves the page off it (initSelection)
    card: (c) => { if (c.id === state.sel && !c.gone) refresh(c.id) },
    hello: (c) => setStream(c.stream),
    // a live change for the card this page told the stream it shows
    // carries the block; any other is word to fetch it
    live: (c) => { if (c.id === state.sel) c.live ? pushLive(c.id, c.live) : loadLive(c.id) },
    toast: (c) => toast(c.text, { err: c.err }),
    viewers: (c) => set({ viewers: c.viewers || [] }),
    resync: () => refreshAll()
  }, { resync })
}

boot()
