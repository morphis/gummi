// channels.js — Slack-like channels for parallel agent threads (DESIGN §34).
// Uses persistent DOM shells for the channel stream and thread sidebar so live
// SSE updates and mobile virtual-keyboard resizes NEVER destroy the focused
// composer <textarea> or reset the user's scroll position.

import { $, h, clear, ago, isMobile, ref, storage, icon, modelName } from './dom.js?v=__ASSET_V__'
import { makeHandle, bindSplitter } from './splitter.js?v=__ASSET_V__'
import { get, post, patch, del, sessionPath, uploadAttachment, attachmentURL } from './api.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { markdown } from './markdown.js?v=__ASSET_V__'
import { openModelPicker, openEffortPicker, closePop, popKind, pairField } from './modelpick.js?v=__ASSET_V__'
import { isRecommended, plainLabel, answerBody } from './question.js?v=__ASSET_V__'
import { bindTranscribe, isDictating } from './transcribe.js?v=__ASSET_V__'

let ctx = {}
let formCatalog = null
let threadFilter = 'all' // all | needs | running
let draftModel = { backend: '', model: '', effort: '' }
let loadSeq = 0
let threadSeq = 0
let lastMobile = isMobile()
let sideSync = () => {}
const planFolds = new Map() // '<sessionId>:<planIdx>' -> expanded boolean

const CH_SIDE_W_MIN = 280
const CH_SIDE_W_MAX = 720

function sideBounds () {
  const chview = $('#chview')
  const avail = chview ? Math.round(chview.getBoundingClientRect().width) : 0
  const room = avail > 0 ? avail - 320 : window.innerWidth - 320
  return [CH_SIDE_W_MIN, Math.max(CH_SIDE_W_MIN, Math.min(CH_SIDE_W_MAX, room))]
}

function applySideW () {
  const chview = $('#chview')
  if (!chview) return
  const saved = isMobile() ? null : storage.get('chSideW', null)
  if (saved == null) { chview.style.removeProperty('--ch-side-w'); return }
  const [min, max] = sideBounds()
  chview.style.setProperty('--ch-side-w', Math.min(Math.max(saved, min), max) + 'px')
}

function mountSide (root, el) {
  if (!root || !el) return
  if (dom.sideEl) dom.sideEl.remove()
  dom.sideEl = el
  applySideW()
  const handle = makeHandle({ label: 'Resize the channel sidebar', testid: 'side-resizer', edge: 'left' })
  el.prepend(handle)
  root.append(el)
  const s = bindSplitter(handle, el, {
    side: 'left',
    bounds: sideBounds,
    apply: (w) => { storage.set('chSideW', w); applySideW() },
    reset: () => { storage.set('chSideW', null); applySideW() }
  })
  sideSync = s.sync
}

// Persistent mounted DOM references so data updates patch content in-place
// without tearing down focused inputs or scroll containers.
const dom = {
  mode: '', // '' | 'new' | 'channel'
  channelId: '',
  // Channel center shell
  center: null,
  headTitle: null,
  headTopic: null,
  btnCatchup: null,
  btnThreads: null,
  btnInfo: null,
  infoPool: null,
  stream: null,
  toBottom: null,
  composerInput: null,
  composerComplete: null,
  composerSend: null,
  channelTranscribe: null,
  channelUpdateControls: null,
  // Right sidebar container & persistent thread shell
  sideMode: '', // '' | 'thread' | 'threads' | 'info'
  sideThreadId: '',
  sideEl: null,
  threadTitleSub: null,
  threadStream: null,
  threadToBottom: null,
  threadObjective: null,
  threadWorking: null,
  threadInput: null,
  threadComplete: null,
  threadSend: null,
  threadHint: null,
  threadTranscribe: null,
  threadUpdateControls: null,
  // Threads list container (inside sideEl when sideMode === 'threads')
  threadsList: null,
  threadsSub: null,
  threadsFilterBar: null
}

function autoGrow (ta) {
  if (!ta) return
  ta.style.height = 'auto'
  ta.style.height = Math.min(ta.scrollHeight, 160) + 'px'
}

function isNearBottom (el, threshold = 64) {
  if (!el) return true
  return (el.scrollHeight - el.scrollTop - el.clientHeight) <= threshold
}

function scrollToBottom (el, smooth = false) {
  if (!el) return
  el.dataset.pinBottom = '1'
  try {
    el.scrollTo({ top: el.scrollHeight, behavior: smooth ? 'smooth' : 'auto' })
  } catch {
    el.scrollTop = el.scrollHeight
  }
}

const COMPLETE_GROUPS = { channel: 'Channel', session: 'Session', project: 'Project', agent: 'Agent' }

const CHANNEL_AGENT_MENTIONS = [
  { text: '@agent ', detail: "Start a thread with the channel's default agent", group: 'agent' },
  { text: '@claude ', detail: 'Start a thread with Claude', group: 'agent' },
  { text: '@codex ', detail: 'Start a thread with Codex', group: 'agent' },
  { text: '@opencode ', detail: 'Start a thread with OpenCode', group: 'agent' },
  { text: '@agy ', detail: 'Start a thread with Antigravity', group: 'agent' },
  { text: '@copilot ', detail: 'Start a thread with Copilot', group: 'agent' }
]

const CHANNEL_SLASH_COMMANDS = [
  { text: '/objective ', detail: "Start a thread with an autonomous objective: /objective [--check 'cmd'] <goal>", group: 'channel' }
]

function channelComposerCompletions (draft) {
  const trimmedLeft = draft.replace(/^[ \t\n]+/, '')
  if (/^\/\S*$/.test(trimmedLeft)) {
    const low = trimmedLeft.toLowerCase()
    return CHANNEL_SLASH_COMMANDS.filter(c => c.text.toLowerCase().startsWith(low))
  }
  const mentionSlash = trimmedLeft.match(/^(@(?:agent|claude|codex|opencode|agy|antigravity|copilot)[\s:,.;!?]+)(\/\S*)$/i)
  if (mentionSlash) {
    const prefix = mentionSlash[1]
    const low = mentionSlash[2].toLowerCase()
    return CHANNEL_SLASH_COMMANDS
      .filter(c => c.text.toLowerCase().startsWith(low))
      .map(c => ({ ...c, label: c.text.trim(), text: prefix + c.text }))
  }
  const mentionMatch = draft.match(/(?:^|\s)(@\S*)$/)
  if (mentionMatch) {
    const low = mentionMatch[1].toLowerCase()
    return CHANNEL_AGENT_MENTIONS.filter(c => c.text.toLowerCase().startsWith(low))
  }
  return []
}

// attachComposerCompletion wires an inline completion tray above a channel
// textarea, matching direct-session composer.js keybindings (Tab to accept,
// ArrowUp/ArrowDown to pick, Esc to dismiss).
function attachComposerCompletion (input, box, { fetch, apply, localFilter }) {
  let offered = []
  let pick = 0
  let timer = 0
  let reqSeq = 0

  const render = () => {
    if (pick >= offered.length) pick = 0
    clear(box)
    box.hidden = offered.length === 0
    if (!offered.length) return
    offered.forEach((o, i) => {
      if (COMPLETE_GROUPS[o.group] && o.group !== offered[i - 1]?.group) {
        box.append(h('div', { class: box.classList.contains('complete') ? 'cgroup' : 'ch-cgroup', 'aria-hidden': 'true' }, COMPLETE_GROUPS[o.group]))
      }
      const btn = h('button', {
        type: 'button',
        role: 'option',
        'aria-selected': String(i === pick),
        tabindex: '-1',
        onmousedown: (e) => e.preventDefault(),
        onclick: () => accept(o)
      }, h('b', null, (o.label || o.text).trim()), o.detail ? h('span', null, o.detail) : null)
      box.append(btn)
      if (i === pick) btn.scrollIntoView?.({ block: 'nearest' })
    })
  }

  const dismiss = () => {
    clearTimeout(timer)
    reqSeq++
    offered = []
    pick = 0
    render()
  }

  const accept = (c) => {
    if (!c) return
    const next = apply ? apply(input.value, c) : c.text
    input.value = next
    autoGrow(input)
    offered = []
    pick = 0
    render()
    input.focus()
    input.setSelectionRange?.(next.length, next.length)
    trigger(true)
  }

  const trigger = (immediate = false) => {
    const val = input.value
    clearTimeout(timer)
    if (localFilter) {
      offered = localFilter(val, offered)
      render()
    }
    const run = async () => {
      const seq = ++reqSeq
      try {
        const list = await fetch(val)
        if (seq !== reqSeq || input.value !== val) return
        offered = Array.isArray(list) ? list : []
        pick = 0
        render()
      } catch {
        if (seq !== reqSeq) return
        offered = []
        render()
      }
    }
    if (immediate) run()
    else timer = setTimeout(run, 70)
  }

  input.addEventListener('input', () => trigger(false))
  input.addEventListener('keydown', (e) => {
    if (!offered.length || box.hidden) return
    if (e.key === 'Tab' && !e.shiftKey) {
      e.preventDefault()
      accept(offered[pick])
      return
    }
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      e.preventDefault()
      pick = (pick + (e.key === 'ArrowDown' ? 1 : -1) + offered.length) % offered.length
      render()
      return
    }
    if (e.key === 'Escape') {
      e.preventDefault()
      dismiss()
    }
  })

  return { dismiss, trigger }
}

export function initChannels (c) {
  ctx = c
  on(['page', 'channel', 'channelSide', 'channelThread'], syncLayout)
  on(['channelData'], updateChannelContent)
  on(['channelThreadData'], updateThreadContent)
  on(['conn'], () => {
    if (dom.mode === 'channel') dom.channelUpdateControls?.()
    if (dom.sideMode === 'thread') dom.threadUpdateControls?.()
  })

  on(['page', 'channel'], () => {
    const active = state.page === 'channel'
    $('#app').classList.toggle('on-channel', active)
    $('#chview').hidden = !active
    if (!active) return
    if (state.channel === '__new__') {
      syncHash('#channel/new')
      return
    }
    if (state.channel) {
      syncHash(`#channel/${encodeURIComponent(state.channel)}`)
      loadChannel(state.channel)
    }
  })

  on(['channelThread'], () => {
    if (state.page === 'channel' && state.channelThread) {
      loadThread(state.channelThread)
    }
  })

  // CRITICAL FOR MOBILE: only re-sync layout when crossing the 760px
  // mobile/desktop breakpoint — NEVER on vertical virtual-keyboard resizes!
  window.addEventListener('resize', () => {
    const nowMobile = isMobile()
    if (nowMobile !== lastMobile) {
      lastMobile = nowMobile
      if (state.page === 'channel') {
        syncMobilePaneVisibility()
        if (dom.mode === 'channel') dom.channelUpdateControls?.()
        if (dom.sideMode === 'thread') dom.threadUpdateControls?.()
      }
    }
    if (!nowMobile && state.page === 'channel' && dom.sideEl) {
      applySideW()
      sideSync()
    }
  })
}

