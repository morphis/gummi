// decision.js — the session's pinned decision: its question, the revision it
// was raised against, and numbered answers (options are the server's,
// regenerated on every read; the page never invents one). Answering sends
// the decision's ref, the option id (several, comma-separated, for a
// question that takes more than one), any words, and the against token.
//
// The server can refuse an answer with a 409 that says why, or stop at a
// question (a 202, which api.js throws the same way), and each gets its
// own treatment rather than a bare error:
//
//   answered  someone else got there first: say who, and what they said
//   moved     the session moved under the page: say so, and show it as it is
//   confirm   the flow stops at a question the TUI would ask (y/n): ask it
//             here — the server's words — and send the same answer again with
//             the token the question came with
//   needs     the answer needs words it did not carry: say what, and put
//             the reader in the composer
//   newsession   the words read as separate work: open a new session's draft
//                with them in its composer
//   busy      the agent is mid-turn: the words go back in the composer
//
// Also here: the "also needs you" chip shown after an answer, and the
// phone's docked decision bar.

import { $, h, clear, icon, ago, decisionWord, decisionColor, needsColor, isMobile, plural, sessionName } from './dom.js?v=__ASSET_V__'
import { post, sessionPath } from './api.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'
import { on, set, state, rows, row } from './store.js?v=__ASSET_V__'
import { toast, hush } from './toast.js?v=__ASSET_V__'
import { isRecommended, plainLabel, splitQuestion } from './question.js?v=__ASSET_V__'
import { newSession } from './session.js?v=__ASSET_V__'

// paras sets a question's lines as paragraphs, so a long one reads as
// separate thoughts rather than one block.
const paras = (t) => { const ps = t.split(/\n\s*\n|\n/).filter(x => x.trim()); return ps.length > 1 ? ps.map(x => h('p', null, x)) : t }

let ctx = {}
let answering = false
// A decision that has just appeared is not a bare enter's to answer yet: a
// second press meant for the answer before it (a double enter, a key held
// a moment too long) would otherwise give the new question its first
// answer unread. A person's own choice on it (a click, an arrow, a digit)
// or words typed for it are read, and answer at once.
const SETTLE_MS = 800
let shownAt = 0
// replacedAt: when a press's own answer last replaced the decision on the
// open session (its reply, or the stop that came a moment after it). A press
// arriving that soon is the second click of a double click, aimed at the
// answer before it. A decision that arrived any other way — the session just
// opened, a chip raised by a line sent — answers at once.
let replacedAt = 0
let pressed = { busy: false, done: 0 }
// held: the decision changed under words typed for the one before it.
// The next enter only says so; the one after sends them to the new one.
let held = false
// explained: a refusal just said why the decision changed under this
// page's answer (answered first, moved). The change itself, arriving a
// moment later, keeps that note rather than replacing it.
let explained = null
const EXPLAINED_MS = 10000

