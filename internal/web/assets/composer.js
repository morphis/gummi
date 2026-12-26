// composer.js — the line under the thread, and the sentence under it that
// says what enter will do. The server classifies every line exactly as the
// TUI would (POST …/composer, asked as the person types, debounced) and the
// page shows what it said. With a decision pinned, a line the server reads
// as an answer goes with the decision: enter answers it, and the sentence
// is the highlighted option (relabelled once words are typed; typing moves
// the highlight to the answer that takes words). Any other line — a
// command, a line for the menu — is sent as a line.
//
// A sent line can come back: "busy" (the agent is mid-turn) puts it back in
// the field with a note, "menu" opens the session's actions, "newsession" opens
// a new session's draft with the line in its composer.
//
// With a session draft open (session.js) there is no session yet: the line is
// the session's first message, and sending it creates the session.

import { h, $, clear, sessionName, icon, isMobile } from './dom.js?v=__ASSET_V__'
import { get, post, sessionPath, uploadAttachment } from './api.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { answer, openDecision, wordsOption, highlight, enterSays, sentence, togglePick, NONE } from './decision.js?v=__ASSET_V__'
import { openActions } from './head.js?v=__ASSET_V__'
import { newSession, startSession, draftTakesImages, openEffortPicker, setDraftEffort } from './session.js?v=__ASSET_V__'
import { runAction } from './actions.js?v=__ASSET_V__'
import { sendOut, sendTaken, sendFailed } from './selection.js?v=__ASSET_V__'
import { initTranscribe, isDictating } from './transcribe.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'

let classify = true // POST …/composer is answered by this server
let said = null // { id, text, says, route } for the open session
let draftSaid = null // { text, completions } for the new-session draft
let timer = 0
let sending = false
// enter was pressed again while a line was still being sent
let again = false
let ctxRef = {}
let noteText = ''
// attachments pending on the composer: {id, name, mediaType, size,
// pending, error}. id is set once the upload answers; pending/error are
// upload-in-flight state a send must wait out (or refuse to send with).
let attachments = []
// the project commands a half-typed "/word" could become (Composer
// .Completions), as last offered, and which one tab would take
let offered = []
let pick = 0
let compDone = null