function syncHash (next) {
  if (location.hash === next) return
  try { history.replaceState(history.state, '', next) } catch { location.hash = next }
}

export function openChannel (id, opts = {}) {
  draftModel = { backend: '', model: '', effort: '' }
  set({
    page: 'channel',
    channel: id,
    channelSide: opts.side || null,
    channelThread: opts.thread || null,
    channelThreadData: opts.thread ? state.channelThreadData : null,
    sessionDraft: null
  })
}

export function openNewChannel () {
  set({
    page: 'channel',
    channel: '__new__',
    channelSide: null,
    channelThread: null,
    sessionDraft: null
  })
}

export async function refreshChannel (id = state.channel) {
  if (state.page !== 'channel' || !id || id === '__new__') return
  await loadChannel(id)
}

export async function refreshChannelThread (sid = state.channelThread) {
  if (state.page !== 'channel' || !sid || sid !== state.channelThread) return
  await loadThread(sid)
}

async function ensureCatalog () {
  if (formCatalog) return formCatalog
  try {
    formCatalog = await get('/api/form')
  } catch {
    formCatalog = { models: null }
  }
  return formCatalog
}

async function loadChannel (id) {
  const seq = ++loadSeq
  try {
    const data = await get(`/api/channels/${encodeURIComponent(id)}`)
    if (seq !== loadSeq || state.channel !== id) return
    set({ channelData: data })
    if (state.channelThread && data.threads?.some(t => t.sessionId === state.channelThread)) {
      loadThread(state.channelThread)
    }
  } catch (err) {
    if (seq !== loadSeq) return
    toast(err.message, { err: true })
  }
}

async function loadThread (sid) {
  const seq = ++threadSeq
  try {
    const [session, thread, live] = await Promise.all([
      get(sessionPath(sid)),
      get(sessionPath(sid, '/thread')),
      get(sessionPath(sid, '/live')).catch(() => null)
    ])
    if (seq !== threadSeq || state.channelThread !== sid) return
    set({ channelThreadData: { session, thread, live } })
  } catch (err) {
    if (seq !== threadSeq) return
    toast(err.message, { err: true })
  }
}

function initials (name) {
  const parts = String(name || '?').trim().split(/\s+/).filter(Boolean)
  if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase()
  return String(name || '?').slice(0, 2).toUpperCase()
}

function fmtClock (iso) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })
}

function fmtMoney (cents) {
  return `$${(Number(cents || 0) / 100).toFixed(2)}`
}

function formatBody (text) {
  const frag = document.createDocumentFragment()
  const lines = String(text || '').split('\n')
  lines.forEach((line, idx) => {
    if (idx > 0) frag.append(document.createElement('br'))
    const parts = line.split(/(@(?:agent|claude|codex|opencode|agy|antigravity|copilot)\b)/gi)
    for (const p of parts) {
      if (/^@(?:agent|claude|codex|opencode|agy|antigravity|copilot)$/i.test(p)) {
        frag.append(h('span', { class: 'ch-mention' }, p))
      } else if (p) {
        frag.append(document.createTextNode(p))
      }
    }
  })
  return frag
}

function resetMounted () {
  dom.channelTranscribe?.destroy()
  dom.channelTranscribe = null
  dom.channelUpdateControls = null
  dom.threadTranscribe?.destroy()
  dom.threadTranscribe = null
  dom.threadUpdateControls = null
  closePop()
  dom.mode = ''
  dom.channelId = ''
  dom.center = null
  dom.sideMode = ''
  dom.sideThreadId = ''
  dom.sideEl = null
}

// syncLayout mounts or switches top-level shells ONLY when navigation changes
// (channel switched, new-channel opened, sidebar opened/closed/switched).
// Data updates NEVER call syncLayout to rebuild existing composers.
function syncLayout () {
  const root = $('#chview')
  if (!root || state.page !== 'channel') return

  if (state.channel === '__new__') {
    if (dom.mode !== 'new') {
      clear(root)
      resetMounted()
      dom.mode = 'new'
      root.append(buildNewChannelPage())
    }
    return
  }

  // Mount persistent channel center shell once per channel ID
  if (dom.mode !== 'channel' || dom.channelId !== state.channel) {
    clear(root)
    resetMounted()
    dom.mode = 'channel'
    dom.channelId = state.channel
    mountChannelShell(root, state.channel)
  }

  // Sync right sidebar (none | thread | threads | info)
  const wantSide = state.channelSide || ''
  const wantThread = wantSide === 'thread' ? (state.channelThread || '') : ''
  const sideChanged = dom.sideMode !== wantSide || (wantSide === 'thread' && dom.sideThreadId !== wantThread)

  if (sideChanged) {
    dom.threadTranscribe?.destroy()
    dom.threadTranscribe = null
    dom.threadUpdateControls = null
    closePop()
    if (dom.sideEl) {
      dom.sideEl.remove()
      dom.sideEl = null
    }
    dom.sideMode = wantSide
    dom.sideThreadId = wantThread
    dom.threadStream = null
    dom.threadInput = null
    dom.threadsList = null

    if (wantSide === 'thread' && wantThread) {
      mountSide(root, buildThreadShell(state.channel, wantThread))
    } else if (wantSide === 'threads') {
      mountSide(root, buildThreadsShell(state.channel))
    } else if (wantSide === 'catchup') {
      mountSide(root, buildCatchupSidebar(state.channel))
    } else if (wantSide === 'info') {
      const ch = state.channelData
      if (ch && ch.id === state.channel) {
        mountSide(root, buildInfoSidebar(ch))
      }
    }
  }

  syncHeaderButtons()
  syncMobilePaneVisibility()
  updateChannelContent()
  if (dom.sideMode === 'thread') updateThreadContent()
}

function syncMobilePaneVisibility () {
  if (dom.mode !== 'channel' || !dom.center) return
  const mobile = isMobile()
  const sideOpen = !!dom.sideEl
  dom.center.hidden = mobile && sideOpen
  if (dom.sideEl) dom.sideEl.hidden = false
}

function syncHeaderButtons () {
  if (!dom.btnThreads || !dom.btnInfo) return
  if (dom.btnCatchup) dom.btnCatchup.classList.toggle('ch-on', state.channelSide === 'catchup')
  dom.btnThreads.classList.toggle('ch-on', state.channelSide === 'threads')
  dom.btnInfo.classList.toggle('ch-on', state.channelSide === 'info')
}

function attachmentThumbs (refs) {
  if (!refs || !refs.length) return null
  return h('div', { class: 'thumbs' }, refs.map((raw) => {
    const r = typeof raw === 'string' ? { id: raw } : raw
    if (!r?.id) return null
    return h('a', { class: 'thumb', href: attachmentURL(r.id), target: '_blank', rel: 'noopener' },
      h('img', { src: attachmentURL(r.id), alt: r.name || 'attached image', loading: 'lazy' }))
  }))
}

function wireComposerAttachments (prefix, input) {
  let attachments = []
  const chips = h('div', { class: 'chips', testid: `${prefix}-chips`, hidden: true })
  const fileInput = h('input', {
    type: 'file',
    testid: `${prefix}-file`,
    accept: 'image/png,image/jpeg,image/gif,image/webp,image/svg+xml',
    multiple: true,
    hidden: true
  })
  const attachBtn = h('button', {
    class: 'attach',
    type: 'button',
    testid: `${prefix}-attach`,
    title: 'Attach an image',
    'aria-label': 'Attach an image',
    hidden: true
  }, icon('clip'))

  const renderChips = () => {
    clear(chips)
    chips.hidden = attachments.length === 0
    for (const a of attachments) {
      chips.append(h('span', { class: ['chip', a.error && 'err', a.pending && 'pending'] },
        a.pending ? 'Uploading…' : (a.error || a.name),
        h('button', {
          type: 'button',
          title: 'Remove',
          onclick: () => {
            attachments = attachments.filter((x) => x !== a)
            renderChips()
          }
        }, '×')))
    }
  }

  const addFiles = async (files) => {
    for (const file of files) {
      const chip = { id: null, name: file.name || 'image', mediaType: file.type, size: file.size, pending: true, error: null }
      attachments.push(chip)
      renderChips()
      try {
        const ref = await uploadAttachment(file)
        Object.assign(chip, ref, { pending: false })
      } catch (err) {
        chip.pending = false
        chip.error = (err.data && err.data.error) || err.message || 'upload failed'
      }
      renderChips()
    }
  }

  attachBtn.addEventListener('click', () => fileInput.click())
  fileInput.addEventListener('change', (e) => {
    const files = [...e.target.files]
    e.target.value = ''
    addFiles(files)
  })
  input.addEventListener('paste', (e) => {
    const files = [...(e.clipboardData?.items || [])]
      .filter((it) => it.kind === 'file' && it.type.startsWith('image/'))
      .map((it) => it.getAsFile())
      .filter(Boolean)
    if (files.length) { e.preventDefault(); addFiles(files) }
  })
  input.addEventListener('dragover', (e) => {
    if ([...(e.dataTransfer?.items || [])].some((it) => it.kind === 'file' && it.type.startsWith('image/'))) e.preventDefault()
  })
  input.addEventListener('drop', (e) => {
    const files = [...(e.dataTransfer?.files || [])].filter((f) => f.type.startsWith('image/'))
    if (files.length) { e.preventDefault(); addFiles(files) }
  })

  return {
    chips,
    fileInput,
    attachBtn,
    pending: () => attachments.some((a) => a.pending),
    hasError: () => attachments.some((a) => a.error),
    ids: () => attachments.map((a) => a.id).filter(Boolean),
    count: () => attachments.length,
    clear: () => { attachments = []; renderChips() }
  }
}

function channelTakesImages () {
  const ch = state.channelData
  const backend = draftModel.backend || ch?.defaultBackend || formCatalog?.models?.default?.backend || ''
  const a = (formCatalog?.models?.agents || []).find((x) => x.name === backend)
  return !!a?.images
}