export function initDecision (c) {
  window.addEventListener('resize', placeCard)
  ctx = c
  on(['session', 'hi', 'conn', 'sel', 'picked', 'decNote', 'decConfirm', 'decAll'], renderDecision)
  on(['showNext', 'workspace', 'sel'], renderNext)
  on(['session', 'hi', 'conn', 'view', 'mdecOpen', 'sel', 'picked', 'decNote', 'decConfirm', 'showNext', 'workspace'], renderMdec)
  on(['mdecOpen', 'view'], syncMdecLayer)
  window.addEventListener('resize', syncMdecLayer)
  // a note is about the session it was said on
  on(['sel'], () => { explained = null; set({ decNote: null, decConfirm: null, picked: [], hiUser: false }) })
  // a different decision (or none) drops what was picked for the last one,
  // and the highlight goes back to its first answer as the TUI's cursor
  // does: a row chosen for one question is never enter's answer to the next.
  // A decision is a different one when its ref changes, and also when its
  // against token does: a decision keeps its ref while another viewer's answer
  // ("stop here" parks it) swaps its answer set and revision under the
  // page, and the token names both
  let ref = null
  let token = null
  let refSession = null
  on(['session'], () => {
    const d = openDecision()
    const r = d?.ref || null
    const t = d?.against?.token || null
    if (r !== ref || (r !== null && t !== token)) {
      // a decision that changed under an answer the person had chosen is
      // said, not silently swapped: what they chose was for the old one
      const sameSession = refSession === state.sel
      const same = ref !== null && sameSession && !answering
      const chose = same && state.hiUser
      // words typed for the old decision are aimed at whichever answer
      // takes words in the new one: a reply to a question someone else
      // answered would go as a rework of the plan, say, unannounced
      const wrote = same && !chose && !!state.draft.trim()
      replacedAt = ref !== null && sameSession && (pressed.busy || Date.now() - pressed.done < SETTLE_MS) ? Date.now() : 0
      ref = r
      token = t
      refSession = state.sel
      shownAt = Date.now()
      // a refusal that already said what happened (who answered first, or
      // that the session moved) is not covered by a second, vaguer note
      const told = !!explained && explained.session === state.sel && Date.now() - explained.at < EXPLAINED_MS
      // the row the person chose is not moved onto another answer of the
      // new set (the same place in a new list is a different answer):
      // nothing is highlighted until they choose again, so enter cannot
      // give an answer they never picked
      set({ picked: [], decConfirm: null, decAll: false, hi: chose || told ? -1 : 0, hiUser: false })
      if (chose && !told) note(`${sessionName(state.sel)} moved while you were choosing — read it again, then answer.`, { tone: 'warn', testid: 'decision-moved' })
      else if (wrote && !told) note(`${sessionName(state.sel)} moved while you were writing — read it again; your words are still here.`, { tone: 'warn', testid: 'decision-moved' })
      // kept across the session's next moves (it may run a while before its
      // next decision), dropped with the session
      held = wrote || (held && sameSession)
    }
  })
  on(['draft'], () => { if (!state.draft.trim()) held = false })
  window.addEventListener('resize', () => { renderDecision(); renderMdec() })
}

export function openDecision () { return state.session?.decision || null }

// highlight moves the highlight. by is 'user' for a person's own choice
// (a click, an arrow, a digit) and anything else for the page's aim (the
// row that takes the words being typed); only a person's own choice lets
// enter or a press answer a decision that has just appeared.
export function highlight (i, by = 'user') {
  const d = openDecision()
  if (!d || i < 0 || i >= d.options.length) return
  set({ hi: i, hiUser: by === 'user' || (state.hiUser && state.hi === i) })
}

// wordsOption is the first answer that takes a note, or -1.
export function wordsOption () {
  const d = openDecision()
  return d ? d.options.findIndex(o => o.words) : -1
}

// note shows a line above the decision (or in its place, once the decision
// has gone): what happened to the last answer.
export function note (text, { tone = 'info', testid = 'decision-note' } = {}) {
  if (text) hush(text)
  set({ decNote: text ? { text, tone, testid } : null })
}

// lead is the answer a phone offers as one button: the decision's first,
// which is the one its asker leads with and enter gives untouched. A
// question that takes several answers has none, nor has one whose first
// answer is words to write or cannot be undone — those are read as a list.
function lead (d) {
  const o = d.options[0]
  return !d.multi && o && !o.chat && !o.words && !o.danger ? o : null
}

// brief is the pinned decision on a phone before "More" is pressed: its
// lead as one button, the other answers folded behind it. The highlight
// off the lead (a key, or a decision that moved) shows the list.
function brief (d) {
  // the docked sheet shows every answer
  return false && d
}

// pickable: a multi-pick question's own options (never its chat row).
function pickable (d, o) { return d.multi && !o.chat }

