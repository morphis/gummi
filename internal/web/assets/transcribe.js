// transcribe.js — voice dictation in the web composer over Gummi's
// /api/transcribe/ws proxy to Puder (OpenAI Realtime transcription subset).
//
// Puder emits three transcription events per utterance:
//   - conversation.item.input_audio_transcription.partial   (whole unstable hypothesis)
//   - conversation.item.input_audio_transcription.delta     (stable prefix that stopped changing)
//   - conversation.item.input_audio_transcription.completed (final utterance text)
//
// Committed utterances and stable deltas land directly in #composer-input so
// the person can mix typing and dictation freely; the unstable partial tail is
// shown in the slim LIVE strip directly beneath the textarea until it locks in.

import { h, $, clear, icon } from './dom.js?v=__ASSET_V__'
import { on, state } from './store.js?v=__ASSET_V__'

const SAMPLE_RATE = 16000
const FINALIZE_TIMEOUT_MS = 4000
const WAVE_BARS = 7

let mode = 'idle' // idle | connecting | recording | finalizing
let ws = null
let stream = null
let audioCtx = null
let workletNode = null
let analyser = null
let meterRaf = 0
let timerId = 0
let finalizeTimer = 0
let startedAt = 0
let sendAfterFinalize = false

// Text tracking across a dictation session:
// baseText is what was in #composer-input when dictation started.
// committedText is every completed utterance so far in this dictation.
// activeDelta is the stable delta accumulated for the current utterance.
// activePartial is the latest whole-utterance hypothesis from Puder.
let baseText = ''
let committedText = ''
let activeDelta = ''
let activePartial = ''
let hadSpeech = false

const targets = new Set()
let activeTarget = null
let waveEl = null
let timeEl = null
let listenersWired = false

function wireGlobalListeners () {
  if (listenersWired) return
  listenersWired = true
  on(['workspace'], renderMicButtons)
  on(['sel', 'channel', 'channelThread'], () => { if (mode !== 'idle') cancel() })
  window.addEventListener('pagehide', () => { if (mode !== 'idle') cleanup() })

  document.addEventListener('keydown', (e) => {
    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.code === 'KeyM') {
      if (!isConfigured()) return
      const target = pickShortcutTarget()
      if (!target) return
      e.preventDefault()
      toggle(target)
      return
    }
    if (mode === 'recording' || mode === 'connecting') {
      if (e.key === 'Escape') {
        e.preventDefault()
        cancel()
      } else if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && activeTarget && document.activeElement === activeTarget.input) {
        e.preventDefault()
        stop(true)
      }
    } else if (mode === 'finalizing' && e.key === 'Escape') {
      e.preventDefault()
      cancel()
    }
  })
}

function isTargetVisible (t) {
  return Boolean(t?.composer?.isConnected && t.composer.offsetParent !== null)
}

function pickShortcutTarget () {
  if (activeTarget && isTargetVisible(activeTarget)) return activeTarget
  for (const t of targets) {
    if (t.input && document.activeElement === t.input && isTargetVisible(t)) return t
  }
  const visible = [...targets].filter(isTargetVisible)
  return visible[visible.length - 1] || null
}

// bindTranscribe attaches voice dictation to a composer shell:
// { composer, input, bar, mic, partial, rec, setText, setNote, submit }.
// Returns { destroy } to unbind when a dynamic shell (e.g. a channel thread)
// is torn down.
export function bindTranscribe (target) {
  if (!target?.mic) return { destroy () {} }
  wireGlobalListeners()
  if (!target.mic.querySelector('svg')) target.mic.append(icon('mic'))
  const onClick = () => toggle(target)
  target.mic.addEventListener('click', onClick)
  targets.add(target)
  renderMicButton(target)
  return {
    destroy () {
      target.mic.removeEventListener('click', onClick)
      targets.delete(target)
      if (activeTarget === target) {
        if (mode !== 'idle') cleanup()
        activeTarget = null
      }
    }
  }
}

export function initTranscribe (cb) {
  const mic = $('#composer-mic')
  if (!mic) return
  bindTranscribe({
    composer: $('#composer'),
    input: $('#composer-input'),
    bar: $('#composer .bar'),
    mic,
    partial: $('#composer-partial'),
    rec: $('#composer-rec'),
    ...(cb || {})
  })
}

export function isDictating () {
  return mode !== 'idle'
}

function isConfigured () {
  return Boolean(state.workspace?.transcribe)
}