function mountChannelShell (root, channelId) {
  dom.headTitle = h('h1', null, h('span', null, '#'), channelId)
  dom.headTopic = h('span', { class: 'ch-topic', hidden: true })
  dom.infoPool = h('span', { class: 'mono' }, '')
  dom.btnCatchup = h('button', {
    class: 'ch-hbtn',
    type: 'button',
    testid: 'channel-btn-catchup',
    onclick: () => set({ channelSide: state.channelSide === 'catchup' ? null : 'catchup' })
  }, 'Catch up')
  dom.btnThreads = h('button', {
    class: 'ch-hbtn',
    type: 'button',
    testid: 'channel-btn-threads',
    onclick: () => set({ channelSide: state.channelSide === 'threads' ? null : 'threads' })
  }, 'Threads')
  dom.btnInfo = h('button', {
    class: 'ch-hbtn',
    type: 'button',
    testid: 'channel-btn-info',
    onclick: () => set({ channelSide: state.channelSide === 'info' ? null : 'info' })
  }, 'Info', dom.infoPool)

  dom.stream = h('div', { class: 'ch-stream', testid: 'channel-stream' })
  dom.toBottom = h('button', {
    class: 'ch-to-bottom',
    type: 'button',
    title: 'Jump to latest',
    'aria-label': 'Jump to latest',
    hidden: true,
    onclick: () => scrollToBottom(dom.stream, true)
  }, '↓')
  dom.stream.addEventListener('scroll', () => {
    const near = isNearBottom(dom.stream, 100)
    dom.toBottom.hidden = near
    if (!near && dom.stream.dataset.pinBottom !== '1') return
    if (near) delete dom.stream.dataset.pinBottom
  }, { passive: true })
  dom.stream.addEventListener('wheel', () => { delete dom.stream.dataset.pinBottom }, { passive: true })
  dom.stream.addEventListener('touchstart', () => { delete dom.stream.dataset.pinBottom }, { passive: true })

  dom.composerInput = h('textarea', {
    rows: '1',
    testid: 'channel-composer-input',
    placeholder: isMobile() ? `Message #${channelId}…` : `Message #${channelId}  (@agent for a thread, /objective for a goal)`,
    oninput: () => {
      autoGrow(dom.composerInput)
      if (noteText) setNote('')
      updateChannelControls()
    }
  })
  dom.composerComplete = h('div', { class: 'complete', role: 'listbox', testid: 'channel-composer-complete', hidden: true })
  const composerAc = attachComposerCompletion(dom.composerInput, dom.composerComplete, {
    fetch: (val) => channelComposerCompletions(val),
    localFilter: (val) => channelComposerCompletions(val),
    apply: (val, c) => (c.text.startsWith('@') && !/\s/.test(c.text.trim())) ? val.replace(/@\S*$/, '') + c.text : c.text
  })

  let sending = false
  let modelKey = ''
  let noteText = ''

  const att = wireComposerAttachments('channel-composer', dom.composerInput)
  const partial = h('div', { class: 'partial-line', testid: 'channel-composer-partial', 'aria-live': 'polite', hidden: true })
  const modelSlot = h('span', { class: 'mslot', testid: 'channel-composer-model-slot' })
  const k = (t) => h('kbd', null, t)
  const hint = h('span', { class: 'enter', testid: 'channel-composer-hints' }, k('↵'), ' send · ', k('/'), ' commands · ', k('@'), ' agents')
  const micBtn = h('button', {
    class: 'mic',
    type: 'button',
    testid: 'channel-composer-mic',
    title: 'Dictate (Alt+M)',
    'aria-label': 'Dictate',
    hidden: true
  })
  dom.composerSend = h('button', {
    class: 'send',
    type: 'button',
    testid: 'channel-composer-send',
    title: 'Send',
    'aria-label': 'Send'
  }, icon('up'), h('span', { class: 'sr-only' }, 'Send'))
  const recBar = h('div', { class: 'rec-bar', testid: 'channel-composer-rec', hidden: true })
  const noteEl = h('div', { class: 'cnote', testid: 'channel-composer-note', role: 'status', hidden: true })

  const setNote = (text, tone = 'warn') => {
    noteText = text
    clear(noteEl)
    noteEl.hidden = !text
    noteEl.className = `cnote ${tone}`
    if (text) noteEl.append(text)
  }

  const effectiveChannelPair = () => {
    const ch = state.channelData
    const backend = draftModel.backend || ch?.defaultBackend || formCatalog?.models?.default?.backend || ''
    const model = draftModel.model || ch?.defaultModel || (backend === formCatalog?.models?.default?.backend ? (formCatalog?.models?.default?.model || '') : '')
    const effort = draftModel.effort || ch?.defaultEffort || ''
    return { backend, model, effort }
  }

  const openChannelModel = async (anchor) => {
    const cat = await ensureCatalog()
    if (!cat?.models) { toast('Model catalog unavailable'); return }
    const ch = state.channelData
    openModelPicker(anchor, {
      catalog: cat.models,
      current: {
        backend: draftModel.backend || ch?.defaultBackend || '',
        model: draftModel.model || ch?.defaultModel || ''
      },
      blank: { label: ch?.defaultModel ? `Channel default (${ch.defaultModel})` : 'Workspace default' },
      onPick: (backend, model) => {
        closePop()
        draftModel = { backend: backend || '', model: model || '', effort: '' }
        updateChannelControls()
      }
    })
  }

  const openChannelEffort = async (anchor) => {
    await ensureCatalog()
    const p = effectiveChannelPair()
    const info = threadEffortInfo(p)
    openEffortPicker(anchor, {
      levels: info.levels,
      current: p.effort || '',
      model: modelName(p.model) || p.backend || '',
      note: 'Reasoning effort for the new thread started from this message.',
      onPick: (effort) => {
        closePop()
        draftModel = { ...draftModel, effort: effort || '' }
        updateChannelControls()
      }
    })
  }

  const updateChannelControls = () => {
    att.attachBtn.hidden = !channelTakesImages()
    dom.composerInput.placeholder = isMobile()
      ? `Message #${channelId}…`
      : `Message #${channelId}  (@agent for a thread, /objective for a goal)`
    dom.composerSend.disabled = state.conn !== 'live' || sending

    const p = effectiveChannelPair()
    const eff = threadEffortInfo(p)
    const label = p.model
      ? (isMobile() ? modelName(p.model).split('/').pop() : modelName(p.model))
      : (p.backend || 'Default model')
    const nextKey = `${p.backend}|${p.model}|${p.effort}|${eff.supported ? 1 : 0}|${isMobile() ? 1 : 0}`
    if (nextKey !== modelKey) {
      modelKey = nextKey
      clear(modelSlot)
      const mbtn = h('button', {
        class: 'mbtn',
        type: 'button',
        testid: 'channel-composer-model',
        title: 'Choose agent & model for new thread',
        'aria-haspopup': 'dialog',
        'aria-expanded': 'false',
        onclick: () => (popKind() === 'model' ? closePop() : openChannelModel(mbtn))
      },
      h('i', { class: 'lg', 'aria-hidden': 'true' }),
      h('span', { class: 'm' }, label),
      h('span', { class: 'sr-only' }, ' ' + (p.model ? p.backend : '')),
      icon('chev'))
      modelSlot.append(mbtn)
      if (eff.supported) {
        const ebtn = h('button', {
          class: 'mbtn ebtn',
          type: 'button',
          testid: 'channel-composer-effort',
          title: 'Reasoning effort for new thread',
          'aria-haspopup': 'dialog',
          'aria-expanded': 'false',
          onclick: () => (popKind() === 'effort' ? closePop() : openChannelEffort(ebtn))
        }, h('span', { class: p.effort ? 'm' : 'a' }, p.effort || 'Effort'), icon('chev'))
        modelSlot.append(ebtn)
      }
    }
  }

  const doSend = async () => {
    const body = dom.composerInput.value.trim()
    if (att.pending()) { setNote('Still uploading an image — wait a moment and send again.', 'info'); return }
    if (att.hasError()) { setNote('Remove the failed attachment before sending.', 'err'); return }
    if (!body && !att.count()) return
    sending = true
    updateChannelControls()
    try {
      const req = {
        body,
        backend: draftModel.backend,
        model: draftModel.model,
        effort: draftModel.effort
      }
      const attIds = att.ids()
      if (attIds.length) req.attachments = attIds
      const resp = await post(`/api/channels/${encodeURIComponent(channelId)}/messages`, req)
      dom.composerInput.value = ''
      att.clear()
      setNote('')
      composerAc.dismiss()
      autoGrow(dom.composerInput)
      await loadChannel(channelId)
      scrollToBottom(dom.stream, true)
      if (resp.thread) {
        set({ channelSide: 'thread', channelThread: resp.thread.sessionId })
      }
    } catch (err) {
      setNote(err.data?.error || err.message, 'err')
    } finally {
      sending = false
      updateChannelControls()
    }
  }
  dom.composerSend.addEventListener('click', doSend)
  dom.composerInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !isMobile()) {
      if (isDictating()) return
      e.preventDefault()
      doSend()
      return
    }
    if (e.key === 'Escape' && dom.composerComplete.hidden) {
      dom.composerInput.blur()
    }
  })

  const bar = h('div', { class: 'bar' },
    att.attachBtn,
    modelSlot,
    hint,
    micBtn,
    dom.composerSend)

  const composerEl = h('div', { class: 'composer', testid: 'channel-composer' },
    dom.composerComplete,
    att.chips,
    dom.composerInput,
    partial,
    att.fileInput,
    bar,
    recBar,
    noteEl)

  dom.channelTranscribe = bindTranscribe({
    composer: composerEl,
    input: dom.composerInput,
    bar,
    mic: micBtn,
    partial,
    rec: recBar,
    setText: (text) => {
      dom.composerInput.value = text
      autoGrow(dom.composerInput)
      updateChannelControls()
    },
    setNote,
    submit: () => doSend()
  })

  dom.channelUpdateControls = updateChannelControls
  updateChannelControls()
  if (!formCatalog) ensureCatalog().then(() => { if (dom.mode === 'channel' && dom.channelId === channelId) dom.channelUpdateControls?.() })

  const streamWrap = h('div', { class: 'ch-stream-wrap' }, dom.stream, dom.toBottom)

  dom.center = h('div', { class: 'ch-center', testid: 'channel-center' },
    h('div', { class: 'ch-head' },
      h('button', {
        class: 'ch-back',
        type: 'button',
        testid: 'channel-back',
        'aria-label': 'Back to channels',
        onclick: () => set({ page: null, channel: null, view: 'sessions' })
      }, '←'),
      dom.headTitle,
      dom.headTopic,
      h('div', { class: 'ch-head-actions' }, dom.btnCatchup, dom.btnThreads, dom.btnInfo)),
    streamWrap,
    h('div', { class: 'ch-dock' }, composerEl))

  root.append(dom.center)
}