function optionButtons (d, compact) {
  const offline = state.conn !== 'live'
  const picked = state.picked || []
  return h('div', { class: 'opts', role: 'group', 'aria-label': d.multi ? 'Answers — pick any' : 'Answers' }, d.options.map((o, i) => h('button', {
    class: ['opt', i === state.hi && 'hi', isRecommended(o) && 'rec', o.chat && 'chat', o.danger && 'danger', pickable(d, o) && 'pick', picked.includes(o.id) && 'picked'],
    type: 'button',
    data: { i: String(i) },
    testid: `${compact ? 'mdec' : 'decision'}-option-${o.id}`,
    disabled: offline || answering,
    'aria-pressed': String(pickable(d, o) ? picked.includes(o.id) : i === state.hi),
    title: o.detail || plainLabel(o),
    onclick: () => onOption(i, compact)
  },
  h('span', { class: 'k', 'aria-hidden': 'true' }, pickable(d, o) && picked.includes(o.id) ? '✓' : String(i + 1)),
  h('span', { class: 'l' }, h('b', null, plainLabel(o)), h('span', { class: 'd' }, o.detail || (o.words ? 'type below' : ''))),
  isRecommended(o) ? h('span', { class: 'tag' }, 'Recommended') : null)))
}

function onOption (i, compact) {
  const d = openDecision()
  const o = d.options[i]
  if (pickable(d, o)) {
    togglePick(o.id)
    set({ hi: i, hiUser: true })
    return
  }
  // a press on an answer gives it, as its key does in the terminal. What
  // asks first is the server's to ask — a yes for
  // what spends or cannot be undone, the words a row is nothing without —
  // so the page adds no press of its own. A note written first goes with
  // the answer that takes one; the chat row with none asks for it.
  //
  // The one exception: a decision that has just replaced another under
  // the pointer (the second click of a double click, meant for the answer
  // before it) is chosen, not answered unread.
  const chose = state.hi === i && state.hiUser
  set({ hi: i, hiUser: true })
  if (!chose && Date.now() - replacedAt < SETTLE_MS) {
    note(`${sessionName(state.sel)} has a new decision — read it, then ${compact ? 'tap' : 'press'} “${o.label}” again.`, { tone: 'warn', testid: 'decision-fresh' })
    return
  }
  pressed = { busy: true, done: 0 }
  Promise.resolve(answer({ picked: true })).finally(() => { pressed = { busy: false, done: Date.now() } })
}

export function togglePick (id) {
  const picked = (state.picked || []).slice()
  const at = picked.indexOf(id)
  if (at >= 0) picked.splice(at, 1)
  else picked.push(id)
  set({ picked })
}

function noteEl (compact) {
  const n = state.decNote
  if (!n) return null
  return h('div', { class: ['dnote', n.tone], testid: compact ? 'mdec-note' : n.testid, role: n.tone === 'err' ? 'alert' : 'status' },
    h('span', null, n.text),
    h('button', { class: 'link', type: 'button', 'aria-label': 'Dismiss', onclick: () => set({ decNote: null }) }, 'dismiss'))
}

// confirmEl is the question an answer's flow stopped on (the TUI's y/n),
// drawn beside the decision rather than inside it: the decision is capped
// and clips what overflows it, and a confirmation nobody can reach is a
// flow nobody can finish (on a phone it sat under the composer).
function confirmEl (compact) {
  const c = state.decConfirm
  if (!c) return null
  const tid = compact ? 'mdec-confirm' : 'decision-confirm'
  return h('div', { class: 'dconfirm', testid: tid, role: 'alertdialog', 'aria-label': 'Confirm', 'aria-describedby': `${tid}-q`, tabindex: '-1' },
    h('div', { class: 'cq', id: `${tid}-q`, testid: `${tid}-question` }, c.question),
    h('div', { class: 'cb' },
      h('button', { class: 'btn', type: 'button', testid: `${tid}-no`, onclick: () => set({ decConfirm: null }) }, 'Cancel'),
      h('button', { class: ['btn', 'pri', c.danger && 'danger'], type: 'button', testid: `${tid}-yes`, disabled: answering, onclick: () => { const go = c.go; set({ decConfirm: null }); go() } }, c.yes || 'Yes, go ahead')))
}

// revealConfirm brings a confirmation that just appeared into view and
// puts focus on it, so a keyboard or a screen reader meets the question
// before anything else (Tab then reaches Cancel and the answer).
let reveal = false
function revealConfirm () {
  reveal = false
  const el = [...document.querySelectorAll('.dconfirm')].find(e => e.getClientRects().length)
  if (!el) return
  el.scrollIntoView({ block: 'nearest' })
  el.focus({ preventScroll: true })
}

