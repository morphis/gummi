// app.js — the page's entry. It asks who this browser is (GET /api/identity)
// and shows either the pairing form or the workspace; for the workspace it wires
// the modules together, loads the rows and the session the address names, and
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
import { initRail, toggleRail, visibleIds, openFilter, openMoreFrom } from './rail.js?v=__ASSET_V__'
import { initHead } from './head.js?v=__ASSET_V__'
import { initThread } from './thread.js?v=__ASSET_V__'
import { initDecision } from './decision.js?v=__ASSET_V__'
import { initTodoPanel } from './todopanel.js?v=__ASSET_V__'
import { initComposer } from './composer.js?v=__ASSET_V__'
import { initSession, newSession } from './session.js?v=__ASSET_V__'
import { initPanel, setTab, togglePanel } from './panel.js?v=__ASSET_V__'
import { initSpend, openSpend } from './spend.js?v=__ASSET_V__'
import { initChannels, openChannel, openNewChannel, refreshChannel, refreshChannelThread } from './channels.js?v=__ASSET_V__'
import { initMobile } from './mobile.js?v=__ASSET_V__'
import { initKeys } from './keys.js?v=__ASSET_V__'
import { palette, keysHelp } from './palette.js?v=__ASSET_V__'
import { showPair, showPending } from './pair.js?v=__ASSET_V__'
import { initApprovals } from './approvals.js?v=__ASSET_V__'
import { h } from './dom.js?v=__ASSET_V__'
import {
  initSelection, loadWorkspace, select, refresh, refreshAll, loadLive, pushLive, setStream, nextNeeding, nextRunning, step
} from './selection.js?v=__ASSET_V__'
import { registerWorker, openPush } from './push.js?v=__ASSET_V__'
import { openCache, forgetAll } from './threadcache.js?v=__ASSET_V__'
import './views/index.js?v=__ASSET_V__'

let started = false

async function boot () {
  initTheme()
  initViewport()
  initBack()
  let identity
  try {
    identity = await get('/api/identity')
  } catch (err) {
    $('#boot').textContent = `The workspace did not answer: ${err.message}`
    return
  }
  set({ identity })
  $('#boot').hidden = true
  if (identity.approval === 'pending') {
    // paired, but not let in yet: the wait, until a paired page answers
    $('#app').hidden = true
    showPending(identity, () => { $('#pair').hidden = true; boot() })
    return
  }
  if (!identity.authed && !identity.openAccess) {
    // a browser asked to pair again keeps nothing it was shown before
    forgetAll()
    $('#app').hidden = true
    showPair(identity, () => { $('#pair').hidden = true; boot() })
    return
  }
  $('#pair').hidden = true
  $('#app').hidden = false
  startWorkspace()
}

function focusComposer () {
  if (isMobile()) set({ view: 'thread' })
  $('#composer-input').focus()
}