// updateChannelContent patches ONLY the channel stream, header metadata, and
// threads list in-place — never touching the composer <textarea>.
function updateChannelContent () {
  if (dom.mode !== 'channel' || !dom.stream) return
  const ch = state.channelData
  if (!ch || ch.id !== dom.channelId) {
    if (!dom.stream.childElementCount) {
      dom.stream.append(h('div', { class: 'ch-loading' }, h('span', { class: 'spinner' }), 'Opening channel…'))
    }
    return
  }

  // Update header topic & pool
  dom.headTopic.textContent = ch.topic || ''
  dom.headTopic.hidden = !ch.topic
  const poolLabel = ch.pool > 0 ? ` · ${fmtMoney(ch.spent)} / ${fmtMoney(ch.pool)}` : (ch.spent > 0 ? ` · ${fmtMoney(ch.spent)}` : '')
  dom.infoPool.textContent = poolLabel
  dom.channelUpdateControls?.()

  // Preserve scroll position unless user was already at the bottom or stream was empty
  const wasEmpty = !dom.stream.querySelector('.ch-msg')
  const stickBottom = wasEmpty || dom.stream.dataset.pinBottom === '1' || isNearBottom(dom.stream)
  const prevTop = dom.stream.scrollTop

  clear(dom.stream)
  const msgs = ch.messages || []
  if (!msgs.length) {
    dom.stream.append(h('div', { class: 'ch-empty', testid: 'channel-empty' },
      h('h3', null, `#${ch.id}`),
      ch.instructions ? h('p', { class: 'ch-empty-brief' }, ch.instructions) : null,
      h('p', null, 'Post a message to chat, or mention ', h('code', null, '@agent'), ' to start a thread session.')))
  } else {
    let prevAuthor = ''
    let prevDay = ''
    for (const m of msgs) {
      const day = m.createdAt ? new Date(m.createdAt).toLocaleDateString([], { month: 'short', day: 'numeric' }) : ''
      if (day && day !== prevDay) {
        prevDay = day
        prevAuthor = ''
        dom.stream.append(h('div', { class: 'ch-day' }, day))
      }
      const grouped = !m.isThreadRoot && m.authorType === 'human' && prevAuthor === `${m.authorType}:${m.authorName}`
      prevAuthor = m.isThreadRoot ? '' : `${m.authorType}:${m.authorName}`

      const selected = state.channelSide === 'thread' && state.channelThread && m.sessionId === state.channelThread
      const avClass = m.authorType === 'agent' ? 'ch-av-a' : m.authorType === 'routine' ? 'ch-av-bot' : 'ch-av-h'
      const avText = m.authorType === 'agent' ? 'A' : m.authorType === 'routine' ? '⟳' : initials(m.authorName || 'You')

      let threadLink = null
      if (m.thread) {
        const t = m.thread
        const statusCls = t.status === 'needs' ? 'ch-needs' : t.status === 'running' ? 'ch-run' : ''
        const statusWord = t.status === 'needs' ? 'Needs your call' : t.status === 'running' ? 'Working' : t.status === 'done' ? 'Done' : ''
        const rc = t.replyCount || 1
        const replies = rc === 1 ? '1 reply' : `${rc} replies`
        threadLink = h('button', {
          class: 'ch-tlink',
          type: 'button',
          testid: `channel-tlink-${t.sessionId}`,
          onclick: () => set({ channelSide: 'thread', channelThread: t.sessionId })
        },
        h('span', { class: 'ch-tlink-avs' }, h('span', null, 'A')),
        h('span', null, replies),
        statusWord ? h('span', { class: ['ch-tlink-status', statusCls] }, statusWord) : null,
        t.lastReplyAt ? h('span', { class: 'ch-tlink-meta' }, `· ${ago(t.lastReplyAt)}`) : null)
      }

      let startBtn = null
      if (!m.thread && !m.sessionId) {
        startBtn = h('button', {
          class: 'ch-start-thread',
          type: 'button',
          testid: `channel-start-thread-${m.id}`,
          title: 'Start an agent thread on this message',
          onclick: async (e) => {
            const btn = e.currentTarget
            btn.disabled = true
            try {
              const resp = await post(`/api/channels/${encodeURIComponent(ch.id)}/messages/${m.id}/thread`, {
                backend: draftModel.backend,
                model: draftModel.model,
                effort: draftModel.effort
              })
              await loadChannel(ch.id)
              if (resp.thread) {
                set({ channelSide: 'thread', channelThread: resp.thread.sessionId })
              }
            } catch (err) {
              toast(err.message, { err: true })
              btn.disabled = false
            }
          }
        }, 'Start thread')
      }

      const openAttrThread = (!m.isThreadRoot && m.sessionId)
        ? h('button', {
          class: 'ch-attr-link',
          type: 'button',
          onclick: () => set({ channelSide: 'thread', channelThread: m.sessionId })
        }, 'Open thread →')
        : null

      dom.stream.append(h('div', {
        class: ['ch-msg', grouped && 'ch-grouped', selected && 'ch-selected'],
        testid: `channel-msg-${m.id}`
      },
      grouped ? h('div') : h('div', { class: ['ch-av', avClass] }, avText),
      h('div', { class: 'ch-body' },
        grouped ? null : h('div', { class: 'ch-mhead' },
          h('span', { class: 'ch-name' }, m.authorName || (m.authorType === 'agent' ? 'Agent' : 'You')),
          m.authorType === 'agent' ? h('span', { class: 'ch-app-tag' }, 'agent') : null,
          m.authorType === 'routine' ? h('span', { class: 'ch-app-tag' }, 'routine') : null,
          h('span', { class: 'ch-ts' }, fmtClock(m.createdAt)),
          openAttrThread),
        m.body ? h('p', { class: 'ch-p' }, formatBody(m.body)) : null,
        attachmentThumbs(m.attachments),
        threadLink,
        startBtn)))
    }
  }

  if (stickBottom) {
    requestAnimationFrame(() => scrollToBottom(dom.stream, false))
  } else {
    dom.stream.scrollTop = prevTop
  }

  // If Info panel was waiting for initial channelData, mount it now
  if (dom.sideMode === 'info' && !dom.sideEl) {
    mountSide($('#chview'), buildInfoSidebar(ch))
    syncMobilePaneVisibility()
  }

  // If Threads directory is open, refresh its list in-place
  if (dom.sideMode === 'threads' && dom.threadsList) {
    updateThreadsList(ch)
  }
}

const DEFAULT_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max']

function threadEffortInfo (p) {
  if (!p) return { supported: false, levels: [], known: true }
  const backend = p.backend || formCatalog?.models?.default?.backend || ''
  const model = p.model || (backend === formCatalog?.models?.default?.backend ? (formCatalog?.models?.default?.model || '') : '')
  const ag = (formCatalog?.models?.agents || []).find((a) => a.name === backend)
  if (ag) {
    if (ag.effort === false) return { supported: false, levels: [], known: true }
    if (ag.modelEfforts && model && Object.prototype.hasOwnProperty.call(ag.modelEfforts, model)) {
      const lvls = ag.modelEfforts[model] || []
      return { supported: lvls.length > 0, levels: lvls, known: true }
    }
  }
  return { supported: true, levels: DEFAULT_EFFORTS, known: false }
}