// keepFocus redraws a box without dropping the focus a control inside it
// had: the same control (by test id) takes it back once redrawn.
function keepFocus (box, draw) {
  const a = document.activeElement
  const tid = a && a !== box && box.contains(a) ? a.dataset.testid : null
  draw()
  if (!tid) return
  const again = box.querySelector(`[data-testid="${CSS.escape(tid)}"]`)
  if (again && !again.disabled) again.focus({ preventScroll: true })
}

// clipHint fades the foot of a question longer than the space the
// decision gives it, so a line cut off mid-sentence reads as "scroll for
// more" rather than as the end of the question; the fade goes once the
// rest is scrolled into view. The question's box changes height with the
// window and the dock, so the one on screen is watched (qResize).
function clipHint (q) {
  q.classList.toggle('clip', q.scrollHeight - q.scrollTop - q.clientHeight > 2)
}
const qResize = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(es => { for (const e of es) clipHint(e.target) })

let shownHi = -1
// a question that appears under a reader at the end of the thread is
// brought into view
let followed = ''
function followEnd () {
  const key = `${state.sel} ${openDecision()?.ref}`
  if (key === followed) return
  followed = key
  const sc = $('#thread')
  requestAnimationFrame(() => { sc.scrollTop = sc.scrollHeight })
}

// on a phone the question is a sheet docked above the composer
function placeCard () {
  const box = $('#decision')
  const dock = document.querySelector('.dock-inner')
  if (isMobile()) { if (box.parentNode !== dock) dock.insertBefore(box, $('#nextup')) } else if (box.parentNode === dock) $('.thread-inner').append(box)
}

function renderDecision () {
  placeCard()
  const box = $('#decision')
  keepFocus(box, () => drawDecision(box))
}

function drawDecision (box) {
  // the answers scroll inside a capped decision: keep where the list was
  // and where the question was scrolled to, and bring the highlighted
  // answer into view when it moves
  const was = box.querySelector('.decision > .opts')?.scrollTop || 0
  const wasQ = box.querySelector('.decision > .q')?.scrollTop || 0
  clear(box)
  box.append(noteEl(false) || '')
  const d = openDecision()
  // a session that pins no decision (a session between turns) can still stop
  // in the workspace's own question — a composer command's yes — and that
  // question has to be drawn somewhere
  if (!d) {
    box.append(confirmEl(false) || '')
    return
  }
  const offline = state.conn !== 'live'
  box.append(h('section', {
    class: ['decision', offline && 'paused', answering && 'sending', brief(d) && 'brief'],
    style: { '--dc': decisionColor(d) },
    'aria-label': 'Open decision',
    'aria-busy': answering ? 'true' : null,
    testid: 'decision',
    data: { kind: d.kind, ref: d.ref }
  },
  h('header', null, icon('ask'),
    h('b', null, d.kind === 'ask' ? 'The agent is waiting on you' : decisionWord(d)),
    h('span', { class: 'more' },
      state.session.decisionsMore ? h('span', { testid: 'decision-more' }, `${state.session.decisionsMore} more after this`) : null,
      offline
        ? h('span', { class: 'against off', testid: 'decision-against' }, 'Reconnecting. Answers wait until the workspace is back.')
        : h('span', { class: 'against', testid: 'decision-against', title: `You are answering against ${d.against?.label || d.against?.token || 'the session as shown'}. An answer to a session that has moved since is refused.` },
            d.multi ? 'pick any, then send' : d.at ? `asked ${ago(d.at) === 'now' ? 'just now' : ago(d.at) + ' ago'}` : ''))),
  // a question that runs to paragraphs reads as text, not one bold line
  h('div', { class: ['q', splitQuestion(d.question)[0].length > 160 && 'long'], testid: 'decision-question' }, paras(splitQuestion(d.question)[0])),
  splitQuestion(d.question)[1] ? h('div', { class: 'ctx', testid: 'decision-context' }, splitQuestion(d.question)[1]) : null,
  optionButtons(d, false),
  h('div', { class: 'own' }, 'Or type your own answer below — it goes straight to the agent.'),
  brief(d)
    ? h('button', { class: 'allopts', type: 'button', testid: 'decision-all', 'aria-expanded': 'false', onclick: () => set({ decAll: true }) }, `More answers (${d.options.length - 1})`)
    : null),
  confirmEl(false) || '')
  followEnd()
  const opts = box.querySelector('.decision > .opts')
  if (opts) opts.scrollTop = was
  const q = box.querySelector('.decision > .q')
  if (q) {
    q.scrollTop = wasQ
    clipHint(q)
    q.addEventListener('scroll', () => clipHint(q), { passive: true })
    qResize?.disconnect()
    qResize?.observe(q)
  }
  if (state.hi !== shownHi) {
    shownHi = state.hi
    opts?.querySelector('.opt.hi')?.scrollIntoView({ block: 'nearest' })
  }
}

