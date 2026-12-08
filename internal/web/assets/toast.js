// toast.js — short notices low at the right, just above the line of what
// is docked (on a phone, centred there), clear of the head's buttons and
// the surface's tabs: the server's own
// (the TUI's status band, over SSE) and the page's answers to what a person
// just did. A failure stays a little longer and reads in the error colour.
//
// A notice of several lines keeps its lines (the TUI shows those in its
// band, not as a one-row pill). One that hands the reader a command to run
// — an automatic stack replay's `git push` lines — stays a minute rather
// than 2.6 seconds, since nobody copies a command that fast, and while the
// pointer or focus is on it. It shows its sentence with a Copy for the
// commands and folds the commands themselves behind Show, so it never
// stands over the page it is about (the stacks view prints the same lines
// in full).

import { h } from './dom.js?v=__ASSET_V__'

// how many notices stand at once: one on a phone, where three stacked
// cover most of what the person is reading
const MAX = 3
const max = () => matchMedia('(max-width:760px)').matches ? 1 : MAX

// A refusal the page already shows where it happened (the decision's note)
// is not said a second time in a toast: the server broadcasts the same
// line to every viewer, and the one who answered has it in the note.
const hushed = new Map() // normalised text -> until (ms)
const norm = (t) => String(t || '').trim().replace(/[.\s]+$/, '').toLowerCase()

// hush drops a toast saying text, and one that arrives saying it in the
// next few seconds.
export function hush (text, ms = 15000) {
  const k = norm(text)
  if (!k) return
  hushed.set(k, Date.now() + ms)
  const box = document.getElementById('toasts')
  for (const el of [...(box?.children || [])]) if (norm(el.dataset.text) === k) el.remove()
}

// place stands the notices just above whatever is docked — the decision
// and composer, a phone's decision bar — so a notice never covers the
// composer or Send, nor the head and the tabs at the top.
function place (box) {
  const vh = window.visualViewport?.height || window.innerHeight
  const tops = ['.dock', '#mdec', '#tabbar']
    .map(s => document.querySelector(s))
    .filter(el => el && el.getClientRects().length)
    .map(el => el.getBoundingClientRect().top)
    .filter(t => t > 0 && t < vh)
  const top = tops.length ? Math.min(...tops) : vh
  box.style.setProperty('--toast-bottom', Math.max(16, Math.round(vh - top + 8)) + 'px')
}

// toastBox is where the notices stand, placed for one about to be added:
// a notice another module draws itself (work.js) stands with the rest.
export function toastBox () {
  const box = document.getElementById('toasts')
  if (box) { place(box); follow(box) }
  return box
}

// A decision redrawn taller (or a docked bar opened) under a notice
// already up would leave it standing over the answers: follow what is
// docked while any notice is showing.
let watched = null
function follow (box) {
  if (watched || typeof ResizeObserver === 'undefined') return
  watched = new ResizeObserver(() => { if (box.children.length) place(box) })
  for (const s of ['.dock', '#mdec']) {
    const el = document.querySelector(s)
    if (el) watched.observe(el)
  }
}

function isHushed (text) {
  const k = norm(text)
  const until = hushed.get(k)
  if (until === undefined) return false
  if (Date.now() < until) return true
  hushed.delete(k)
  return false
}

// commandLines are the lines of a notice that are a command to run: the
// indented `git …` lines the TUI's notices put under their sentence.
function commandLines (text) {
  return text.split('\n').map(l => l.trim()).filter(l => /^git\s/.test(l))
}

// An acknowledgement (opts.ack: the session it is about) is the page's own
// "done" for something a person just did on a session — "Rebase · FD-004".
// The workspace usually says the outcome itself, in its own words, to every
// viewer ("FD-004 rebased onto main"); when it does, that is the one
// notice the action gets. So an acknowledgement waits a moment, is
// dropped when a notice naming its session has arrived or arrives, and
// stands only for an action the workspace says nothing about.
const ACK_WAIT = 500
const ACK_MS = 4000
const named = [] // { text, at }: recent notices that are not acknowledgements

function names (text, id) {
  const e = id.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return new RegExp(`(^|[^A-Za-z0-9-])${e}([^A-Za-z0-9-]|$)`).test(text)
}