function buildThreadShell (channelId, sid) {
  dom.threadTitleSub = h('span', { class: 'ch-shead-sub' }, `#${channelId} · ${ref(sid)}`)
  dom.threadStream = h('div', { class: 'ch-stream', testid: 'channel-thread-stream' })
  dom.threadToBottom = h('button', {
    class: 'ch-to-bottom',
    type: 'button',
    title: 'Jump to latest',
    'aria-label': 'Jump to latest',
    hidden: true,
    onclick: () => scrollToBottom(dom.threadStream, true)
  }, '↓')
  dom.threadStream.addEventListener('scroll', () => {
    const near = isNearBottom(dom.threadStream, 100)
    dom.threadToBottom.hidden = near
    if (near) delete dom.threadStream.dataset.pinBottom
  }, { passive: true })
  dom.threadStream.addEventListener('wheel', () => { delete dom.threadStream.dataset.pinBottom }, { passive: true })
  dom.threadStream.addEventListener('touchstart', () => { delete dom.threadStream.dataset.pinBottom }, { passive: true })

  dom.threadObjective = h('div', { class: 'ch-obj-slot', hidden: true })
  dom.threadWorking = h('div', { class: 'ch-working-slot' })

  let sending = false
  let modelKey = ''
  let noteText = ''

  dom.threadInput = h('textarea', {
    rows: '1',
    testid: 'channel-thread-input',
    placeholder: isMobile() ? 'Reply in thread…' : 'Reply in thread… (/ commands, @ files)',
    oninput: () => {
      autoGrow(dom.threadInput)
      if (noteText) setNote('')
      renderSend()
    }
  })

  const att = wireComposerAttachments('channel-thread', dom.threadInput)
  const partial = h('div', { class: 'partial-line', testid: 'channel-thread-partial', 'aria-live': 'polite', hidden: true })
  const modelSlot = h('span', { class: 'mslot', testid: 'channel-thread-model' })
  const k = (t) => h('kbd', null, t)
  dom.threadHint = h('span', { class: 'enter', testid: 'channel-thread-hints' }, k('↵'), ' send · ', k('/'), ' commands · ', k('@'), ' files')
  const micBtn = h('button', {
    class: 'mic',
    type: 'button',
    testid: 'channel-thread-mic',
    title: 'Dictate (Alt+M)',
    'aria-label': 'Dictate',
    hidden: true
  })
  dom.threadSend = h('button', {
    class: 'send',
    type: 'button',
    testid: 'channel-thread-send',
    title: 'Send',
    'aria-label': 'Send'
  })
  const recBar = h('div', { class: 'rec-bar', testid: 'channel-thread-rec', hidden: true })
  const noteEl = h('div', { class: 'cnote', testid: 'channel-thread-note', role: 'status', hidden: true })

  const setNote = (text, tone = 'warn') => {
    noteText = text
    clear(noteEl)
    noteEl.hidden = !text
    noteEl.className = `cnote ${tone}`
    if (text) noteEl.append(text)
  }

  const currentSess = () => {
    const td = state.channelThreadData
    return td?.session?.id === sid ? td.session : null
  }
  const currentBusy = () => {
    const td = state.channelThreadData
    const sess = currentSess()
    const live = td?.live
    const ff = live?.freeform || td?.thread?.live?.freeform
    return !!(ff?.busy || live?.busy || sess?.status === 'running')
  }
  const canStop = () => {
    const sess = currentSess()
    return !dom.threadInput.value.trim() && !sess?.decision && currentBusy() && !!sess?.actions?.some(a => a.id === 'pause')
  }

  const renderSend = () => {
    const stop = canStop()
    const label = stop ? 'Stop this turn' : 'Send'
    if (dom.threadSend.dataset.stop !== String(stop)) {
      dom.threadSend.dataset.stop = String(stop)
      clear(dom.threadSend).append(icon(stop ? 'stop' : 'up'), h('span', { class: 'sr-only' }, stop ? 'Stop' : 'Send'))
    }
    dom.threadSend.title = label
    dom.threadSend.setAttribute('aria-label', label)
    dom.threadSend.disabled = state.conn !== 'live' || (!stop && sending)
  }

  const openThreadModel = async (anchor) => {
    const cat = await ensureCatalog()
    const sess = currentSess()
    if (!cat?.models || !sess) { toast('Model catalog unavailable'); return }
    openModelPicker(anchor, {
      catalog: cat.models,
      current: sess.model || {},
      note: 'Switching keeps the conversation: the next turn runs on the new model with what was said so far.',
      onPick: async (backend, model) => {
        closePop()
        try {
          await post(sessionPath(sid, 'actions/model'), { backend, model })
          await loadThread(sid)
          toast(`Thread now runs on ${modelName(model) || backend || 'default'}`)
        } catch (err) {
          const e = err.data || {}
          toast(e.error === 'busy' ? 'The thread is mid-turn — switch once this turn ends.' : (e.error || err.message), { err: true })
        }
      }
    })
  }

  const openThreadEffort = async (anchor) => {
    await ensureCatalog()
    const sess = currentSess()
    const p = sess?.model || {}
    const info = threadEffortInfo(p)
    openEffortPicker(anchor, {
      levels: info.levels,
      current: p.effort || '',
      model: modelName(p.model) || p.backend || '',
      note: 'Changes reasoning effort for this thread while keeping the conversation intact.',
      onPick: async (effort) => {
        closePop()
        try {
          await post(sessionPath(sid, 'actions/effort'), { effort })
          await loadThread(sid)
          toast(`Thread effort set to ${effort || 'default'}`)
        } catch (err) {
          const e = err.data || {}
          toast(e.error === 'busy' ? 'The thread is mid-turn — change effort once this turn ends.' : (e.error || err.message), { err: true })
        }
      }
    })
  }

  const updateControls = () => {
    const sess = currentSess()
    const busy = currentBusy()
    att.attachBtn.hidden = !sess?.composer?.images
    dom.threadInput.placeholder = sess?.decision
      ? (isMobile() ? 'Your own answer…' : 'Answer, or reply in thread…')
      : busy
        ? 'Steer the agent…'
        : (isMobile() ? 'Reply in thread…' : 'Reply in thread… (/ commands, @ files)')

    const p = (sess && sess.model && sess.status !== 'done' && sess.actions?.some(a => a.id === 'model')) ? sess.model : null
    const canEff = Boolean(p && sess?.actions?.some(a => a.id === 'effort'))
    const eff = canEff ? threadEffortInfo(p) : { supported: false }
    const nextKey = p ? `${p.backend || ''}|${p.model || ''}|${p.effort || ''}|${eff.supported ? 1 : 0}|${isMobile() ? 1 : 0}` : ''
    if (nextKey !== modelKey) {
      modelKey = nextKey
      clear(modelSlot)
      if (p) {
        const mbtn = h('button', {
          class: 'mbtn',
          type: 'button',
          testid: 'channel-thread-model-btn',
          title: 'The agent and model this thread runs on',
          'aria-haspopup': 'dialog',
          'aria-expanded': 'false',
          onclick: () => (popKind() === 'model' ? closePop() : openThreadModel(mbtn))
        },
        h('i', { class: 'lg', 'aria-hidden': 'true' }),
        h('span', { class: 'm' }, (isMobile() ? modelName(p.model).split('/').pop() : modelName(p.model)) || p.backend || 'agent'),
        h('span', { class: 'sr-only' }, ' ' + (p.model ? p.backend : '')),
        icon('chev'))
        modelSlot.append(mbtn)
        if (canEff && eff.supported) {
          const ebtn = h('button', {
            class: 'mbtn ebtn',
            type: 'button',
            testid: 'channel-thread-effort-btn',
            title: 'Reasoning effort for the selected model (/effort)',
            'aria-haspopup': 'dialog',
            'aria-expanded': 'false',
            onclick: () => (popKind() === 'effort' ? closePop() : openThreadEffort(ebtn))
          }, h('span', { class: p.effort ? 'm' : 'a' }, p.effort || 'Effort'), icon('chev'))
          modelSlot.append(ebtn)
        }
      }
    }
    renderSend()
  }

  dom.threadComplete = h('div', { class: 'complete', role: 'listbox', testid: 'channel-thread-complete', hidden: true })
  const threadAc = attachComposerCompletion(dom.threadInput, dom.threadComplete, {
    localFilter: (val, prev) => {
      const trimmed = val.replace(/^[ \t\n]+/, '')
      if (/^\/effort\s+\S*$/i.test(trimmed)) return prev.filter(o => o.text.toLowerCase().startsWith(trimmed.toLowerCase()))
      if (/^\/\S*$/.test(trimmed)) return prev.filter(o => o.text.toLowerCase().startsWith(trimmed.toLowerCase()))
      if (/(^|\s)@\S*$/.test(val)) {
        const w = val.match(/@(\S*)$/)[1].toLowerCase()
        return prev.filter(o => o.text.startsWith('@') && o.text.toLowerCase().includes(w))
      }
      return []
    },
    fetch: async (val) => {
      const trimmed = val.replace(/^[ \t\n]+/, '')
      const wants = /^\/\S*$/.test(trimmed) || /^\/effort\s+\S*$/i.test(trimmed) || /(^|\s)@\S*$/.test(val)
      if (!wants) return []
      const res = await post(sessionPath(sid, '/composer'), { text: val })
      return res?.completions || []
    },
    apply: (val, c) => (c.text.startsWith('@') && !/\s/.test(c.text.trim())) ? val.replace(/@\S*$/, '') + c.text : c.text
  })

  const doStop = async () => {
    try {
      await post(sessionPath(sid, '/actions/stop'), {})
      await loadThread(sid)
    } catch (err) {
      toast(err.message, { err: true })
    }
  }

  const doReply = async () => {
    const text = dom.threadInput.value.trim()
    if (att.pending()) { setNote('Still uploading an image — wait a moment and send again.', 'info'); return }
    if (att.hasError()) { setNote('Remove the failed attachment before sending.', 'err'); return }
    if (!text) return
    if (/^\/effort$/i.test(text) && currentSess()?.actions?.some(a => a.id === 'effort')) {
      dom.threadInput.value = ''
      threadAc.dismiss()
      autoGrow(dom.threadInput)
      setNote('')
      const anchor = modelSlot.querySelector('[data-testid=channel-thread-effort-btn]') || modelSlot.querySelector('[data-testid=channel-thread-model-btn]') || dom.threadSend
      openThreadEffort(anchor)
      return
    }
    sending = true
    renderSend()
    try {
      const body = { text }
      const attIds = att.ids()
      if (attIds.length) body.attachments = attIds
      await post(sessionPath(sid, '/send'), body)
      dom.threadInput.value = ''
      att.clear()
      setNote('')
      threadAc.dismiss()
      autoGrow(dom.threadInput)
      await loadThread(sid)
      scrollToBottom(dom.threadStream, true)
      await loadChannel(channelId)
    } catch (err) {
      const e = err.data || {}
      if (err.status === 409 && e.error === 'busy') {
        setNote('The agent is mid-turn — send again when this turn ends.')
      } else {
        setNote(e.error || err.message, 'err')
      }
    } finally {
      sending = false
      renderSend()
    }
  }

  dom.threadSend.addEventListener('click', () => { if (canStop()) doStop(); else doReply() })
  dom.threadInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !isMobile()) {
      if (isDictating()) return
      e.preventDefault()
      doReply()
      return
    }
    if (e.key === 'Escape' && dom.threadComplete.hidden) {
      dom.threadInput.blur()
    }
  })

  const bar = h('div', { class: 'bar' },
    att.attachBtn,
    modelSlot,
    dom.threadHint,
    micBtn,
    dom.threadSend)

  const composerEl = h('div', { class: 'composer', testid: 'channel-thread-composer' },
    dom.threadComplete,
    att.chips,
    dom.threadInput,
    partial,
    att.fileInput,
    bar,
    recBar,
    noteEl)

  dom.threadTranscribe = bindTranscribe({
    composer: composerEl,
    input: dom.threadInput,
    bar,
    mic: micBtn,
    partial,
    rec: recBar,
    setText: (text) => {
      dom.threadInput.value = text
      autoGrow(dom.threadInput)
      renderSend()
    },
    setNote,
    submit: () => doReply()
  })

  dom.threadUpdateControls = updateControls
  updateControls()
  if (!formCatalog) ensureCatalog().then(() => { if (dom.sideMode === 'thread' && dom.sideThreadId === sid) updateControls() })

  const streamWrap = h('div', { class: 'ch-stream-wrap' }, dom.threadStream, dom.threadToBottom)

  return h('aside', { class: 'ch-side ch-side-thread ch-slide-in', testid: 'channel-side-thread' },
    h('div', { class: 'ch-shead' },
      h('button', {
        class: 'ch-back',
        type: 'button',
        testid: 'channel-thread-back',
        onclick: () => set({ channelSide: null, channelThread: null })
      }, `← #${channelId}`),
      h('h2', null, 'Thread'),
      dom.threadTitleSub,
      h('div', { class: 'ch-shead-right' },
        h('button', {
          class: 'ch-hbtn ch-close-desk',
          type: 'button',
          testid: 'channel-thread-close',
          onclick: () => set({ channelSide: null, channelThread: null })
        }, '✕'))),
    streamWrap,
    dom.threadObjective,
    dom.threadWorking,
    h('div', { class: 'ch-dock' }, composerEl))
}