// nextRow is the session the "also needs you" chip offers, while it still
// does.
function nextRow () {
  const nx = state.showNext && row(state.showNext)
  return nx && nx.status === 'needs' && nx.id !== state.sel ? nx : null
}

// needsLine is what the chip says the next session waits on, worded the way
// the rail heads it: a question is quoted (its "asks:" prefix, which only
// some of the workspace's stops carry, dropped — the word already says it is
// one), and any other stop is named by its word and the session's title, not
// the stop's raw park line, which can be a run's CLI wording.
function needsLine (nx) {
  const n = nx.needs || {}
  if (n.kind === 'question' && n.question) return `${n.word || 'question'}: ${n.question.replace(/^asks:\s*/i, '')}`
  return n.word || ''
}

function nextChip (nx) {
  return h('button', {
    class: 'nextup', type: 'button', testid: 'nextup',
    style: { '--dc': needsColor(nx.needs) },
    onclick: () => ctx.select(nx.id)
  }, h('span', { class: 'dotc' }), h('span', { class: 'nl' }, h('b', null, sessionName(nx.id)), ` also needs you${needsLine(nx) ? ' · ' + needsLine(nx) : ''}`),
  h('span', { class: 'go' }, 'Open ', h('kbd', null, 'n')))
}

function renderNext () {
  const box = $('#nextup')
  clear(box)
  const nx = nextRow()
  if (nx) box.append(nextChip(nx))
}

let mdecDone = null
function syncMdecLayer () {
  if (state.view !== 'panel' && state.mdecOpen) { set({ mdecOpen: false }); return }
  const up = isMobile() && state.view === 'panel' && state.mdecOpen
  if (up && !mdecDone) {
    mdecDone = pushLayer(() => { mdecDone = null; if (state.mdecOpen) set({ mdecOpen: false }) })
  } else if (!up && mdecDone) {
    const d = mdecDone
    mdecDone = null
    d()
  }
}

function renderMdec () {
  const box = $('#mdec')
  keepFocus(box, () => drawMdec(box))
}