function renderMicButton (target) {
  const mic = target?.mic
  if (!mic) return
  const active = activeTarget === target
  mic.hidden = !isConfigured()
  mic.classList.toggle('connecting', active && mode === 'connecting')
  mic.disabled = active && (mode === 'connecting' || mode === 'finalizing')
}

function renderMicButtons () {
  for (const t of [...targets]) {
    if (!t.mic?.isConnected) {
      targets.delete(t)
      continue
    }
    renderMicButton(t)
  }
}

function toggle (target) {
  if (mode === 'idle') {
    activeTarget = target
    start()
  } else if (activeTarget !== target) {
    cancel()
    activeTarget = target
    start()
  } else if (mode === 'recording' || mode === 'connecting') {
    stop(false)
  }
}

function joinParts (...parts) {
  let out = ''
  for (const raw of parts) {
    const p = (raw || '').trim()
    if (!p) continue
    if (!out) { out = p; continue }
    const sep = /[\s\n]$/.test(out) ? '' : ' '
    out += sep + p
  }
  return out
}

function syncTextarea () {
  const text = joinParts(baseText, committedText, activeDelta)
  activeTarget?.setText?.(text)
}

function renderPartial () {
  const el = activeTarget?.partial
  if (!el) return
  // Show only the unstable tail beyond what already committed into activeDelta.
  let tail = activePartial.trim()
  const deltaTrim = activeDelta.trim()
  if (deltaTrim && tail.toLowerCase().startsWith(deltaTrim.toLowerCase())) {
    tail = tail.slice(deltaTrim.length).trimStart()
  }
  clear(el)
  if (mode !== 'recording' || !tail) {
    el.hidden = true
    return
  }
  el.hidden = false
  el.append(
    h('span', { class: 'ptag' }, 'live'),
    h('span', { class: 'ptext' }, tail, h('span', { class: 'pcur', 'aria-hidden': 'true' }))
  )
}