function normalizeToolName (tool) {
  let s = String(tool || '').trim()
  if (s.includes('mcp__')) s = s.replace(/\bmcp__[A-Za-z0-9_.-]+?__/g, '')
  const dot = s.lastIndexOf('.')
  if (dot >= 0 && dot + 1 < s.length) s = s.slice(dot + 1)
  return s.trim().toLowerCase()
}

function normalizeTodoStatus (raw) {
  const s = String(raw || '').toLowerCase().replace(/[-\s]/g, '_')
  if (s === 'in_progress' || s === 'inprogress' || s === 'active' || s === 'running') return 'active'
  if (s === 'completed' || s === 'complete' || s === 'done' || s === 'cancelled' || s === 'canceled') return 'done'
  return 'pending'
}

function parseToolChecklist (tool) {
  if (!tool || tool.parent) return null
  const name = normalizeToolName(tool.tool)
  if (!['todowrite', 'todo_write', 'update_plan', 'update_steps', 'thread_progress'].includes(name)) return null
  let input = tool.input
  if (!input) return null
  if (typeof input === 'string') {
    try { input = JSON.parse(input) } catch { return null }
  }
  const raw = Array.isArray(input.todos) && input.todos.length
    ? input.todos
    : Array.isArray(input.plan) && input.plan.length
      ? input.plan
      : Array.isArray(input.steps) && input.steps.length
        ? input.steps
        : null
  if (!raw) return null
  const items = []
  for (const it of raw) {
    if (!it || typeof it !== 'object') continue
    const text = String(it.content || it.step || it.text || it.title || '').trim()
    if (!text) continue
    const active = String(it.activeForm || it.active_form || '').trim()
    items.push({ text, active, status: normalizeTodoStatus(it.status) })
  }
  return items.length ? items : null
}

function formatInlineCode (text) {
  const frag = document.createDocumentFragment()
  const parts = String(text || '').split(/(`[^`]+`)/g)
  for (const part of parts) {
    if (!part) continue
    if (part.length > 2 && part.startsWith('`') && part.endsWith('`')) {
      frag.append(h('code', null, part.slice(1, -1)))
    } else {
      frag.append(document.createTextNode(part))
    }
  }
  return frag
}

function renderChecklistItems (items) {
  return h('div', { class: 'ch-plan-card', testid: 'channel-plan-card' },
    h('div', { class: 'ch-checklist' },
      items.map(ti => h('div', { class: ['ch-ci', ti.status === 'done' ? 'ch-done' : ti.status === 'active' ? 'ch-now' : ''] },
        h('span', { class: 'ch-ci-ic' }, ti.status === 'done' ? '✓' : ti.status === 'active' ? '◌' : '·'),
        h('span', null, formatInlineCode(ti.status === 'active' && ti.active ? ti.active : ti.text))))))
}

function renderChecklistBlock (items, { live, foldKey }) {
  if (live) return renderChecklistItems(items)
  const done = items.filter(i => i.status === 'done').length
  const total = items.length
  const label = done === total
    ? `${total} ${total === 1 ? 'step' : 'steps'} completed`
    : `${done}/${total} steps completed`
  const open = !!planFolds.get(foldKey)
  const btn = h('button', {
    class: 'ch-plan-done',
    type: 'button',
    testid: 'channel-plan-toggle',
    'aria-expanded': open ? 'true' : 'false',
    onclick: () => {
      planFolds.set(foldKey, !planFolds.get(foldKey))
      updateThreadContent()
    }
  },
  h('span', { class: 'ok' }, '✓'),
  label,
  h('span', { class: 'chev' }, open ? '▾' : '▸'))
  return h('div', { class: 'ch-plan-wrap' }, btn, open ? renderChecklistItems(items) : null)
}

// updateThreadContent patches ONLY the thread messages and working bar in-place,
// leaving dom.threadInput completely untouched so mobile keyboards stay open.
function updateThreadContent () {
  if (dom.sideMode !== 'thread' || !dom.threadStream) return
  const sid = dom.sideThreadId
  const td = state.channelThreadData
  const sess = td?.session
  const live = td?.live
  const ff = live?.freeform || td?.thread?.live?.freeform
  const turns = ff?.turns || []
  const busy = !!(ff?.busy || live?.busy || sess?.status === 'running')

  const wasEmpty = !dom.threadStream.querySelector('.ch-msg')
  const stickBottom = wasEmpty || dom.threadStream.dataset.pinBottom === '1' || isNearBottom(dom.threadStream)
  const prevTop = dom.threadStream.scrollTop

  clear(dom.threadStream)
  if (!sess || sess.id !== sid) {
    dom.threadStream.append(h('div', { class: 'ch-loading' }, h('span', { class: 'spinner' }), 'Loading thread…'))
  } else {
    const md = (text) => markdown(text, { files: sess.files })
    let lastAgentBody = null
    let pendingPlan = null
    let pendingPlanTime = ''
    let planIdx = 0
    let sawAnyPlan = false

    const flushPlan = (isLive) => {
      if (!pendingPlan) return
      const items = pendingPlan
      const ts = pendingPlanTime
      pendingPlan = null
      pendingPlanTime = ''
      sawAnyPlan = true
      const block = renderChecklistBlock(items, { live: isLive, foldKey: `${sid}:${planIdx++}` })
      if (lastAgentBody) {
        lastAgentBody.append(block)
      } else {
        const body = h('div', { class: 'ch-body' },
          h('div', { class: 'ch-mhead' },
            h('span', { class: 'ch-name' }, 'Agent'),
            h('span', { class: 'ch-app-tag' }, 'agent'),
            ts ? h('span', { class: 'ch-ts' }, fmtClock(ts)) : null),
          block)
        dom.threadStream.append(h('div', { class: 'ch-msg' }, h('div', { class: 'ch-av ch-av-a' }, 'A'), body))
        lastAgentBody = body
      }
    }

    for (const t of turns) {
      if (t.author === 'thinking') continue
      if (t.author === 'tool') {
        const items = parseToolChecklist(t.tool)
        if (items) {
          pendingPlan = items
          if (!pendingPlanTime && t.time) pendingPlanTime = t.time
        } else if (t.tool?.tool?.startsWith('gummi /') && t.tool.output) {
          flushPlan(false)
          lastAgentBody = null
          dom.threadStream.append(h('div', { class: 'ch-msg ch-grouped' },
            h('div'),
            h('div', { class: 'ch-body ch-cmd-out', testid: 'channel-cmd-output' },
              h('div', { class: 'ch-cmd-head' }, t.tool.tool),
              h('pre', { class: 'ch-cmd-pre' }, t.tool.output))))
        }
        continue
      }
      if (t.author === 'gummi') {
        if (!t.text) continue
        flushPlan(false)
        lastAgentBody = null
        dom.threadStream.append(h('div', { class: 'ch-msg ch-grouped' },
          h('div'),
          h('div', { class: 'ch-body ch-note' }, t.text)))
        continue
      }
      flushPlan(false)
      const isUser = t.author === 'you'
      const name = isUser ? (t.by || 'You') : 'Agent'
      const bodyEl = h('div', { class: 'ch-p' })
      if (isUser) bodyEl.append(formatBody(t.text || ''))
      else bodyEl.append(md(t.text || ''))
      const msgBody = h('div', { class: 'ch-body' },
        h('div', { class: 'ch-mhead' },
          h('span', { class: 'ch-name' }, name),
          !isUser ? h('span', { class: 'ch-app-tag' }, 'agent') : null,
          t.time ? h('span', { class: 'ch-ts' }, fmtClock(t.time)) : null),
        bodyEl,
        attachmentThumbs(t.attachments))
      dom.threadStream.append(h('div', { class: 'ch-msg' },
        h('div', { class: ['ch-av', isUser ? 'ch-av-h' : 'ch-av-a'] }, isUser ? initials(name) : 'A'),
        msgBody))
      lastAgentBody = isUser ? null : msgBody
    }

    if (ff?.streaming) {
      flushPlan(false)
      const bodyEl = h('div', { class: 'ch-p' })
      bodyEl.append(md(ff.streaming))
      dom.threadStream.append(h('div', { class: 'ch-msg' },
        h('div', { class: 'ch-av ch-av-a' }, 'A'),
        h('div', { class: 'ch-body' },
          h('div', { class: 'ch-mhead' }, h('span', { class: 'ch-name' }, 'Agent'), h('span', { class: 'ch-app-tag' }, 'agent')),
          bodyEl)))
    } else if (pendingPlan) {
      flushPlan(busy)
    } else if (!sawAnyPlan && ff?.todos?.items?.length) {
      pendingPlan = ff.todos.items
      flushPlan(busy)
    }

    const dec = sess.decision
    if (dec && dec.kind === 'ask' && dec.options?.length) {
      const opts = dec.options.filter(o => !o.chat)
      const btns = opts.map((opt, idx) => h('button', {
        class: 'ch-ask-btn',
        type: 'button',
        testid: `channel-ask-opt-${idx}`,
        onclick: async () => {
          try {
            await post(sessionPath(sid, '/answer'), answerBody(dec, opt))
            await loadThread(sid)
            await loadChannel(dom.channelId)
          } catch (err) { toast(err.message, { err: true }) }
        }
      },
      h(isRecommended(opt) ? 'b' : 'span', null, `${idx + 1}. ${plainLabel(opt)}`),
      opt.detail ? h('small', null, opt.detail) : null))

      dom.threadStream.append(h('div', { class: 'ch-msg' },
        h('div', { class: 'ch-av ch-av-a' }, 'A'),
        h('div', { class: 'ch-body' },
          h('div', { class: 'ch-ask', testid: 'channel-ask-block' },
            h('div', { class: 'ch-ask-q' }, dec.question || 'Agent needs your call'),
            h('div', { class: 'ch-ask-btns' }, btns)))))
    }
  }

  if (stickBottom) {
    requestAnimationFrame(() => scrollToBottom(dom.threadStream, false))
  } else {
    dom.threadStream.scrollTop = prevTop
  }

  // Update objective strip in-place
  if (dom.threadObjective) {
    clear(dom.threadObjective)
    const obj = ff?.objective
    dom.threadObjective.hidden = !obj
    if (obj) {
      const act = async (verb) => {
        try {
          await post(sessionPath(sid, '/actions/objective'), { message: verb })
          await loadThread(sid)
          await loadChannel(dom.channelId)
        } catch (err) { toast(err.message, { err: true }) }
      }
      const verbs = obj.state === 'active' ? ['pause', 'stop', 'clear'] : obj.state === 'paused' ? ['resume', 'clear'] : ['clear']
      const head = [obj.state, `${obj.turns}/${obj.cap} turns`, obj.auditing ? 'auditing…' : null].filter(Boolean).join(' · ')
      dom.threadObjective.append(
        h('div', { class: ['ch-objective', `obj-${obj.state}`], testid: 'channel-objective' },
          h('div', { class: 'ch-obj-head' },
            h('span', { class: 'ch-obj-tag' }, 'objective'),
            h('span', { class: 'ch-obj-state', testid: 'channel-objective-state' }, head),
            ...verbs.map(v => h('button', { type: 'button', testid: `channel-objective-${v}`, onclick: () => act(v) }, v))),
          h('div', { class: 'ch-obj-text', testid: 'channel-objective-text' },
            obj.text,
            obj.check ? h('code', { class: 'ch-obj-check' }, obj.check) : null),
          obj.note ? h('div', { class: 'ch-obj-note', testid: 'channel-objective-note' }, obj.note) : null))
    }
  }

  // Update working bar in-place
  clear(dom.threadWorking)
  if (busy || sess?.decision) {
    dom.threadWorking.append(h('div', { class: 'ch-working' },
      h('span', { class: ['ch-pulse', sess?.decision ? 'ch-needs' : 'ch-anim'] }),
      h('span', null, sess?.decision ? 'Agent is waiting on your call…' : 'Agent is working…'),
      busy ? h('button', {
        class: 'ch-stop-btn',
        type: 'button',
        testid: 'channel-thread-stop',
        onclick: async () => {
          try {
            await post(sessionPath(sid, '/actions/stop'), {})
            await loadThread(sid)
          } catch (err) { toast(err.message, { err: true }) }
        }
      }, 'Stop') : null))
  }
  dom.threadUpdateControls?.()
}

function buildThreadsShell (channelId) {
  dom.threadsSub = h('span', { class: 'ch-shead-sub' }, '')
  dom.threadsFilterBar = h('div', { class: 'ch-tfilter' })
  dom.threadsList = h('div', { class: 'ch-tlist', testid: 'channel-threads-list' })
  const side = h('aside', { class: 'ch-side ch-slide-in', testid: 'channel-side-threads' },
    h('div', { class: 'ch-shead' },
      h('button', { class: 'ch-back', type: 'button', onclick: () => set({ channelSide: null }) }, `← #${channelId}`),
      h('h2', null, 'Threads'),
      dom.threadsSub,
      h('div', { class: 'ch-shead-right' },
        h('button', { class: 'ch-hbtn ch-close-desk', type: 'button', onclick: () => set({ channelSide: null }) }, '✕'))),
    dom.threadsFilterBar,
    dom.threadsList)
  if (state.channelData?.id === channelId) updateThreadsList(state.channelData)
  return side
}