function drawMdec (box) {
  const d = openDecision()
  // the bar follows the session into its documents only: over the sessions it
  // would pin one session's decision under a list of every session that has one.
  // It also carries the next session waiting after an answer — the chip in
  // the dock sits with the composer, out of sight from a document tab —
  // and, with no decision left, what the answer left to say
  const nx = state.view !== 'panel' ? null : nextRow()
  const show = isMobile() && (!!d || !!state.decNote || !!state.decConfirm || !!nx) && state.view === 'panel'
  box.hidden = !show
  clear(box)
  if (!show) return
  if (!d) {
    if (nx) box.style.setProperty('--dc', needsColor(nx.needs))
    box.classList.remove('open', 'lead')
    box.append(noteEl(true) || '', confirmEl(true) || '', nx ? h('div', { class: 'mnext' }, nextChip(nx)) : '')
    return
  }
  box.style.setProperty('--dc', decisionColor(d))
  box.classList.toggle('open', state.mdecOpen)
  box.append(h('button', { class: 'sum', type: 'button', testid: 'mdec-toggle', 'aria-expanded': String(state.mdecOpen), onclick: () => set({ mdecOpen: !state.mdecOpen }) },
    h('span', { class: 'k' }, decisionWord(d)),
    h('span', { class: 'q' }, d.question),
    h('span', { class: 'chev', 'aria-hidden': 'true' }, '▴')))
  // the lead answer is one press from a document too; the rest open above
  const o = lead(d)
  if (o && !state.mdecOpen && !state.decConfirm) {
    box.classList.add('lead')
    box.append(h('button', { class: 'btn pri mgo', type: 'button', testid: 'mdec-go', title: o.detail || o.label, disabled: answering || state.conn !== 'live', onclick: () => onOption(0, true) }, o.label))
  } else box.classList.remove('lead')
  if (state.mdecOpen || state.decNote || state.decConfirm) {
    box.append(noteEl(true) || '')
    if (state.mdecOpen) {
      box.append(optionButtons(d, true))
      // a question that takes several answers is sent by a press of its
      // own: tapping an answer only ticks it, and the bar has no enter
      if (d.multi) {
        const n = (state.picked || []).length
        box.append(h('button', { class: 'btn pri msend', type: 'button', testid: 'mdec-send', disabled: !n || answering || state.conn !== 'live', onclick: () => answer() },
          n ? `Answer with ${plural(n, 'choice')}` : 'Tick one or more, then answer'))
      }
    }
    box.append(confirmEl(true) || '')
  }
  if (nx) box.append(h('div', { class: 'mnext' }, nextChip(nx)))
}

// chosen is what enter would answer: the picked options of a multi-pick
// question, else the highlighted one — or null when nothing is
// highlighted (the decision changed under the person's choice), never a
// stand-in for it.
function chosen (d) {
  const o = d.options[state.hi] || null
  const picked = (state.picked || []).filter(id => d.options.some(x => x.id === id && !x.chat))
  if (d.multi && picked.length && !(o?.chat && state.draft.trim())) {
    const labels = d.options.filter(x => picked.includes(x.id)).map(x => x.label)
    return { id: d.options.filter(x => picked.includes(x.id)).map(x => x.id).join(','), label: labels.join(', '), words: false }
  }
  return o
}

// NONE is what enter says, and does, with nothing highlighted.
export const NONE = 'pick an answer first'

// enterSays is what the composer's enter line reads with a decision pinned.
export function enterSays (d) {
  const o = chosen(d)
  const text = state.draft.trim()
  if (text && !o?.words) {
    const w = wordsOption()
    if (w >= 0) return d.options[w].relabel || d.options[w].label
  }
  if (!o) return NONE
  return text && o.words ? (o.relabel || o.label) : o.label
}

// answer sends the chosen option, with the composer's words when the
// option takes them. Typed words are never dropped: with a line in the
// composer, enter gives it to the answer that takes words (DESIGN §6.3,
// enter sends the line), and when none does the line goes as a line —
// only a person's own press on an answer (picked) gives that answer and
// leaves the line where it is.
export async function answer ({ picked = false } = {}) {
  const d = openDecision()
  if (!d || answering) return
  if (state.conn !== 'live') { toast('Answers wait until the workspace reconnects'); return }
  if (held && !picked && state.draft.trim()) {
    held = false
    note(`${sessionName(state.sel)} moved while you were writing — enter again sends your words as “${enterSays(d)}”.`, { tone: 'warn', testid: 'decision-moved' })
    return
  }
  held = false
  if (!picked && !state.hiUser && !state.draft.trim() && Date.now() - shownAt < SETTLE_MS) {
    note(`${sessionName(state.sel)} has a new decision — read it, then press enter again.`, { tone: 'warn', testid: 'decision-fresh' })
    return
  }
  let o = chosen(d)
  const text = state.draft.trim()
  if (text && !o?.words && !picked && !(d.multi && state.picked?.length)) {
    const w = wordsOption()
    if (w < 0) { ctx.submitLine?.(); return }
    o = d.options[w]
  }
  if (!o) {
    note(`Nothing is highlighted on ${sessionName(state.sel)}'s decision — ${isMobile() ? 'tap an answer' : 'pick one with ↑↓ or its number, then press enter'}.`, { testid: 'decision-pick' })
    return
  }
  if (o.chat && !text) {
    if (isMobile()) set({ view: 'thread' })
    $('#composer-input').focus()
    note('Type your answer in the composer, then press enter.', { testid: 'decision-needs' })
    return
  }
  const label = text && o.words ? (o.relabel || o.label) : o.label
  const body = {
    ref: d.ref,
    option: o.id,
    words: o.words && text ? text : undefined,
    against: d.against?.token || ''
  }
  return send(state.sel, body, label, !!(o.words && text), o.danger)
}

