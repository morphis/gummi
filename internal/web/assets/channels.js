// channels.js — Slack-like channels for parallel agent threads (DESIGN §34).
// Renders inside #chview when state.page === 'channel': either the minimal
// New Channel page (state.channel === '__new__') or a channel's flat chat
// stream beside an optional right sidebar (Thread, Threads directory, or Info).

import { $, h, clear, ago, isMobile, ref } from './dom.js?v=__ASSET_V__'
import { get, post, patch, del, sessionPath } from './api.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { markdown } from './markdown.js?v=__ASSET_V__'
import { openModelPicker, pairField } from './modelpick.js?v=__ASSET_V__'
import { isRecommended, plainLabel, answerBody } from './question.js?v=__ASSET_V__'

let ctx = {}
let formCatalog = null
let threadFilter = 'all' // all | needs | running
let draftModel = { backend: '', model: '', effort: '' }
let channelDraft = ''
let threadDraft = ''
let loadSeq = 0
let threadSeq = 0

export function initChannels (c) {
  ctx = c
  on(['page', 'channel', 'channelData', 'channelSide', 'channelThread', 'channelThreadData'], render)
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
  window.addEventListener('resize', () => { if (state.page === 'channel') render() })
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

function render () {
  const root = $('#chview')
  if (!root || state.page !== 'channel') return
  clear(root)
  if (state.channel === '__new__') {
    root.append(renderNewChannel())
    return
  }
  const ch = state.channelData
  if (!ch || ch.id !== state.channel) {
    root.append(h('div', { class: 'ch-loading' }, h('span', { class: 'spinner' }), 'Opening channel…'))
    return
  }
  const mobile = isMobile()
  const sideOpen = !!state.channelSide
  if (!mobile || !sideOpen) {
    root.append(renderChannelStream(ch))
  }
  if (sideOpen) {
    root.append(renderSidebar(ch))
  }
}

function renderNewChannel () {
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

  requestAnimationFrame(() => nameInput.focus())

  return h('div', { class: 'ch-new-page', testid: 'channel-new-page' },
    h('div', { class: 'ch-head' },
      h('button', {
        class: 'ch-back',
        type: 'button',
        onclick: () => set({ page: null, channel: null, view: 'sessions' })
      }, '← Channels'),
      h('h1', null, 'New channel')),
    h('div', { class: 'ch-new-body' }, form))
}

function renderChannelStream (ch) {
  const msgs = ch.messages || []
  const stream = h('div', { class: 'ch-stream', testid: 'channel-stream' })
  if (!msgs.length) {
    stream.append(h('div', { class: 'ch-empty', testid: 'channel-empty' },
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
        stream.append(h('div', { class: 'ch-day' }, day))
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

      stream.append(h('div', {
        class: ['ch-msg', grouped && 'ch-grouped', selected && 'ch-selected'],
        testid: `channel-msg-${m.id}`
      },
      grouped ? h('div') : h('div', { class: ['ch-av', avClass] }, avText),
      h('div', { class: 'ch-body' },
        grouped ? null : h('div', { class: 'ch-mhead' },
          h('span', { class: 'ch-name' }, m.authorName || (m.authorType === 'agent' ? 'Agent' : 'You')),
          m.authorType === 'agent' ? h('span', { class: 'ch-app-tag' }, 'agent') : null,
          m.authorType === 'routine' ? h('span', { class: 'ch-app-tag' }, 'routine') : null,
          h('span', { class: 'ch-ts' }, fmtClock(m.createdAt))),
        h('p', { class: 'ch-p' }, formatBody(m.body)),
        threadLink)))
    }
  }

  requestAnimationFrame(() => { stream.scrollTop = stream.scrollHeight })

  const ta = h('textarea', {
    rows: '1',
    testid: 'channel-composer-input',
    placeholder: `Message #${ch.id}  (use @agent to start a thread)`,
    value: channelDraft,
    oninput: (e) => { channelDraft = e.target.value }
  })
  const sendBtn = h('button', { class: 'ch-send', type: 'button', testid: 'channel-composer-send' }, 'Send')
  const modelLabel = draftModel.model || ch.defaultModel || 'Default model'
  const modelBtn = h('button', {
    class: 'ch-model-btn',
    type: 'button',
    testid: 'channel-composer-model',
    title: 'Choose agent & model for new thread',
    onclick: async () => {
      const cat = await ensureCatalog()
      if (!cat?.models) { toast('Model catalog unavailable'); return }
      openModelPicker(modelBtn, {
        catalog: cat.models,
        current: {
          backend: draftModel.backend || ch.defaultBackend || '',
          model: draftModel.model || ch.defaultModel || ''
        },
        blank: { label: ch.defaultModel ? `Channel default (${ch.defaultModel})` : 'Workspace default' },
        onPick: (backend, model) => {
          draftModel = { backend: backend || '', model: model || '', effort: '' }
          render()
        }
      })
    }
  }, modelLabel)

  const doSend = async () => {
    const body = ta.value.trim()
    if (!body) return
    sendBtn.disabled = true
    try {
      const resp = await post(`/api/channels/${encodeURIComponent(ch.id)}/messages`, {
        body,
        backend: draftModel.backend,
        model: draftModel.model,
        effort: draftModel.effort
      })
      channelDraft = ''
      ta.value = ''
      await loadChannel(ch.id)
      if (resp.thread) {
        set({ channelSide: 'thread', channelThread: resp.thread.sessionId })
      }
    } catch (err) {
      toast(err.message, { err: true })
    } finally {
      sendBtn.disabled = false
    }
  }
  sendBtn.addEventListener('click', doSend)
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); doSend() }
  })

  const poolLabel = ch.pool > 0 ? `${fmtMoney(ch.spent)} / ${fmtMoney(ch.pool)}` : fmtMoney(ch.spent)

  return h('div', { class: 'ch-center', testid: 'channel-center' },
    h('div', { class: 'ch-head' },
      h('button', {
        class: 'ch-back',
        type: 'button',
        testid: 'channel-back',
        onclick: () => set({ page: null, channel: null, view: 'sessions' })
      }, '←'),
      h('h1', null, h('span', null, '#'), ch.id),
      ch.topic ? h('span', { class: 'ch-topic' }, ch.topic) : null,
      h('div', { class: 'ch-head-actions' },
        h('button', {
          class: ['ch-hbtn', state.channelSide === 'threads' && 'ch-on'],
          type: 'button',
          testid: 'channel-btn-threads',
          onclick: () => set({ channelSide: state.channelSide === 'threads' ? null : 'threads' })
        }, 'Threads'),
        h('button', {
          class: ['ch-hbtn', state.channelSide === 'info' && 'ch-on'],
          type: 'button',
          testid: 'channel-btn-info',
          onclick: () => set({ channelSide: state.channelSide === 'info' ? null : 'info' })
        }, 'Info · ', h('span', { class: 'mono' }, poolLabel)))),
    stream,
    h('div', { class: 'ch-dock' },
      h('div', { class: 'ch-box' },
        ta,
        h('div', { class: 'ch-bar' },
          h('button', {
            class: 'ch-icon',
            type: 'button',
            title: 'Mention @agent',
            onclick: () => { ta.value = (ta.value ? ta.value + ' ' : '') + '@agent '; ta.focus() }
          }, '@'),
          modelBtn,
          h('span', { class: 'ch-hint' }, 'Enter to send'),
          sendBtn))))
}