function updateThreadsList (ch) {
  const all = ch.threads || []
  const needsCount = all.filter(t => t.status === 'needs').length
  const runCount = all.filter(t => t.status === 'running').length
  const shown = all.filter(t => {
    if (threadFilter === 'needs') return t.status === 'needs'
    if (threadFilter === 'running') return t.status === 'running'
    return true
  })

  dom.threadsSub.textContent = `${all.length} total`
  clear(dom.threadsFilterBar)
  dom.threadsFilterBar.append(
    h('button', { type: 'button', class: threadFilter === 'all' && 'ch-on', onclick: () => { threadFilter = 'all'; updateThreadsList(ch) } }, 'All'),
    h('button', { type: 'button', class: threadFilter === 'needs' && 'ch-on', onclick: () => { threadFilter = 'needs'; updateThreadsList(ch) } }, `Needs you (${needsCount})`),
    h('button', { type: 'button', class: threadFilter === 'running' && 'ch-on', onclick: () => { threadFilter = 'running'; updateThreadsList(ch) } }, `Working (${runCount})`))

  clear(dom.threadsList)
  if (!shown.length) {
    dom.threadsList.append(h('div', { class: 'ch-empty-sm' }, 'No threads match this filter.'))
    return
  }
  for (const t of shown) {
    const dotCls = t.status === 'needs' ? 'ch-needs' : t.status === 'running' ? 'ch-run' : t.status === 'done' ? 'ch-ok' : 'ch-idle'
    const word = t.status === 'needs' ? 'Needs your call' : t.status === 'running' ? 'Working' : t.status === 'done' ? 'Done' : 'Idle'
    const rc = t.replyCount || 1
    dom.threadsList.append(h('button', {
      class: 'ch-trow',
      type: 'button',
      testid: `channel-thread-row-${t.sessionId}`,
      onclick: () => set({ channelSide: 'thread', channelThread: t.sessionId })
    },
    h('div', { class: 'ch-trow-top' },
      h('span', { class: ['ch-trow-dot', dotCls] }),
      h('span', { class: ['ch-trow-state', dotCls] }, word),
      h('span', { class: 'ch-trow-time' }, t.updatedAt ? ago(t.updatedAt) : '')),
    h('div', { class: 'ch-trow-snip' }, t.snippet || t.title),
    h('div', { class: 'ch-trow-foot' },
      h('span', null, `${t.authorName || 'Agent'} · ${rc} ${rc === 1 ? 'reply' : 'replies'}`),
      h('span', { class: 'mono' }, `${t.ref} · ${fmtMoney(t.spend)}${t.envelope ? ' / ' + fmtMoney(t.envelope) : ''}`))))
  }
}

function buildInfoSidebar (ch) {
  const topicInput = h('input', { class: 'ch-input', testid: 'channel-info-topic', value: ch.topic || '', placeholder: 'One-line purpose' })
  const briefInput = h('textarea', { class: 'ch-brief-box', testid: 'channel-info-brief' }, ch.instructions || '')
  const memInput = h('textarea', { class: 'ch-brief-box', testid: 'channel-info-memory', placeholder: 'Shared notes read by every thread in this channel…' }, ch.memory || '')
  const poolInput = h('input', { class: 'ch-num-input mono', testid: 'channel-info-pool', type: 'number', min: '0', step: '1', value: String(Math.round((ch.pool || 0) / 100)) })
  const envInput = h('input', { class: 'ch-num-input mono', testid: 'channel-info-env', type: 'number', min: '0', step: '1', value: String(Math.round((ch.defaultEnvelope || 0) / 100)) })
  const maxInput = h('input', { class: 'ch-num-input mono', testid: 'channel-info-max', type: 'number', min: '1', step: '1', value: String(ch.maxConcurrent || 6) })
  let autoSpawn = !!ch.autoSpawn
  const tog = h('button', {
    class: ['ch-tog', autoSpawn && 'ch-on'],
    type: 'button',
    testid: 'channel-info-autospawn',
    'aria-pressed': String(autoSpawn),
    onclick: async () => {
      autoSpawn = !autoSpawn
      tog.classList.toggle('ch-on', autoSpawn)
      tog.setAttribute('aria-pressed', String(autoSpawn))
      try {
        const updated = await patch(`/api/channels/${encodeURIComponent(ch.id)}`, { autoSpawn })
        set({ channelData: updated })
      } catch (err) {
        toast(err.message, { err: true })
      }
    }
  })

  let ambientMode = !!ch.ambientMode
  const ambientTog = h('button', {
    class: ['ch-tog', ambientMode && 'ch-on'],
    type: 'button',
    testid: 'channel-info-ambient',
    'aria-pressed': String(ambientMode),
    onclick: async () => {
      ambientMode = !ambientMode
      ambientTog.classList.toggle('ch-on', ambientMode)
      ambientTog.setAttribute('aria-pressed', String(ambientMode))
      try {
        const updated = await patch(`/api/channels/${encodeURIComponent(ch.id)}`, { ambientMode })
        set({ channelData: updated })
      } catch (err) {
        toast(err.message, { err: true })
      }
    }
  })

  let rollupPosts = !!ch.rollupPosts
  const rollupTog = h('button', {
    class: ['ch-tog', rollupPosts && 'ch-on'],
    type: 'button',
    testid: 'channel-info-rollups',
    'aria-pressed': String(rollupPosts),
    onclick: async () => {
      rollupPosts = !rollupPosts
      rollupTog.classList.toggle('ch-on', rollupPosts)
      rollupTog.setAttribute('aria-pressed', String(rollupPosts))
      try {
        const updated = await patch(`/api/channels/${encodeURIComponent(ch.id)}`, { rollupPosts })
        set({ channelData: updated })
      } catch (err) {
        toast(err.message, { err: true })
      }
    }
  })

  const modelSlot = h('div', { class: 'ch-model-slot' })
  ensureCatalog().then(cat => {
    if (!cat?.models || !modelSlot.isConnected) return
    clear(modelSlot)
    const pf = pairField({
      catalog: cat.models,
      value: { backend: ch.defaultBackend || '', model: ch.defaultModel || '' },
      blank: { label: 'Workspace default' },
      testid: 'channel-info-model',
      onchange: async ({ backend, model }) => {
        try {
          const updated = await patch(`/api/channels/${encodeURIComponent(ch.id)}`, {
            defaultBackend: backend || '',
            defaultModel: model || ''
          })
          set({ channelData: updated })
          toast('Channel model updated')
        } catch (err) {
          toast(err.message, { err: true })
        }
      }
    })
    modelSlot.append(pf.el)
  })

  const saveAll = async () => {
    try {
      const updated = await patch(`/api/channels/${encodeURIComponent(ch.id)}`, {
        topic: topicInput.value,
        instructions: briefInput.value,
        memory: memInput.value,
        pool: Math.max(0, Math.round(Number(poolInput.value || 0) * 100)),
        defaultEnvelope: Math.max(0, Math.round(Number(envInput.value || 0) * 100)),
        maxConcurrent: Math.max(1, Math.round(Number(maxInput.value || 6)))
      })
      set({ channelData: updated })
      await ctx.refreshWorkspace?.()
      toast('Channel saved')
    } catch (err) {
      toast(err.message, { err: true })
    }
  }

  const routinesBox = h('div', { class: 'ch-routines' })
  const routines = ch.routines || []
  if (!routines.length) {
    routinesBox.append(h('div', { class: 'ch-note' }, 'No routines bound to this channel yet.'))
  } else {
    for (const sc of routines) {
      routinesBox.append(h('div', { class: 'ch-routine-row' },
        h('div', null,
          h('div', { class: 'ch-routine-name' }, sc.name),
          h('div', { class: 'ch-routine-sub' }, sc.cron)),
        h('div', { class: 'ch-routine-actions' },
          h('button', {
            class: 'ch-sec-link',
            type: 'button',
            onclick: async () => {
              try {
                await post(`/api/schedules/${encodeURIComponent(sc.id)}/run`, {})
                toast(`Running ${sc.name}…`)
                await loadChannel(ch.id)
              } catch (err) { toast(err.message, { err: true }) }
            }
          }, 'Run'),
          h('button', {
            class: ['ch-tog', sc.enabled && 'ch-on'],
            type: 'button',
            'aria-pressed': String(sc.enabled),
            onclick: async () => {
              try {
                await post(`/api/schedules/${encodeURIComponent(sc.id)}/${sc.enabled ? 'disable' : 'enable'}`, {})
                await loadChannel(ch.id)
              } catch (err) { toast(err.message, { err: true }) }
            }
          }))))
    }
  }

  return h('aside', { class: 'ch-side ch-slide-in', testid: 'channel-side-info' },
    h('div', { class: 'ch-shead' },
      h('button', { class: 'ch-back', type: 'button', onclick: () => set({ channelSide: null }) }, `← #${ch.id}`),
      h('h2', null, `#${ch.id} info`),
      h('div', { class: 'ch-shead-right' },
        h('button', { class: 'ch-hbtn ch-close-desk', type: 'button', onclick: () => set({ channelSide: null }) }, '✕'))),
    h('div', { class: 'ch-info' },
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Topic'), h('button', { class: 'ch-sec-link', type: 'button', testid: 'channel-info-save', onclick: saveAll }, 'Save')),
        topicInput),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Standing instructions')),
        briefInput),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Default agent & model')),
        modelSlot),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Budget & guardrails')),
        h('div', { class: 'ch-kv-list' },
          h('div', { class: 'ch-kv' }, h('div', { class: 'ch-kv-k' }, 'Channel pool ($)'), poolInput),
          h('div', { class: 'ch-kv' }, h('div', { class: 'ch-kv-k' }, 'Default thread envelope ($)'), envInput),
          h('div', { class: 'ch-kv' },
            h('div', { class: 'ch-kv-k' }, 'Auto-spawn sibling threads', h('small', null, 'Agents may open threads from this pool')),
            tog),
          h('div', { class: 'ch-kv' },
            h('div', { class: 'ch-kv-k' }, 'Ambient mode', h('small', null, 'Start threads on plain messages without @agent')),
            ambientTog),
          h('div', { class: 'ch-kv' },
            h('div', { class: 'ch-kv-k' }, 'Post thread rollups', h('small', null, 'Post a 1-line summary when a thread finishes or asks')),
            rollupTog),
          h('div', { class: 'ch-kv' }, h('div', { class: 'ch-kv-k' }, 'Max concurrent active'), maxInput))),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Channel memory')),
        memInput),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' },
          h('span', null, 'Routines'),
          h('button', {
            class: 'ch-sec-link',
            type: 'button',
            testid: 'channel-info-add-watcher',
            onclick: async () => {
              try {
                await post(`/api/channels/${encodeURIComponent(ch.id)}/watcher`, { cron: '*/30 * * * *' })
                toast('Watcher routine added')
                await loadChannel(ch.id)
                if (dom.sideMode === 'info' && state.channelData?.id === ch.id) {
                  mountSide($('#chview'), buildInfoSidebar(state.channelData))
                }
              } catch (err) { toast(err.message, { err: true }) }
            }
          }, '+ Watcher')),
        routinesBox),
      h('div', { class: 'ch-sec' },
        h('button', {
          class: 'ch-archive-btn',
          type: 'button',
          testid: 'channel-info-archive',
          onclick: async () => {
            try {
              await del(`/api/channels/${encodeURIComponent(ch.id)}`)
              await ctx.refreshWorkspace?.()
              set({ page: null, channel: null, channelSide: null, channelThread: null, view: 'sessions' })
              toast(`Archived #${ch.id}`)
            } catch (err) { toast(err.message, { err: true }) }
          }
        }, `Archive #${ch.id}`))))
}