async function send (id, body, label, tookWords, danger) {
  answering = true
  set({ decNote: null, decConfirm: null })
  try {
    const session = await post(sessionPath(id, 'answer'), body)
    if (tookWords) ctx.clearComposer()
    const next = rows().find(r => r.status === 'needs' && r.id !== id)
    if (state.sel === id) set({ session: session && session.id ? session : state.session, hi: 0, picked: [], mdecOpen: false, showNext: next ? next.id : null })
    ctx.refresh(id)
  } catch (err) {
    refused(id, err, body, label, tookWords, danger)
  } finally {
    answering = false
    renderDecision()
    renderMdec()
    if (reveal) revealConfirm()
  }
}

function refused (id, err, body, label, tookWords, danger) {
  if (err.notBuilt && err.status !== 404) {
    toast('Answering from the web is not available yet')
    return
  }
  if (err.status !== 409) {
    note(err.message, { tone: 'err', testid: 'decision-error' })
    return
  }
  const e = err.data || {}
  switch (e.error) {
    case 'answered':
      // the dialog was about a session that is no longer the one it was:
      // close it, and say what happened where the decision is
      unchoose(id)
      note(`Answered by ${e.by || 'someone else'}${e.receipt ? ` — ${e.by && e.receipt.startsWith(e.by + ' ') ? e.receipt.slice(e.by.length + 1) : e.receipt}` : ''}. Here is the session as it stands now.`, { tone: 'warn', testid: 'decision-answered' })
      ctx.refresh(id)
      return
    case 'moved':
      unchoose(id)
      note(`${sessionName(id)} moved since you read it${e.text ? ` (${e.text.replace(/^the session moved since you read it\s*[—-]\s*/, '')})` : ''}. Read it again, then answer if it still holds.`, { tone: 'warn', testid: 'decision-moved' })
      ctx.refresh(id)
      return
    case 'confirm':
      // the server's question, verbatim; the yes sent back is its token
      set({ decConfirm: { question: sentence(e.text) || `${label}?`, yes: `Yes, ${label}`, danger, go: () => send(id, { ...body, confirm: [body.confirm, e.confirm].filter(Boolean).join(' ') }, label, tookWords, danger) } })
      reveal = true
      return
    case 'needs':
      if (e.needs === 'message') {
        const w = wordsOption()
        if (w >= 0) set({ hi: w })
        if (isMobile()) set({ view: 'thread' })
        $('#composer-input').focus()
      }
      note(sentence(e.text) || 'This answer needs more from you.', { tone: 'info', testid: 'decision-needs' })
      return
    case 'newsession':
      newSession(e.text || '')
      note('That reads as separate work — it is the first message of a new session now. Send it to start one.', { testid: 'decision-newsession' })
      return
    case 'busy':
      if (e.text) ctx.restoreComposer?.(e.text)
      note('The agent is mid-turn. Your words are back in the composer; send them when this turn ends.', { tone: 'warn', testid: 'decision-busy' })
      return
  }
  note(err.message, { tone: 'err', testid: 'decision-error' })
  ctx.refresh(id)
}

// unchoose drops the highlight after an answer the workspace refused because
// the decision changed under it: the row pressed was for the old one, and
// whatever now sits in its place is not the person's choice. The change
// arriving after this keeps the refusal's note (explained).
function unchoose (id) {
  explained = { session: id, at: Date.now() }
  if (state.sel === id) set({ hi: -1, hiUser: false, picked: [] })
}

// sentence capitalises the server's lower-case line for a page.
export function sentence (s) {
  s = String(s || '').trim()
  return s ? s[0].toUpperCase() + s.slice(1) : ''
}