export function initComposer (ctx) {
  ctxRef = ctx
  const input = $('#composer-input')
  input.addEventListener('input', () => {
    autosize()
    set({ draft: input.value })
    const d = openDecision()
    if (d && input.value.trim()) {
      const w = wordsOption()
      if (w >= 0 && !d.options[state.hi]?.words) highlight(w, 'aim')
    }
    if (noteText) setNote('')
    ask()
    renderSays()
  })
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      if (isDictating()) return
      e.preventDefault()
      submit()
      return
    }
    if (offered.length && !$('#composer-complete').hidden) {
      if (e.key === 'Tab' && !e.shiftKey) { e.preventDefault(); complete(offered[pick]); return }
      if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        e.preventDefault()
        pick = (pick + (e.key === 'ArrowDown' ? 1 : -1) + offered.length) % offered.length
        renderCompletions()
        return
      }
      if (e.key === 'Escape') { offered = []; renderCompletions(); return }
    }
    if (e.key === 'Escape') { input.blur(); return }
    const d = openDecision()
    if (d && !input.value) {
      if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        e.preventDefault()
        const n = d.options.length
        const down = e.key === 'ArrowDown'
        // with nothing highlighted, down starts at the top and up at the foot
        highlight(state.hi < 0 ? (down ? 0 : n - 1) : (state.hi + (down ? 1 : -1) + n) % n)
      } else if (/^[1-9]$/.test(e.key) && +e.key <= d.options.length) {
        e.preventDefault()
        highlight(+e.key - 1)
      } else if (e.key === ' ' && d.multi && d.options[state.hi] && !d.options[state.hi].chat) {
        e.preventDefault()
        togglePick(d.options[state.hi].id)
      }
    }
  })
  $('#send').addEventListener('click', () => { if (stoppable()) stopTurn(); else submit() })
  $('#composer-attach').append(icon('clip'))
  on(['live', 'session'], renderSend)
  $('#composer-attach').addEventListener('click', () => $('#composer-file').click())
  $('#composer-file').addEventListener('change', (e) => {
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
  on(['sel'], () => { clearComposer(); said = null; draftSaid = null; setNote('') })
  on(['session', 'hi', 'conn', 'picked', 'sessionDraft'], renderSays)
  on(['session', 'sessionDraft'], renderAttachButton)
  ctx.clearComposer = clearComposer
  ctx.restoreComposer = restore
  // a line enter would otherwise have given to an answer that takes no
  // words goes as a line (decision.js answer)
  ctx.submitLine = () => submit({ asLine: true })
  renderSays()
  renderAttachButton()
  initTranscribe({
    setText: (text) => restore(text),
    setNote: (text, tone) => setNote(text, tone),
    submit: () => submit()
  })
}

export function clearComposer () {
  const input = $('#composer-input')
  input.value = ''
  set({ draft: '' })
  autosize()
  attachments = []
  renderChips()
  renderSays()
}

// renderAttachButton shows the paperclip only when the turn this line
// would produce can take images — a control the backend would refuse is
// worse than none, since it invites a line that comes straight back. On
// a session that is its agent's live answer (Composer.Images). With a
// session draft open there is no session yet, and the first message is what
// mints one: the draft's pair answers structurally (draftTakesImages),
// and an agent that cannot take the images natively still gets each one
// by its path, so nothing is refused here.
function renderAttachButton () {
  $('#composer-attach').hidden = !state.session?.composer?.images && !draftTakesImages()
}

// addFiles uploads each file (POST /api/attachments) and tracks it as a
// chip from the moment it is picked/pasted/dropped, not once the upload
// answers — so a slow upload still shows something landed.
async function addFiles (files) {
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

function removeAttachment (chip) {
  attachments = attachments.filter((a) => a !== chip)
  renderChips()
}

function renderChips () {
  const box = $('#composer-chips')
  clear(box)
  box.hidden = attachments.length === 0
  for (const a of attachments) {
    box.append(h('span', { class: ['chip', a.error && 'err', a.pending && 'pending'] },
      a.pending ? 'Uploading…' : (a.error || a.name),
      h('button', { type: 'button', title: 'Remove', onclick: () => removeAttachment(a) }, '×')
    ))
  }
}

// restoreComposer puts text back in the composer to be edited and sent.
export function restoreComposer (text) { restore(text) }

// clearSent takes a line that has gone out of the composer — and the
// attachments that went with it — unless the person has typed another
// line over it since, which stays.
function clearSent (text, ids = []) {
  if (state.draft.trim() === text) { clearComposer(); return }
  attachments = attachments.filter((a) => !ids.includes(a.id))
  renderChips()
  renderSays()
}

function restore (text) {
  const input = $('#composer-input')
  input.value = text
  set({ draft: text })
  autosize()
  renderSays()
}

function autosize () {
  const i = $('#composer-input')
  i.style.setProperty('height', 'auto')
  i.style.setProperty('height', Math.min(i.scrollHeight, 160) + 'px')
}

// setNote shows a line under the composer about the last send (a line
// handed back, a refusal). It clears once the person types again.
function setNote (text, tone = 'warn') {
  noteText = text
  const el = $('#composer-note')
  if (!el) return
  clear(el)
  el.hidden = !text
  el.className = `cnote ${tone}`
  if (text) el.append(text)
}

// ask has the server classify the line, debounced. A draft has no session
// to classify a line against, so it asks the draft composer instead: what
// a "/word" in a new session could become (the swarm command lives here —
// a swarm starts with the session it mints).
function ask () {
  clearTimeout(timer)
  if (!classify) return
  if (!state.sel) { askDraft(); return }
  const id = state.sel
  const text = state.draft
  if (!text.trim()) return
  timer = setTimeout(() => classifyNow(id, text).then(renderSays), 180)
}

async function classifyNow (id, text) {
  if (said && said.id === id && said.text === text) return said
  try {
    const c = await post(sessionPath(id, 'composer'), { text })
    if (state.sel === id && state.draft === text) said = { id, text, ...c }
    return { id, text, ...c }
  } catch (err) {
    if (err.notBuilt) classify = false
    return null
  }
}

// askDraft completes a draft's half-typed "/word" off the server, the same
// list the TUI's draft offers; a draft line itself needs no routing, so
// nothing else is asked.
function askDraft () {
  const text = state.draft
  if (!text.trim()) { draftSaid = null; renderSays(); return }
  if (draftSaid && draftSaid.text === text) return
  timer = setTimeout(async () => {
    try {
      const c = await get('/api/draft/composer?text=' + encodeURIComponent(text))
      if (!state.sel && state.draft === text) { draftSaid = { text, ...c }; renderSays() }
    } catch {}
  }, 180)
}

// current is what the server said about the line in the field, if it has.
function current () {
  if (!state.draft.trim()) return state.session?.composer || null
  if (!state.sel) return draftSaid && draftSaid.text === state.draft ? draftSaid : null
  return said && said.id === state.sel && said.text === state.draft ? said : null
}

// completing puts the command's "/name " in the field, ready for its
// arguments, and asks the server about the line it now is.
function complete (c) {
  if (!c) return
  const input = $('#composer-input')
  // a file replaces only the "@word" the line ends with
  const text = c.text.startsWith('@') ? state.draft.replace(/@\S*$/, '') + c.text : c.text
  input.value = text
  set({ draft: text })
  offered = []
  autosize()
  input.focus()
  ask()
  renderSays()
}

// renderCompletions lists the commands a "/word" could become. While the
// server has not yet answered for the line in the field, the last list
// narrows to what the word still matches, so it does not flicker away
// between keystrokes.
function renderCompletions (c) {
  const box = $('#composer-complete')
  const draft = state.draft || ''
  if (c) offered = c.completions || []
  else if (/^\/effort\s+\S*$/i.test(draft)) offered = offered.filter((o) => o.text.toLowerCase().startsWith(draft.toLowerCase()))
  else if (/^\/\S*$/.test(draft)) offered = offered.filter((o) => o.text.toLowerCase().startsWith(draft.toLowerCase()))
  else if (/(^|\s)@\S*$/.test(draft)) {
    const w = draft.match(/@(\S*)$/)[1].toLowerCase()
    offered = offered.filter((o) => o.text.startsWith('@') && o.text.toLowerCase().includes(w))
  } else offered = []
  if (pick >= offered.length) pick = 0
  clear(box)
  box.hidden = offered.length === 0
  if (offered.length && !compDone) {
    compDone = pushLayer(() => { compDone = null; offered = []; renderCompletions() })
  } else if (!offered.length && compDone) {
    const d = compDone
    compDone = null
    d()
  }
  const GROUP = { session: 'Session', project: 'Project', agent: 'Agent' }
  offered.forEach((o, i) => {
    // a heading where the kind of command changes
    if (GROUP[o.group] && o.group !== offered[i - 1]?.group) box.append(h('div', { class: 'cgroup', 'aria-hidden': 'true' }, GROUP[o.group]))
    box.append(h('button', {
      type: 'button',
      role: 'option',
      'aria-selected': String(i === pick),
      tabindex: '-1',
      onmousedown: (e) => e.preventDefault(),
      onclick: () => complete(o)
    }, h('b', null, o.text.trim()), o.detail ? h('span', null, o.detail) : null))
  })
}

// While a turn runs and nothing is typed, send is stop.
function stopAction () { return state.session?.actions?.find(a => a.id === 'pause') }
function stoppable () {
  return !!state.sel && !state.draft.trim() && !openDecision() && state.session?.status === 'running' && !!stopAction()
}
function stopTurn () { runAction(state.session, stopAction()) }

function renderSend () {
  const btn = $('#send')
  const stop = stoppable()
  const label = stop ? 'Stop this turn' : 'Send'
  if (btn.dataset.stop !== String(stop)) {
    btn.dataset.stop = String(stop)
    clear(btn).append(icon(stop ? 'stop' : 'up'), h('span', { class: 'sr-only' }, stop ? 'Stop' : 'Send'))
  }
  btn.title = label
  btn.setAttribute('aria-label', label)
  if (stop) btn.disabled = state.conn !== 'live'
  const d = openDecision()
  const n = d ? Math.min(d.options.filter(o => !o.chat).length, 9) : 0
  const k = (t) => h('kbd', null, t)
  clear($('#hints')).append(...(n > 1 ? [k('1'), '–', k(String(n)), ' pick · '] : []), k('↵'), ' send · ', k('/'), ' commands · ', k('@'), ' files')
}

function renderSays () {
  queueMicrotask(renderSend)
  const says = $('#enter-says')
  const btn = $('#send')
  const box = $('#composer')
  const offline = state.conn !== 'live'
  const d = openDecision()
  const c = current()
  renderCompletions(state.draft.trim() ? c : { completions: [] })
  box.classList.remove('said')
  box.dataset.route = c?.route || ''
  btn.disabled = offline || sending || (!state.session && !state.sessionDraft)
  $('#composer-input').placeholder = placeholder()
  if (offline) {
    says.textContent = 'answers and messages wait until the workspace reconnects'
    return
  }
  if (state.sessionDraft) {
    says.textContent = state.draft.trim() ? 'starts the session with this message' : 'type what the session should do'
    return
  }
  // with a decision pinned, a line that answers goes with it — but a
  // slash line never answers (the server refuses a command as an answer),
  // so it keeps the command's own wording even before the server has
  // classified it
  if (d && (!state.draft.trim() || (!c && !state.draft.trim().startsWith('/')) || c?.route === 'answer')) {
    // the button is always Send — what it sends is the line beside it,
    // which names the answer enter gives
    const label = enterSays(d)
    says.textContent = label === NONE ? label : `answers “${label}”`
    return
  }
  let line = c?.says || ''
  if (!line) line = state.draft.trim() ? 'sends your message' : 'type a message or a command'
  says.textContent = line
}

// placeholder names who a line goes to: a session's agent by name, since a
// session is one agent and the person picked it.
function placeholder () {
  if (state.sessionDraft) return isMobile() ? 'What should it do?' : 'What should it do? The first message starts the session'
  if (openDecision()) return isMobile() ? 'Your own answer…' : 'Answer, or tell the agent something else…'
  if (state.session?.status === 'running') return 'Steer the agent…'
  const s = state.session?.model
  return 'Message the agent…'
}

async function submitDraft (text, atts = []) {
  if (!text || sending) return
  if (/^\/effort(?:\s+.*)?$/i.test(text)) {
    const arg = text.replace(/^\/effort/i, '').trim()
    if (!arg) { clearComposer(); openEffortPicker(); return }
    const res = setDraftEffort(arg)
    if (res.err) { setNote(res.err, 'err'); return }
    clearComposer()
    setNote('')
    return
  }
  if (state.conn !== 'live') { toast('Messages wait until the workspace reconnects'); return }
  sending = true
  renderSays()
  try {
    await startSession(text, atts)
    clearSent(text, atts)
    setNote('')
  } catch (err) {
    setNote(sentence(err.data?.error || err.message), 'err')
  } finally {
    sending = false
    renderSays()
  }
}

// unknownCommand is the word of a "/word" line that names nothing here:
// no entry of the session's menu starts with it (by id or label, the match
// the menu itself ranks by) and the server, asked about the line (c),
// offered no command it could become — its completions carry the verbs'
// other names ("/land" for merge) and a session's project commands. ''
// for a line that names one, is no command at all, or was never asked
// about: a word is only called unknown on the server's say.
function unknownCommand (text, c) {
  const m = /^\/(\S+)$/.exec(String(text).trim())
  if (!m || !c) return ''
  const word = m[1].toLowerCase()
  const menu = (state.session?.actions || []).some(a => a.id.toLowerCase().startsWith(word) || a.label.toLowerCase().startsWith(word))
  const offered = (c.completions || []).some(o => o.text.trim().toLowerCase().startsWith('/' + word))
  return menu || offered ? '' : m[1]
}

async function submit ({ asLine = false, confirm = '' } = {}) {
  const d = openDecision()
  const text = state.draft.trim()
  if (d && !text) { answer(); return }
  if (attachments.some((a) => a.pending)) { setNote('Still uploading an image — wait a moment and send again.', 'info'); return }
  if (attachments.some((a) => a.error)) { setNote('Remove the failed attachment before sending.', 'err'); return }
  if (state.sessionDraft) return submitDraft(text, attachments.map((a) => a.id))
  // the button's own rule: no session on screen (deleted, or not loaded
  // yet), nothing to send it to — the line stays where it is
  if (!text || !state.sel || !state.session) return
  if (/^\/effort$/i.test(text) && state.session?.actions?.some(a => a.id === 'effort')) {
    clearComposer()
    setNote('')
    openEffortPicker()
    return
  }
  // enter on a line typed while the last one is still on its way: it goes
  // once that one has answered, rather than being dropped
  if (sending) { again = true; return }
  if (state.conn !== 'live') { toast('Messages wait until the workspace reconnects'); return }
  const id = state.sel
  if (d && !asLine) {
    // enter was pressed before the line was classified: ask now
    const c = current() || await classifyNow(id, state.draft)
    if (!c) {
      // never guess: a guess here would give the pinned decision's
      // highlighted answer for a line meant as words
      setNote('Could not tell what enter would do with that line — it is still here; try again.', 'err')
      return
    }
    if (c.route === 'answer') { answer(); return }
  }
  // what the server said of a "/word" line, for the word it may not know
  // (unknownCommand); asked now when enter beat the classification
  const asked = text.startsWith('/') && classify ? current() || await classifyNow(id, state.draft) : null
  sending = true
  renderSays()
  // a line of words is drawn in the thread as it goes, not a round trip
  // later; a command never reaches the conversation, so it is not
  if (!text.startsWith('/')) sendOut(id, text)
  try {
    // sent against the stop the page shows: a line meant for it is not
    // routed at another the session has moved to since (409 "moved")
    const body = { text }
    if (d?.against?.token) body.against = d.against.token
    if (attachments.length) body.attachments = attachments.map((a) => a.id)
    if (confirm) body.confirm = confirm
    const r = await post(sessionPath(id, 'send'), body)
    sendTaken(['freeform', 'steer'].includes(r?.route))
    if (r?.route === 'menu') {
      // the line names something in the session's menu: hand it over — the
      // menu opens on the entries the line names, the composer lets the
      // line go (the TUI's own "/" does the same), and enter again on the
      // focused entry runs it
      if (r.session && state.sel === id) set({ session: r.session })
      // a "/word" that names nothing on this session is said: the menu opens
      // on everything it offers, which is no answer to the word typed
      const word = unknownCommand(text, asked)
      if (!openActions(text)) return
      clearSent(text, body.attachments)
      if (word) setNote(`/${word} is not a command on ${sessionName(id)} — the session's menu shows what is.`, 'info')
      return
    }
    // what was sent leaves the composer; a line typed since stays in it
    clearSent(text, body.attachments)
    setNote('')
    if (r?.session && state.sel === id) set({ session: r.session })
    // a message, a steer or an answer shows in the thread at once, so it
    // needs no toast saying it went; a line that leaves nothing there does
    const where = { verb: 'Ran the command', read: 'Sent — the workspace reads it to place it' }[r?.route]
    if (where) toast(where)
    ctxRef.refresh?.(id)
  } catch (err) {
    sendFailed()
    // a line typed since this one failed waits for the person's own enter
    again = false
    const e = err.data || {}
    if (err.status === 409 && e.error === 'busy') {
      if (!state.draft.trim() || state.draft.trim() === text) restore(e.text || text)
      setNote('The agent is mid-turn — your line is back here. Send it again when this turn ends.')
    } else if (err.status === 409 && e.error === 'newsession') {
      newSession(e.text || text)
      setNote('That reads as separate work — it is the first message of a new session now. Send it to start one.', 'info')
    } else if (err.status === 409 && e.error === 'moved') {
      setNote(`${sessionName(id)} moved since you read it — your line is still here. Read it again, then send it if it still holds.`)
      ctxRef.refresh?.(id)
    } else if (err.status === 409 && e.error === 'confirm' && e.confirm) {
      // the workspace's own question, answered where decisions' are: its yes
      // sends the same line again with the token
      set({ decConfirm: { question: sentence(e.text) || `${text}?`, yes: `Yes, ${text.replace(/^\//, '')}`, go: () => submit({ asLine: true, confirm: e.confirm }) } })
    } else if (err.status === 409 && (e.error === 'needs' || e.error === 'confirm')) {
      setNote(sentence(e.text) || err.message, 'info')
    } else if (err.notBuilt && err.status !== 404) {
      toast('Sending from the web is not available yet')
    } else {
      setNote(sentence(err.message), 'err')
    }
  } finally {
    sending = false
    renderSays()
    if (again) { again = false; submit() }
  }
}