function buildCatchupSidebar (channelId) {
  const body = h('div', { class: 'ch-info', testid: 'channel-catchup-body' },
    h('div', { class: 'ch-loading' }, h('span', { class: 'spinner' }), 'Gathering channel activity…'))

  const renderSection = (title, items, dotCls) => {
    if (!items || !items.length) return null
    return h('div', { class: 'ch-sec' },
      h('div', { class: 'ch-sec-h' }, h('span', null, `${title} (${items.length})`)),
      h('div', { class: 'ch-catchup-list' },
        ...items.map(it => h('button', {
          class: 'ch-catchup-item',
          type: 'button',
          onclick: () => set({ channelSide: 'thread', channelThread: it.sessionId })
        },
        h('div', { class: 'ch-catchup-head' },
          dotCls ? h('span', { class: ['ch-dot', dotCls] }) : null,
          h('span', { class: 'ch-catchup-title' }, it.title || it.ref),
          it.updatedAt ? h('span', { class: 'ch-ts' }, ago(it.updatedAt)) : null),
        it.summary ? h('div', { class: 'ch-catchup-sum' }, it.summary) : null))))
  }

  const load = async () => {
    try {
      const d = await get(`/api/channels/${encodeURIComponent(channelId)}/catchup`)
      if (!body.isConnected) return
      clear(body)
      const secNeeds = renderSection('Needs your call', d.needs, 'ch-dot-needs')
      const secWork = renderSection('Working now', d.working, 'ch-dot-run')
      const secRecent = renderSection('Recently active', d.recent, '')
      const secPosts = (d.posts && d.posts.length)
        ? h('div', { class: 'ch-sec' },
          h('div', { class: 'ch-sec-h' }, h('span', null, `Recent updates (${d.posts.length})`)),
          h('div', { class: 'ch-catchup-list' },
            ...d.posts.map(p => h('button', {
              class: 'ch-catchup-item',
              type: 'button',
              disabled: !p.sessionId,
              onclick: () => { if (p.sessionId) set({ channelSide: 'thread', channelThread: p.sessionId }) }
            },
            h('div', { class: 'ch-catchup-head' },
              h('span', { class: 'ch-catchup-title' }, p.authorName || p.authorType),
              h('span', { class: 'ch-ts' }, ago(p.createdAt))),
            h('div', { class: 'ch-catchup-sum' }, p.body)))))
        : null

      if (!secNeeds && !secWork && !secRecent && !secPosts) {
        body.append(h('div', { class: 'ch-note' }, `Nothing active in #${channelId} yet.`))
      } else {
        if (secNeeds) body.append(secNeeds)
        if (secWork) body.append(secWork)
        if (secRecent) body.append(secRecent)
        if (secPosts) body.append(secPosts)
      }

      body.append(h('div', { class: 'ch-sec' },
        h('button', {
          class: 'ch-btn-sec',
          type: 'button',
          testid: 'channel-catchup-synthesize',
          onclick: async (e) => {
            const btn = e.currentTarget
            btn.disabled = true
            try {
              const resp = await post(`/api/channels/${encodeURIComponent(channelId)}/messages`, {
                body: `@agent Catch me up on #${channelId}: summarize recent decisions, open questions, and what needs my attention next.`,
                startThread: true
              })
              await loadChannel(channelId)
              if (resp.thread) {
                set({ channelSide: 'thread', channelThread: resp.thread.sessionId })
              }
            } catch (err) {
              toast(err.message, { err: true })
              btn.disabled = false
            }
          }
        }, 'Ask @agent for deeper synthesis')))
    } catch (err) {
      if (!body.isConnected) return
      clear(body)
      body.append(h('div', { class: 'ch-note' }, err.message))
    }
  }
  load()

  return h('aside', { class: 'ch-side ch-slide-in', testid: 'channel-side-catchup' },
    h('div', { class: 'ch-shead' },
      h('button', { class: 'ch-back', type: 'button', onclick: () => set({ channelSide: null }) }, `← #${channelId}`),
      h('h2', null, 'Catch up'),
      h('div', { class: 'ch-shead-right' },
        h('button', { class: 'ch-hbtn', type: 'button', onclick: load }, 'Refresh'),
        h('button', { class: 'ch-hbtn ch-close-desk', type: 'button', onclick: () => set({ channelSide: null }) }, '✕'))),
    body)
}

function buildNewChannelPage () {
  const nameInput = h('input', {
    id: 'ch-new-name',
    testid: 'channel-new-name',
    placeholder: 'perf',
    autocomplete: 'off',
    required: true
  })
  const briefInput = h('textarea', {
    id: 'ch-new-brief',
    testid: 'channel-new-brief',
    class: 'ch-textarea',
    placeholder: 'What is this channel for? Agents read this in every thread.'
  })
  const submitBtn = h('button', { class: 'ch-btn-pri', type: 'submit', testid: 'channel-new-submit' }, 'Create')

  const form = h('form', {
    class: 'ch-form',
    onsubmit: async (e) => {
      e.preventDefault()
      const name = nameInput.value.trim()
      if (!name) { nameInput.focus(); return }
      submitBtn.disabled = true
      try {
        const created = await post('/api/channels', { name, brief: briefInput.value.trim() })
        await ctx.refreshWorkspace?.()
        set({ channelData: created })
        openChannel(created.id)
      } catch (err) {
        toast(err.message, { err: true })
        submitBtn.disabled = false
      }
    }
  },
  h('h2', null, 'Create a channel'),
  h('div', { class: 'ch-field' },
    h('label', { htmlFor: 'ch-new-name' }, 'Name'),
    h('div', { class: 'ch-input-wrap' }, h('span', { class: 'ch-pre' }, '#'), nameInput)),
  h('div', { class: 'ch-field' },
    h('label', { htmlFor: 'ch-new-brief' }, 'Brief ', h('span', { class: 'ch-opt' }, 'optional')),
    briefInput),
  h('div', { class: 'ch-form-foot' },
    h('span', { class: 'ch-note' }, 'Budget & routines can be set later in Info.'),
    h('div', { class: 'ch-form-actions' },
      h('button', {
        class: 'ch-btn-sec',
        type: 'button',
        testid: 'channel-new-cancel',
        onclick: () => set({ page: null, channel: null, view: 'sessions' })
      }, 'Cancel'),
      submitBtn)))

  if (!isMobile()) requestAnimationFrame(() => nameInput.focus())

  return h('div', { class: 'ch-new-page ch-slide-in', testid: 'channel-new-page' },
    h('div', { class: 'ch-head' },
      h('button', {
        class: 'ch-back',
        type: 'button',
        onclick: () => set({ page: null, channel: null, view: 'sessions' })
      }, '← Channels'),
      h('h1', null, 'New channel')),
    h('div', { class: 'ch-new-body' }, form))
}