function formatTime (sec) {
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${m}:${s < 10 ? '0' : ''}${s}`
}

function renderRecBar () {
  const composer = activeTarget?.composer
  const bar = activeTarget?.bar
  const rec = activeTarget?.rec
  if (!composer || !bar || !rec) return

  composer.classList.toggle('recording', mode === 'recording' || mode === 'connecting')
  composer.classList.toggle('finalizing', mode === 'finalizing')

  if (mode === 'idle') {
    bar.hidden = false
    rec.hidden = true
    clear(rec)
    waveEl = null
    timeEl = null
    renderPartial()
    renderMicButtons()
    return
  }

  bar.hidden = true
  rec.hidden = false
  clear(rec)

  if (mode === 'finalizing') {
    waveEl = null
    timeEl = null
    rec.className = 'rec-bar fin'
    rec.append(
      h('span', { class: 'fin-spin', 'aria-hidden': 'true' }),
      h('span', { class: 'fin-label' }, 'Finalizing transcript…'),
      h('div', { class: 'rec-actions' },
        h('button', { type: 'button', class: 'rec-cancel', onclick: () => cancel() }, 'Cancel')
      )
    )
    renderPartial()
    renderMicButtons()
    return
  }

  rec.className = 'rec-bar'
  const meta = state.workspace?.transcribe || {}
  const metaLabel = [meta.language || 'auto', meta.mode || 'clean'].join(' · ')
  waveEl = h('span', { class: 'rec-wave', 'aria-hidden': 'true' },
    ...Array.from({ length: WAVE_BARS }, () => h('i'))
  )
  timeEl = h('span', { class: 'rec-time' },
    mode === 'connecting' ? 'Connecting…' : formatTime(Math.floor((Date.now() - startedAt) / 1000))
  )

  const cancelBtn = h('button', {
    type: 'button',
    class: 'rec-cancel',
    testid: 'transcribe-cancel',
    title: 'Cancel dictation (Esc)',
    onclick: () => cancel()
  }, icon('close'), h('span', { class: 'lbl' }, 'Cancel'), h('kbd', { class: 'hide-s' }, 'Esc'))

  const doneBtn = h('button', {
    type: 'button',
    class: 'rec-done',
    testid: 'transcribe-done',
    title: 'Stop dictating',
    onclick: () => stop(false)
  }, icon('stop'), h('span', { class: 'lbl' }, 'Done'))

  const sendBtn = h('button', {
    type: 'button',
    class: 'rec-send',
    testid: 'transcribe-send',
    title: 'Stop and send (Enter)',
    'aria-label': 'Stop and send',
    onclick: () => stop(true)
  }, icon('send'))

  rec.append(
    h('span', { class: 'rec-dot', 'aria-hidden': 'true' }),
    waveEl,
    timeEl,
    h('span', { class: 'rec-meta hide-s' }, metaLabel),
    h('div', { class: 'rec-actions' }, cancelBtn, doneBtn, sendBtn)
  )
  renderPartial()
  renderMicButtons()
}

function startMeter () {
  if (!analyser) return
  const bins = new Uint8Array(analyser.frequencyBinCount)
  const tick = () => {
    if (mode !== 'recording') return
    analyser.getByteTimeDomainData(bins)
    let sum = 0
    for (let i = 0; i < bins.length; i++) {
      const v = (bins[i] - 128) / 128
      sum += v * v
    }
    const rms = Math.sqrt(sum / bins.length)
    const level = Math.min(1, rms * 4.5)
    if (waveEl) {
      const bars = waveEl.children
      const t = performance.now() * 0.008
      for (let i = 0; i < bars.length; i++) {
        const shape = 0.55 + 0.45 * Math.sin(t + i * 1.15)
        const hPx = Math.max(4, Math.round(4 + level * 15 * shape))
        bars[i].style.setProperty('height', `${hPx}px`)
      }
    }
    meterRaf = requestAnimationFrame(tick)
  }
  meterRaf = requestAnimationFrame(tick)
}

async function start () {
  if (!isConfigured() || mode !== 'idle' || !activeTarget) return
  if (!navigator.mediaDevices?.getUserMedia) {
    activeTarget.setNote?.('Microphone capture is not available in this browser context (HTTPS or localhost is required).', 'warn')
    return
  }

  activeTarget.setNote?.('')
  baseText = activeTarget.input?.value || ''
  committedText = ''
  activeDelta = ''
  activePartial = ''
  hadSpeech = false
  sendAfterFinalize = false
  mode = 'connecting'
  startedAt = Date.now()
  renderRecBar()

  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: 1,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true
      }
    })
  } catch (err) {
    cleanup()
    const denied = err?.name === 'NotAllowedError' || err?.name === 'PermissionDeniedError'
    activeTarget?.setNote?.(
      denied
        ? 'Microphone access is blocked in this browser. Allow it in site settings to dictate.'
        : `Could not open microphone: ${err?.message || err}`,
      'warn'
    )
    return
  }

  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const wsURL = `${proto}//${location.host}/api/transcribe/ws?sample_rate=${SAMPLE_RATE}`
  try {
    ws = new WebSocket(wsURL)
    ws.binaryType = 'arraybuffer'
  } catch (err) {
    cleanup()
    activeTarget?.setNote?.(`Could not open transcription socket: ${err?.message || err}`, 'err')
    return
  }

  ws.addEventListener('open', async () => {
    if (mode !== 'connecting') return
    const meta = state.workspace?.transcribe || {}
    const tr = { transcript_mode: meta.mode || 'clean' }
    if (meta.language) tr.language = meta.language
    ws.send(JSON.stringify({
      type: 'transcription_session.update',
      session: {
        input_audio_sample_rate: SAMPLE_RATE,
        input_audio_transcription: tr
      }
    }))

    try {
      await startAudioGraph()
    } catch (err) {
      cleanup()
      activeTarget?.setNote?.(`Audio capture failed: ${err?.message || err}`, 'err')
      return
    }

    mode = 'recording'
    startedAt = Date.now()
    renderRecBar()
    startMeter()
    timerId = setInterval(() => {
      if (timeEl && mode === 'recording') {
        timeEl.textContent = formatTime(Math.floor((Date.now() - startedAt) / 1000))
      }
    }, 500)
  })

  ws.addEventListener('message', (e) => {
    if (typeof e.data !== 'string') return
    let ev
    try { ev = JSON.parse(e.data) } catch { return }
    handleEvent(ev)
  })

  ws.addEventListener('error', () => {
    if (mode === 'idle') return
    const wasConnecting = mode === 'connecting'
    cleanup()
    activeTarget?.setNote?.(
      wasConnecting
        ? 'Could not connect to the transcription server — check Settings → Voice transcription.'
        : 'Transcription connection was interrupted.',
      'err'
    )
  })

  ws.addEventListener('close', (e) => {
    if (mode === 'idle') return
    const shouldSend = mode === 'finalizing' && sendAfterFinalize
    if (mode === 'recording' && e.code !== 1000) {
      cleanup()
      activeTarget?.setNote?.(e.reason || 'Transcription session closed unexpectedly.', 'err')
      return
    }
    finish(shouldSend)
  })
}