function renderSidebar (ch) {
  if (state.channelSide === 'threads') return renderThreadsSidebar(ch)
  if (state.channelSide === 'info') return renderInfoSidebar(ch)
  return renderThreadSidebar(ch)
}

function renderThreadsSidebar (ch) {
  const all = ch.threads || []
  const needsCount = all.filter(t => t.status === 'needs').length
  const runCount = all.filter(t => t.status === 'running').length
  const shown = all.filter(t => {
    if (threadFilter === 'needs') return t.status === 'needs'
    if (threadFilter === 'running') return t.status === 'running'
    return true
  })

  const list = h('div', { class: 'ch-tlist', testid: 'channel-threads-list' })
  if (!shown.length) {
    list.append(h('div', { class: 'ch-empty-sm' }, 'No threads match this filter.'))
  } else {
    for (const t of shown) {
      const dotCls = t.status === 'needs' ? 'ch-needs' : t.status === 'running' ? 'ch-run' : t.status === 'done' ? 'ch-ok' : 'ch-idle'
      const word = t.status === 'needs' ? 'Needs your call' : t.status === 'running' ? 'Working' : t.status === 'done' ? 'Done' : 'Idle'
      list.append(h('button', {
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
        h('span', null, `${t.authorName || 'Agent'} · ${t.replyCount || 1} ${t.replyCount === 1 ? 'reply' : 'replies'}`),
        h('span', { class: 'mono' }, `${t.ref} · ${fmtMoney(t.spend)}${t.envelope ? ' / ' + fmtMoney(t.envelope) : ''}`))))
    }
  }

  return h('aside', { class: 'ch-side', testid: 'channel-side-threads' },
    h('div', { class: 'ch-shead' },
      h('button', { class: 'ch-back', type: 'button', onclick: () => set({ channelSide: null }) }, `← #${ch.id}`),
      h('h2', null, 'Threads'),
      h('span', { class: 'ch-shead-sub' }, `${all.length} total`),
      h('div', { class: 'ch-shead-right' },
        h('button', { class: 'ch-hbtn ch-close-desk', type: 'button', onclick: () => set({ channelSide: null }) }, '✕'))),
    h('div', { class: 'ch-tfilter' },
      h('button', { type: 'button', class: threadFilter === 'all' && 'ch-on', onclick: () => { threadFilter = 'all'; render() } }, 'All'),
      h('button', { type: 'button', class: threadFilter === 'needs' && 'ch-on', onclick: () => { threadFilter = 'needs'; render() } }, `Needs you (${needsCount})`),
      h('button', { type: 'button', class: threadFilter === 'running' && 'ch-on', onclick: () => { threadFilter = 'running'; render() } }, `Working (${runCount})`)),
    list)
}