function ackSaid (id) {
  const now = Date.now()
  while (named.length && now - named[0].at > ACK_MS) named.shift()
  return named.some(n => names(n.text, id))
}

export function toast (text, opts = {}) {
  if (opts.ack) {
    const { ack, ...rest } = opts
    setTimeout(() => { if (!ackSaid(ack)) show(text, rest, ack) }, ACK_WAIT)
    return
  }
  show(text, opts, '')
}

function show (text, opts, ack) {
  const box = document.getElementById('toasts')
  if (!box || !text || isHushed(text)) return
  if (!ack) {
    // a notice naming a session stands for any acknowledgement of it
    named.push({ text, at: Date.now() })
    for (const el of [...box.children]) if (el.dataset.ack && names(text, el.dataset.ack)) el.remove()
  }
  // the page's own answer and the server's broadcast of the same outcome
  // often say the same sentence: show it once
  if ([...box.children].some(el => el.dataset.text === text)) return
  const multi = text.includes('\n')
  const cmds = multi ? commandLines(text) : []
  const act = opts.action && typeof opts.action.run === 'function' ? opts.action : null
  const sticky = cmds.length > 0 || !!act
  const head = cmds.length > 0 ? text.split('\n').filter(l => !/^git\s/.test(l.trim())).join('\n').trim() : text
  const detail = cmds.length > 0 ? h('span', { class: 'toast-cmds', testid: 'toast-cmds', hidden: true }, cmds.join('\n')) : null
  const el = h('div', { class: ['toast', opts.err && 'err', multi && 'multi', sticky && 'sticky'], testid: 'toast', role: opts.err ? 'alert' : null },
    sticky ? h('span', { class: 'toast-text' }, head, detail) : text)
  el.dataset.text = text
  if (ack) el.dataset.ack = ack
  if (cmds.length > 0) {
    const show = h('button', {
      class: 'toast-btn', type: 'button', testid: 'toast-show', 'aria-expanded': 'false',
      onclick: () => { detail.hidden = !detail.hidden; show.setAttribute('aria-expanded', String(!detail.hidden)); show.textContent = detail.hidden ? 'Show' : 'Hide' }
    }, 'Show')
    const copy = h('button', {
      class: 'toast-btn', type: 'button', testid: 'toast-copy',
      onclick: () => (navigator.clipboard?.writeText(cmds.join('\n')) ?? Promise.reject(new Error('no clipboard')))
        .then(() => { copy.textContent = 'Copied' }, () => { copy.textContent = 'Select to copy' })
    }, cmds.length > 1 ? 'Copy all' : 'Copy')
    const close = h('button', { class: 'toast-btn', type: 'button', testid: 'toast-close', 'aria-label': 'Dismiss', onclick: () => el.remove() }, '×')
    el.append(h('span', { class: 'toast-acts' }, show, copy, close))
  } else if (act) {
    const btn = h('button', {
      class: 'toast-btn', type: 'button', testid: 'toast-action',
      onclick: () => { el.remove(); act.run() }
    }, act.label || 'Open')
    const close = h('button', { class: 'toast-btn', type: 'button', testid: 'toast-close', 'aria-label': 'Dismiss', onclick: () => el.remove() }, '×')
    el.append(h('span', { class: 'toast-acts' }, btn, close))
  }
  place(box)
  follow(box)
  box.append(el)
  // an overflow evicts the oldest notice that will go on its own first;
  // one waiting for its command to be copied goes only when all are
  while (box.children.length > max()) {
    const drop = [...box.children].find(c => !c.classList.contains('sticky')) || box.firstChild
    drop.remove()
  }
  if (!sticky) { setTimeout(() => el.remove(), opts.ms || (opts.err ? 5000 : multi ? 8000 : 2600)); return }
  // a notice holding commands goes after a minute, but never from under
  // a pointer or a focus that is on it
  const expire = () => {
    if (el.matches(':hover') || el.contains(document.activeElement)) { setTimeout(expire, 5000); return }
    el.remove()
  }
  setTimeout(expire, opts.ms || 60000)
}