// focusFilter puts the caret in the rail's filter, opening the rail when
// it is folded and a phone's sessions list when it is behind a session.
function focusFilter () {
  if (isMobile()) set({ view: 'sessions' })
  else if ($('#app').classList.contains('rail-compact')) set({ railManual: false })
  openFilter()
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

async function startWorkspace () {
  if (started) return
  started = true
  openCache(`${state.identity?.host || ''}/${state.identity?.repo || ''}`)
  const ctx = {
    select: (id, o) => { set({ page: null }); return select(id, o) },
    setTab,
    togglePanel,
    refresh,
    refreshWorkspace: () => loadWorkspace(),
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
    refreshWorkspace: loadWorkspace
  }))
  // the palette opens what the rail's foot does, besides the sessions and views
  const openPalette = () => palette(ctx.select, [
    { id: 'draft', label: 'Start a session', run: newSession },
    { id: 'spend', label: 'Spend', run: openSpend },
    { id: 'keys', label: 'Keyboard shortcuts', run: keysHelp },
    { id: 'push', label: 'Notifications on this device', run: openPush }
  ])
  initTop({ nextNeeding: () => nextNeeding(toast), nextRunning: () => nextRunning(toast), palette: openPalette, toggleRail })
  initRail({ select: ctx.select, unpair, newSession, palette: openPalette, openChannel, openNewChannel })
  initHead(ctx)
  initThread(ctx)
  initDecision(ctx)
  initTodoPanel()
  initComposer(ctx)
  initSession(ctx)
  initPanel(ctx)
  initSpend(ctx)
  initChannels(ctx)
  initMobile({ more: openMoreFrom })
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
    focusFilter,
    openSpend,
    newSession: () => newSession()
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
  // a session opened before the workspace's first read answered was read before
  // the id the stream would resume from: that first stream resyncs
  let early = false
  onRoute(async ({ id, tab }) => {
    routed = true
    if (!state.workspace) early = true
    if (location.hash === '#spend') { openSpend(); return }
    if (location.hash === '#channel/new') { openNewChannel(); return }
    if (location.hash.startsWith('#channel/')) {
      const slug = decodeURIComponent(location.hash.slice('#channel/'.length))
      if (slug) { openChannel(slug); return }
    }
    if (!id) return
    // a hash naming a session the workspace does not hold (once asked again: a
    // session made a moment ago may not have reached this page yet) says so,
    // as a fresh load does, and leaves the open session open
    if (state.workspace && !rows().some(r => r.id === id)) {
      await loadWorkspace()
      if (!rows().some(r => r.id === id)) {
        toast(`${ref(id)} is not in this workspace`)
        restoreHash()
        return
      }
    }
    // on a phone's sessions a link to the session already picked (a boot's
    // pick, kept out of the address) still opens its screen
    const opens = isMobile() && state.view === 'sessions'
    // a link naming the tab already waiting behind a closed surface still opens it
    const closed = !!tab && !isMobile() && state.rightHidden
    if (id !== state.sel || (tab && tab !== state.tab) || opens || closed) select(id, { tab })
  }, () => ({ id: state.sel, tab: shownTab() }))
  await loadWorkspace()
  if (routed && state.sel) { startFocus(); offerFirstRun(); return connectEvents(early) }
  if (location.hash === '#spend') setTimeout(openSpend, 0)
  if (location.hash === '#channel/new') setTimeout(openNewChannel, 0)
  else if (location.hash.startsWith('#channel/')) {
    const slug = decodeURIComponent(location.hash.slice('#channel/'.length))
    if (slug) setTimeout(() => openChannel(slug), 0)
  }
  const route = parse()
  if (route.tab) set({ tab: route.tab })
  const first = (route.id && rows().some(r => r.id === route.id) && route.id) ||
    rows().find(r => r.status === 'needs')?.id || rows()[0]?.id
  if (route.id && first !== route.id) toast(`${ref(route.id)} is not in this workspace`)
  const tab = route.id === first ? route.tab : null
  // a phone opens on the sessions; only a route that names the session actually
  // shown (a deep link) moves to its screen — a plain open, and a deep
  // link naming an id that is not in this workspace, stay there
  const view = !!(route.id && first === route.id)
  // the session a phone's plain open picked is not in the address: written
  // there, a reload of the sessions would read it as a deep link and open it.
  // select leaves it out, and a hash that named a session not in this workspace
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

// offerFirstRun shows the first-run setup when the workspace says it is still
// pending (the start that seeded config.yaml). The page decides nothing:
// it draws what GET /api/firstrun gives.
async function offerFirstRun () {
  try {
    const wizard = await get('/api/firstrun')
    if (wizard.pending && !state.page) openView('firstrun', { wizard })
  } catch (err) {
    console.error(err)
  }
}

// startFocus puts a keyboard's start at the top of the workspace: with nothing
// focused, the first Tab would start from wherever the first draw left the
// browser's starting point (the rail, past the selected session) and skip the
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
    workspace: () => loadWorkspace(),
    // a session that is gone has nothing to refetch: the workspace change that
    // comes with it moves the page off it (initSelection)
    session: (c) => {
      if (c.id === state.sel && !c.gone) refresh(c.id)
      if (state.page === 'channel' && !c.gone) {
        if (c.id === state.channelThread) refreshChannelThread(c.id)
        if (state.channelData?.threads?.some(t => t.sessionId === c.id)) refreshChannel(state.channel)
      }
    },
    channel: (c) => {
      if (state.page === 'channel' && c.id === state.channel) {
        if (c.gone) set({ page: null, channel: null, channelSide: null, channelThread: null })
        else refreshChannel(c.id)
      }
    },
    hello: (c) => setStream(c.stream),
    // a live change for the session this page told the stream it shows
    // carries the block; any other is word to fetch it
    live: (c) => {
      if (c.id === state.sel && !c.gone && state.gone !== c.id) c.live ? pushLive(c.id, c.live) : loadLive(c.id)
      if (state.page === 'channel' && c.id === state.channelThread && !c.gone) refreshChannelThread(c.id)
    },
    toast: (c) => toast(c.text, { err: c.err }),
    viewers: (c) => set({ viewers: c.viewers || [] }),
    resync: () => refreshAll()
  }, { resync })
}

boot()