async function startAudioGraph () {
  const Ctx = window.AudioContext || window.webkitAudioContext
  audioCtx = new Ctx()
  if (audioCtx.state === 'suspended') await audioCtx.resume()

  const source = audioCtx.createMediaStreamSource(stream)
  analyser = audioCtx.createAnalyser()
  analyser.fftSize = 256
  source.connect(analyser)

  await audioCtx.audioWorklet.addModule('/assets/pcm-worklet.js?v=__ASSET_V__')
  workletNode = new AudioWorkletNode(audioCtx, 'pcm-capture')
  workletNode.port.onmessage = (e) => {
    if (mode === 'recording' && ws && ws.readyState === WebSocket.OPEN) {
      ws.send(e.data)
    }
  }
  source.connect(workletNode)
}

function handleEvent (ev) {
  switch (ev?.type) {
    case 'input_audio_buffer.speech_started':
      hadSpeech = true
      break
    case 'conversation.item.input_audio_transcription.partial':
      hadSpeech = true
      activePartial = ev.transcript || ''
      renderPartial()
      break
    case 'conversation.item.input_audio_transcription.delta':
      hadSpeech = true
      if (ev.delta) {
        activeDelta += ev.delta
        syncTextarea()
        renderPartial()
      }
      break
    case 'conversation.item.input_audio_transcription.completed': {
      const text = (ev.transcript || '').trim()
      if (text) {
        committedText = joinParts(committedText, text)
      }
      activeDelta = ''
      activePartial = ''
      syncTextarea()
      renderPartial()
      if (mode === 'finalizing') {
        finish(sendAfterFinalize)
      }
      break
    }
    case 'conversation.item.input_audio_transcription.failed':
    case 'error': {
      const msg = ev?.error?.message || 'Transcription failed.'
      if (mode === 'finalizing') {
        finish(false)
      } else {
        cleanup()
      }
      activeTarget?.setNote?.(msg, 'err')
      break
    }
  }
}

function stopAudioCapture () {
  cancelAnimationFrame(meterRaf)
  meterRaf = 0
  clearInterval(timerId)
  timerId = 0
  if (workletNode) {
    try { workletNode.disconnect() } catch {}
    workletNode = null
  }
  if (audioCtx) {
    try { audioCtx.close() } catch {}
    audioCtx = null
  }
  analyser = null
  if (stream) {
    for (const t of stream.getTracks()) t.stop()
    stream = null
  }
}

function stop (andSend) {
  if (mode === 'connecting') {
    cancel()
    return
  }
  if (mode !== 'recording') return

  sendAfterFinalize = Boolean(andSend)
  stopAudioCapture()

  // If we have an open socket and any speech or live partial, commit the buffer
  // so Puder flushes the final utterance before we close.
  if (ws && ws.readyState === WebSocket.OPEN && (hadSpeech || activePartial || activeDelta)) {
    mode = 'finalizing'
    renderRecBar()
    try {
      ws.send(JSON.stringify({ type: 'input_audio_buffer.commit' }))
    } catch {
      finish(sendAfterFinalize)
      return
    }
    finalizeTimer = setTimeout(() => {
      if (mode === 'finalizing') {
        if (activePartial && !activeDelta) {
          committedText = joinParts(committedText, activePartial)
        } else if (activeDelta) {
          committedText = joinParts(committedText, activeDelta)
        }
        activeDelta = ''
        activePartial = ''
        syncTextarea()
        finish(sendAfterFinalize)
      }
    }, FINALIZE_TIMEOUT_MS)
  } else {
    finish(sendAfterFinalize)
  }
}

function finish (andSend) {
  const target = activeTarget
  const input = target?.input
  cleanup()
  if (andSend) {
    target?.submit?.()
  } else if (input) {
    input.focus()
    input.setSelectionRange(input.value.length, input.value.length)
  }
}

function cancel () {
  const target = activeTarget
  const restoreBase = baseText
  cleanup()
  target?.setText?.(restoreBase)
  target?.input?.focus()
}

function cleanup () {
  clearTimeout(finalizeTimer)
  finalizeTimer = 0
  stopAudioCapture()
  if (ws) {
    try { ws.close(1000, 'done') } catch {}
    ws = null
  }
  mode = 'idle'
  activeDelta = ''
  activePartial = ''
  hadSpeech = false
  sendAfterFinalize = false
  renderRecBar()
}