function renderInfoSidebar (ch) {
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
        })))
    }
  }

  return h('aside', { class: 'ch-side', testid: 'channel-side-info' },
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
          h('div', { class: 'ch-kv' }, h('div', { class: 'ch-kv-k' }, 'Max concurrent active'), maxInput))),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Channel memory')),
        memInput),
      h('div', { class: 'ch-sec' },
        h('div', { class: 'ch-sec-h' }, h('span', null, 'Routines')),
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

function renderThreadSidebar (ch) {
  const sid = state.channelThread
  const td = state.channelThreadData
  const sess = td?.session
  const live = td?.live
  const ff = live?.freeform || td?.thread?.live?.freeform
  const turns = ff?.turns || []

  const stream = h('div', { class: 'ch-stream', testid: 'channel-thread-stream' })
  if (!sess || sess.id !== sid) {
    stream.append(h('div', { class: 'ch-loading' }, h('span', { class: 'spinner' }), 'Loading thread…'))
  } else {
    for (const t of turns) {
      if (t.author === 'tool' || t.author === 'thinking') continue
      if (t.author === 'gummi') {
        if (!t.text) continue
        stream.append(h('div', { class: 'ch-msg ch-grouped' },
          h('div'),
          h('div', { class: 'ch-body ch-note' }, t.text)))
        continue
      }
      const isUser = t.author === 'you'
      const name = isUser ? (t.by || 'You') : 'Agent'
      const bodyEl = h('div', { class: 'ch-p' })
      if (isUser) bodyEl.append(formatBody(t.text || ''))
      else bodyEl.append(markdown(t.text || ''))
      stream.append(h('div', { class: 'ch-msg' },
        h('div', { class: ['ch-av', isUser ? 'ch-av-h' : 'ch-av-a'] }, isUser ? initials(name) : 'A'),
        h('div', { class: 'ch-body' },
          h('div', { class: 'ch-mhead' },
            h('span', { class: 'ch-name' }, name),
            !isUser ? h('span', { class: 'ch-app-tag' }, 'agent') : null,
            t.time ? h('span', { class: 'ch-ts' }, fmtClock(t.time)) : null),
          bodyEl)))
    }

    if (ff?.streaming) {
      const bodyEl = h('div', { class: 'ch-p' })
      bodyEl.append(markdown(ff.streaming))
      stream.append(h('div', { class: 'ch-msg' },
        h('div', { class: 'ch-av ch-av-a' }, 'A'),
        h('div', { class: 'ch-body' },
          h('div', { class: 'ch-mhead' }, h('span', { class: 'ch-name' }, 'Agent'), h('span', { class: 'ch-app-tag' }, 'agent')),
          bodyEl)))
    }

    if (ff?.todos?.items?.length) {
      stream.append(h('div', { class: 'ch-msg ch-grouped' },
        h('div'),
        h('div', { class: 'ch-checklist' },
          ff.todos.items.map(ti => h('div', { class: ['ch-ci', ti.status === 'done' ? 'ch-done' : ti.status === 'active' ? 'ch-now' : ''] },
            h('span', { class: 'ch-ci-ic' }, ti.status === 'done' ? '✓' : ti.status === 'active' ? '◌' : '·'),
            h('span', null, ti.status === 'active' && ti.active ? ti.active : ti.text))))))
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
            await loadChannel(ch.id)
          } catch (err) { toast(err.message, { err: true }) }
        }
      },
      h(isRecommended(opt) ? 'b' : 'span', null, `${idx + 1}. ${plainLabel(opt)}`),
      opt.detail ? h('small', null, opt.detail) : null))

      stream.append(h('div', { class: 'ch-msg' },
        h('div', { class: 'ch-av ch-av-a' }, 'A'),
        h('div', { class: 'ch-body' },
          h('div', { class: 'ch-ask', testid: 'channel-ask-block' },
            h('div', { class: 'ch-ask-q' }, dec.question || 'Agent needs your call'),
            h('div', { class: 'ch-ask-btns' }, btns)))))
    }
  }
  requestAnimationFrame(() => { stream.scrollTop = stream.scrollHeight })

  const busy = !!(ff?.busy || live?.busy || sess?.status === 'running')
  const workingBar = busy || sess?.decision ? h('div', { class: 'ch-working' },
    h('span', { class: ['ch-pulse', sess?.decision && 'ch-needs'] }),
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
    }, 'Stop') : null) : null

  const ta = h('textarea', {
    rows: '1',
    testid: 'channel-thread-input',
    placeholder: 'Reply in thread…',
    value: threadDraft,
    oninput: (e) => { threadDraft = e.target.value }
  })
  const sendBtn = h('button', { class: 'ch-send', type: 'button', testid: 'channel-thread-send' }, 'Reply')
  const doReply = async () => {
    const text = ta.value.trim()
    if (!text || !sid) return
    sendBtn.disabled = true
    try {
      await post(sessionPath(sid, '/send'), { text })
      threadDraft = ''
      ta.value = ''
      await loadThread(sid)
      await loadChannel(ch.id)
    } catch (err) {
      toast(err.message, { err: true })
    } finally {
      sendBtn.disabled = false
    }
  }
  sendBtn.addEventListener('click', doReply)
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); doReply() }
  })

  return h('aside', { class: 'ch-side ch-side-thread', testid: 'channel-side-thread' },
    h('div', { class: 'ch-shead' },
      h('button', { class: 'ch-back', type: 'button', onclick: () => set({ channelSide: null, channelThread: null }) }, `← #${ch.id}`),
      h('h2', null, 'Thread'),
      h('span', { class: 'ch-shead-sub' }, `#${ch.id} · ${ref(sid)}`),
      h('div', { class: 'ch-shead-right' },
        h('button', { class: 'ch-hbtn ch-close-desk', type: 'button', testid: 'channel-thread-close', onclick: () => set({ channelSide: null, channelThread: null }) }, '✕'))),
    stream,
    workingBar,
    h('div', { class: 'ch-dock' },
      h('div', { class: 'ch-box' },
        ta,
        h('div', { class: 'ch-bar' },
          h('span', { class: 'ch-hint' }, `Steers ${ref(sid)}`),
          sendBtn))))
}
