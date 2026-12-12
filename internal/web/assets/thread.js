// thread.js — the session's conversation. Items arrive from the server already
// folded (internal/threadfold) and are upserted by key, so an item that grew
// (a tool group gaining calls) is redrawn in place rather than appended
// twice. A foldable row a person has toggled keeps their
// open state across those redraws: the toggle is remembered per session and
// each builder re-applies it, for the page session only. So does a row a
// person unclamped ("show more", "+N more"). The thread follows its newest
// line only while the reader is at it: scrolling up, or opening a row near
// the bottom, lets go, and coming back down takes hold again. The live block
// (streaming text, the tool in flight) sits under the items, outside the
// polite live region, so a screen reader hears new items and not every
// streamed token.

import { $, h, clear, clock, dur, cr, plural, ref, sessionName, icon, modelName } from './dom.js?v=__ASSET_V__'
import { markdown } from './markdown.js?v=__ASSET_V__'
import { on, state, row } from './store.js?v=__ASSET_V__'
import { draftHero, newSession } from './session.js?v=__ASSET_V__'
import { attachmentURL, get, post, sessionPath } from './api.js?v=__ASSET_V__'
import { restoreComposer } from './composer.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { shows } from './selection.js?v=__ASSET_V__'

const nodes = new Map() // item key -> { sig, el }
const folds = new Map() // '<session id> <row key>' -> the person's last-set open state
const foldSet = new WeakMap() // details element -> the open state the page last set on it
const unclamped = new Set() // '<session id> <row key>' the person asked to see whole
let shownFor = null
// following: the reader is at the newest line, and a redraw that adds to
// the thread keeps them there. It is what the reader last did that says
// so, not where a redraw finds the scroll: one redraw's growth would
// otherwise read as the reader having scrolled away before the next.
let following = true

// the step in flight says how long it has been at it
function tickElapsed () {
  for (const el of document.querySelectorAll('.activity.livelist[data-since]')) {
    const head = el.querySelector('.tool.running .thead')
    if (!head) continue
    let t = head.querySelector('.elapsed')
    if (!t) head.append(t = Object.assign(document.createElement('span'), { className: 'elapsed' }))
    const sec = Math.max(0, Math.round((Date.now() - new Date(el.dataset.since)) / 1000))
    t.textContent = `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`
  }
}

let openSession = () => {}

export function initThread ({ select }) {
  openSession = select
  setInterval(tickElapsed, 1000)
  on(['thread', 'sel', 'session', 'sessionDraft'], render)
  // a workspace opened with nothing selected changes none of those: draw the
  // empty column once now
  queueMicrotask(render)
  on(['live', 'session', 'workspace', 'thread', 'outgoing'], renderLive)
  const sc = $('#thread')
  const follow = () => { following = atEnd(sc) }
  // a row the person opened or unclamped near the bottom grew under them:
  // they are reading it, and the next redraw must not scroll it away
  $('#thread').addEventListener('toggle', (e) => { if (recordFold(e.target)) follow() }, true)
  sc.addEventListener('click', (e) => { if (e.target.closest?.('button')) follow() })
  // a thread scrolled up off its newest line offers the way back down
  const btn = $('#to-bottom')
  const showBtn = () => { btn.hidden = atBottom(sc) }
  sc.addEventListener('scroll', () => { follow(); showBtn() }, { passive: true })
  new ResizeObserver(showBtn).observe($('.thread-inner'))
  btn.addEventListener('click', () => {
    sc.scrollTo({ top: sc.scrollHeight, behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
  })
}

// ---- the person's folds ----
// Once a person toggles a foldable row of the thread, the row keeps their
// open state across every later redraw for the rest of the page session:
// rows are rebuilt wholesale when their content changes, and a rebuilt
// <details> starts closed, so each builder re-applies the remembered state.
// The memory is scoped per session and lives only in this page — a reload
// forgets.
function foldKey (key) { return `${state.sel} ${key}` }

// applyFold marks a foldable row with its identity and applies its open
// state: the person's last-set one when they have touched the row, the
// builder's default otherwise. Rows the person never touched keep the
// defaults the page computes today.
function applyFold (el, key, def) {
  if (!key) return
  el.dataset.fold = key
  const open = folds.get(foldKey(key))
  const next = open === undefined ? !!def : open
  foldSet.set(el, next)
  el.open = next
}

// recordFold is the toggle listener's writer, and says whether the toggle
// was the person's. The page sets rows' open state itself wherever it
// renders — a builder re-applying the memory — and notes what it set (foldSet): a toggle that matches it is the
// page's own doing, not the person's, and is never recorded as their
// choice.
function recordFold (d) {
  if (d?.tagName !== 'DETAILS') return false
  if (foldSet.get(d) === d.open) return false
  if (!d.dataset.fold) return true
  foldSet.delete(d)
  folds.set(foldKey(d.dataset.fold), d.open)
  return true
}

// atBottom is near enough the newest line not to offer the way back down;
// atEnd is at it, which is what following takes.
function atBottom (sc) { return sc.scrollHeight - sc.scrollTop - sc.clientHeight < 80 }
function atEnd (sc) { return sc.scrollHeight - sc.scrollTop - sc.clientHeight < 24 }

// stickToEnd keeps a following reader at the newest line once a redraw
// has laid out.
function stickToEnd (sc) {
  requestAnimationFrame(() => { if (following) sc.scrollTop = sc.scrollHeight })
}

function render () {
  const box = $('#thread-items')
  const sc = $('#thread')
  if (shownFor !== state.sel) {
    clear(box); nodes.clear()
    shownFor = state.sel
    following = true
    // the log falls quiet while another session's whole thread fills it (not
    // news to announce), and speaks again once that fill has landed
    box.setAttribute('aria-live', 'off')
  } else if (state.thread && box.getAttribute('aria-live') === 'off') {
    const filled = shownFor
    setTimeout(() => { if (shownFor === filled && state.thread) box.setAttribute('aria-live', 'polite') }, 300)
  }
  const t = state.thread
  const items = t?.items || []
  // with nothing open and no draft, there is nobody to write to: the
  // composer is put away (app.css) and the column offers the first step
  document.getElementById('app')?.toggleAttribute('data-nothing-open', !state.sel && !state.sessionDraft)
  if (!state.sel && state.sessionDraft) { placeholder(box, draftHero()); return }
  if (!state.sel) {
    placeholder(box, h('div', { class: 'empty start', testid: 'thread-none' },
      h('b', null, 'Nothing open'),
      'A session is an agent working in this workspace while you talk to it. Say what you want done, or pick a session from the list.',
      h('button', { class: 'btn pri', type: 'button', testid: 'thread-new-session', onclick: () => newSession() }, 'Start typing')))
    return
  }
  if (!t) { placeholder(box, h('div', { class: 'empty', testid: 'thread-loading' }, h('span', { class: 'spinner' }))); return }
  if (!items.length) {
    if (t.gone) {
      placeholder(box, h('div', { class: 'empty', testid: 'thread-gone' }, h('b', null, `${ref(state.sel)} was deleted`),
        state.draft.trim() ? 'What you were writing is still in the composer. Pick another session from the list.' : 'Pick another session from the list.'))
    } else if (t.unavailable) {
      placeholder(box, h('div', { class: 'empty', testid: 'thread-unavailable' }, h('b', null, 'The thread is not available yet'), 'This workspace’s server does not serve a session’s conversation yet. The head, the decision and the panel still work.'))
    } else if (t.err) {
      placeholder(box, h('div', { class: 'empty err', testid: 'thread-error' }, h('b', null, 'The thread did not load'), t.err.message))
    } else if (talking(state.live) || items.length !== t.items.length) {
      // a conversation with no history in the log is the live block's to draw;
      // "nothing has happened" would be wrong
      placeholder(box, null)
    } else {
      placeholder(box, h('div', { class: 'empty', testid: 'thread-empty' }, h('b', null, `${sessionName(state.sel)} has not started`),
        'Nothing has happened on this session yet.'))
    }
    return
  }
  box.querySelector(':scope > .empty')?.remove()

  items.forEach((it, i) => {
    // the activity a running session is still adding to stays open between
    // its calls
    place(box, itemNode(it, i === items.length - 1 && !!state.live?.busy), i)
  })
  while (box.children.length > items.length) box.lastChild.remove()
  const keep = new Set(items.map(it => it.key))
  for (const k of [...nodes.keys()]) if (!keep.has(k)) nodes.delete(k)
  stickToEnd(sc)
}

function talking (l) {
  if (state.session?.status === 'running') return true
  if (!l) return false
  if (l.busy) return true
  const c = l.freeform
  return !!(c && (c.turns?.length || c.streaming || c.busy || c.sending))
}

function placeholder (box, el) {
  clear(box); nodes.clear()
  if (el) box.append(el)
}

// place puts el at position i of parent, moving it only when it is not there.
function place (parent, el, i) {
  if (parent.children[i] !== el) parent.insertBefore(el, parent.children[i] || null)
}

function itemNode (it, live = false) {
  live = live && (it.t === 'activity' || it.t === 'tools')
  const sig = `${it.seq}|${it.t}|${state.session?.files?.url || ''}|${live}`
  const have = nodes.get(it.key)
  if (have && have.sig === sig) return have.el
  const el = itemEl(it, live)
  el.dataset.key = it.key
  el.dataset.type = it.t
  if (!el.dataset.testid) el.dataset.testid = 'thread-item'
  if (have) have.el.replaceWith(el)
  nodes.set(it.key, { sig, el })
  return el
}

// itemEl draws one thread item.
export function itemEl (it, live = false) {
  switch (it.t) {
    case 'message': return message(it)
    case 'you': return you(it)
    case 'activity': return activity(it.items || [], it.key, live)
    // a run of tool calls on its own is drawn as an activity of one step
    case 'tools': return activity([it], it.key, live)
    case 'note': return h('div', { class: 'note-ev' }, h('span', null, it.text), h('span', { class: 'when' }, clock(it.time)))
    default: return h('div', { class: 'note-ev' }, it.text || it.t)
  }
}

function firstLine (text) {
  const l = String(text || '').split('\n').find(x => x.trim()) || ''
  return l.length > 110 ? l.slice(0, 108) + '…' : l
}

// md renders a message, linking the paths it names under the session's
// directory to the server's copy (webapi.Files).
function md (text) { return markdown(text, { files: state.session?.files }) }

function message (it) {
  if (it.author === 'gummi') {
    const body = h('details', { class: 'body prompt' }, h('summary', null, firstLine(it.text)), md(it.text))
    applyFold(body, it.key, false)
    return h('div', { class: 'msg gummi' }, h('div', { class: 'who' }, h('b', null, 'gummi'), h('span', null, clock(it.time))), body)
  }
  if (it.author === 'you') return you(it)
  return h('div', { class: 'msg reply', testid: 'reply' },
    h('div', { class: 'body' }, md(it.text)),
    replyFoot(it))
}

// agentHead names an agent's turn: the marker, who, the model and when.
function agentHead (model, time) {
  return h('div', { class: 'agent-head', testid: 'agent-head' },
    h('span', { class: 'ag', 'aria-hidden': 'true' }, icon('agent')),
    h('b', null, 'Agent'),
    h('span', { class: 'awhen' }, modelName(model) ? h('em', { class: 'amodel' }, `${modelName(model)} · `) : null, time ? clock(time) : 'now'))
}

// replyFoot is the line under an agent's reply.
function replyFoot (it) {
  return h('div', { class: 'foot', testid: 'reply-foot' },
    copyButton(it.text, 'Copy reply', 'reply-copy', 'Copy'),
    it.rewind ? h('button', { type: 'button', class: 'rewind', testid: 'reply-rewind', hidden: true, title: 'Take the conversation back to here and edit the next message. What it changed in the workspace stays.', onclick: it.rewind }, 'Rewind to here') : null)
}

// copyButton puts text on the clipboard and says so in place.
function copyButton (text, title, testid, word = 'copy') {
  const b = h('button', { type: 'button', class: 'copy', title, 'aria-label': title, testid }, word)
  b.addEventListener('click', async (e) => {
    e.stopPropagation()
    e.preventDefault()
    try {
      await navigator.clipboard.writeText(String(text || ''))
      b.textContent = 'copied'
    } catch { b.textContent = 'copy failed' }
    setTimeout(() => { b.textContent = word }, 1500)
  })
  return b
}

// you is a line a person typed. It is headed with the name it was sent
// with, and "you" when it came with none (the terminal's own lines) —
// never with the viewer's own name, which would put one person's words
// in another's mouth in a workspace several people share.
function you (it) {
  if (it.by === 'review') return reviewSent(it)
  if (String(it.by).startsWith('session:')) return relayed(it)
  const who = it.by || 'you'
  const text = String(it.text || '')
  // a long prompt is cut to a few lines, with a way to read it whole —
  // which stays whole when the bubble is drawn again
  const long = text.split('\n').length > 12 || text.length > 900
  const whole = long && !!it.key && unclamped.has(foldKey(it.key))
  const body = h('div', { class: ['body', long && !whole && 'clamped'] }, md(text))
  const more = long
    ? h('button', {
        type: 'button',
        class: 'more',
        testid: 'bubble-more',
        onclick: () => {
          const clamped = body.classList.toggle('clamped')
          more.textContent = clamped ? 'show more' : 'show less'
          if (it.key) unclamped[clamped ? 'delete' : 'add'](foldKey(it.key))
        }
      }, whole ? 'show less' : 'show more')
    : null
  return h('div', { class: 'msg mine', testid: 'bubble' },
    h('div', { class: 'bubble' }, body, more, attachmentThumbs(it.attachments)),
    h('div', { class: 'who' },
      it.via ? h('span', { class: 'via' }, it.via) : null,
      h('b', { title: 'who sent it' }, who),
      it.time ? h('span', { class: 'mono' }, clock(it.time)) : null,
      copyButton(text, 'Copy message', 'bubble-copy'),
      it.rewind ? h('button', { type: 'button', class: 'rewind', testid: 'turn-rewind', title: 'Take the conversation back to before this message and edit it. What it changed in the workspace stays.', onclick: it.rewind }, 'rewind') : null))
}

// reviewSent is the person's diff comments as their session got them
// (Request changes): the person's act, said as one line — how many
// comments went — with what the agent was sent a click away, since its
// words are gummi's instruction to the agent, not the person's.
function reviewSent (it) {
  const text = String(it.text || '')
  const n = text.split('\n').filter(l => /^- /.test(l)).length
  return h('div', { class: 'msg mine review', testid: 'thread-review' },
    h('details', { class: 'bubble' },
      h('summary', null, `Asked for changes on ${n} diff comment${n === 1 ? '' : 's'}`),
      h('div', { class: 'body' }, md(text))),
    h('div', { class: 'who' },
      h('b', { title: 'sent from the diff' }, 'you'),
      it.time ? h('span', { class: 'mono' }, clock(it.time)) : null))
}

// relayed is the wake an agent got about a session it started: a line of
// the workspace's, with the way to that session, never the person's bubble.
function relayed (it) {
  const id = it.by.slice('session:'.length)
  return h('div', { class: 'msg relay', testid: 'thread-relay' },
    h('span', null, it.text),
    h('a', { href: `#${id}`, testid: 'thread-relay-open', onclick: (e) => { e.preventDefault(); openSession(id) } }, 'Open'),
    it.time ? h('span', { class: 'mono' }, clock(it.time)) : null)
}

// attachmentThumbs renders a you turn's images as thumbnails linking to
// GET /api/attachments/{id}, the same URL their src loads from — nothing
// here is trusted markup, only img tags built from server-named ids.
function attachmentThumbs (refs) {
  if (!refs || !refs.length) return null
  return h('div', { class: 'thumbs' }, refs.map((r) =>
    h('a', { class: 'thumb', href: attachmentURL(r.id), target: '_blank', rel: 'noopener' },
      h('img', { src: attachmentURL(r.id), alt: r.name || 'attached image', loading: 'lazy' }))))
}

// TOOL_KIND sorts a tool by what it does, for the row's mark and verb.
const TOOL_KIND = [
  [/^(edit|write|str_replace|apply_patch|patch|multiedit|create|notebookedit)/i, 'edit', '✎', 'Edited'],
  [/^(read|view|cat|open)/i, 'read', '◱', 'Read'],
  [/^(grep|glob|search|find|ls|list|rg)/i, 'search', '⌕', 'Searched'],
  [/^(bash|shell|exec|run|command|terminal)/i, 'shell', '›_', 'Ran'],
  [/^(web|fetch|http|browse)/i, 'web', '⇄', 'Fetched'],
  [/^(todo|task)/i, 'task', '☐', 'Updated tasks'],
  [/^(ask|question)/i, 'ask', '?', 'Asked'],
  [/^skill(_read)?$/i, 'skill', '✦', 'Used skill']
]
function toolKind (tool) {
  const t = String(tool || '')
  const k = TOOL_KIND.find(([re]) => re.test(t))
  return k ? { kind: k[1], mark: k[2], verb: k[3] } : { kind: 'other', mark: '◇', verb: t || 'tool' }
}

// toolRow is one call: its mark, a verb, what it touched, how long it took.
// A call with output opens to show it (with a copy); one that touched a
// file says which, so it can be found in the Diff tab.
function toolRow (t, fold) {
  const label = String(t.label || '').replace(/\s+/g, ' ').trim()
  const named = label.startsWith(t.tool + ' ') || label === t.tool
  const rest = named ? label.slice(t.tool.length).trim() : label
  const rawTarget = rest === t.detail || rest.includes(t.detail || '\0') ? rest : [rest, t.detail].filter(Boolean).join(' ')
  const k = t.skill
    ? { kind: 'skill', mark: '✦', verb: 'Used skill' }
    : /^gummi \//.test(t.tool) ? { kind: 'gummi', mark: 'g', verb: t.tool.slice(6) } : toolKind(t.tool)
  const target = t.skill || rawTarget
  const head = [
    t.parent ? h('span', { class: 'sub', title: 'by a subagent' }, '↳') : null,
    h('span', { class: 'mark', 'aria-hidden': 'true' }, k.mark),
    h('b', null, k.kind === 'other' ? t.tool : t.status === 'running' ? ({ Ran: 'Running', Read: 'Reading', Edited: 'Editing', Searched: 'Searching', Fetched: 'Fetching', 'Used skill': 'Using skill' }[k.verb] || k.verb) : k.verb),
    h('span', { class: 'target', title: rawTarget || target }, target),
    t.status === 'running' ? h('span', { class: 'spinner sm' }) : null,
    t.ms ? h('span', { class: 'ms' }, dur(t.ms)) : null
  ]
  const cls = ['tool', `k-${k.kind}`, t.status || null, t.parent ? 'by-sub' : null]
  if (t.diff?.length) {
    const d = h('details', { class: 'tcall tdiff-call' },
      h('summary', { class: 'thead' }, ...head),
      h('div', { class: 'tout' }, ...t.diff.map(diffView),
        t.output ? h('pre', { class: ['tool-out', t.status === 'fail' && 'fail'], testid: 'tool-output' }, String(t.output)) : null))
    d.open = true
    applyFold(d, fold, true)
    return h('li', { class: cls, testid: 'tool-row' }, d)
  }
  if (!t.output) return h('li', { class: cls, testid: 'tool-row' }, h('div', { class: 'thead' }, ...head))
  const out = String(t.output)
  const cut = out.startsWith('…(truncated)')
  const el = h('details', { class: 'tcall' },
    h('summary', { class: 'thead' }, ...head),
    h('div', { class: 'tout' },
      h('div', { class: 'tbar' }, cut ? h('span', { class: 'cut' }, 'truncated') : null, copyButton(out, 'Copy output', 'tool-copy')),
      h('pre', { class: ['tool-out', t.status === 'fail' && 'fail'], testid: 'tool-output' }, out)))
  // gummi's own answer to a session command (/cost, /context…) is what
  // was asked for: shown, not folded behind its row
  applyFold(el, fold, t.status === 'fail' || /^gummi \//.test(t.tool))
  return h('li', { class: cls, testid: 'tool-row' }, el)
}

// DIFF_SHOWN is how many lines of one file's diff show before the rest
// fold behind "Show more".
const DIFF_SHOWN = 40

// diffView is one file of an edit / write / patch call as a compact
// unified diff: the path, then red and green lines.
function diffView (f) {
  const lines = f.lines || []
  let adds = 0
  let dels = 0
  for (const l of lines) { if (l.kind === 'add') adds++; else if (l.kind === 'del') dels++ }
  const body = h('div', { class: 'tdiff-body', role: 'table', 'aria-label': `Changes to ${f.path}` },
    lines.map((l, i) => h('div', { class: ['tdiff-l', `tdiff-${l.kind}`, i >= DIFF_SHOWN && 'tdiff-late'], role: 'row' },
      h('span', { class: 'tdiff-g', 'aria-hidden': 'true' }, l.kind === 'add' ? '+' : l.kind === 'del' ? '−' : ''),
      h('span', { class: 'tdiff-t' }, l.kind === 'hunk' ? '⋯' : (l.text || ' ')))))
  const box = h('div', { class: 'tdiff', testid: 'tool-diff' },
    h('div', { class: 'tdiff-head' },
      h('span', { class: 'tdiff-path', title: f.path }, f.path),
      h('span', { class: 'tdiff-nadd' }, `+${adds}`), h('span', { class: 'tdiff-ndel' }, `−${dels}`)),
    body)
  if (lines.length > DIFF_SHOWN) {
    box.classList.add('tdiff-cut')
    const btn = h('button', { class: 'tdiff-more', type: 'button', testid: 'tool-diff-more' }, `Show ${lines.length - DIFF_SHOWN} more lines`)
    btn.addEventListener('click', () => {
      const cut = box.classList.toggle('tdiff-cut')
      btn.textContent = cut ? `Show ${lines.length - DIFF_SHOWN} more lines` : 'Show fewer lines'
    })
    box.append(btn)
  }
  return box
}

// ACTIVITY_SHOWN is how many of an activity's newest steps show before
// the older ones fold into "+N more".
const ACTIVITY_SHOWN = 6

// activity is everything the agent did between two messages — its tool calls
// and thoughts, in order — as a list of steps. It is open while the work is
// going on in it (a call in flight, or live: the run a busy session is still
// adding to) and folds to its summary once that is over: what was done is
// one line, and the reply under it is what a person came to read. The
// folded line ends on the last step, so it says where the work got to.
// fold is the row's identity, what the person's fold is remembered by.
export function activity (items, fold, live = false, ms = 0) {
  // a question put to the person is the card under the run, not a step of it
  const calls = items.flatMap(i => i.tools || []).filter(t => !/ask_user$|^ask$/i.test(t.tool) && !/^(dispatch|escalated):/.test(t.label || t.tool))
  const thoughts = items.filter(i => i.t === 'message').length
  const fails = calls.filter(t => t.status === 'fail').length
  const inFlight = calls.find(t => t.status === 'running')
  // a Monitor watch (webapi.StatusWatching) never settles on its own the
  // way an ordinary call does, so it earns its own word and a spinner that
  // doesn't spin: there, but not "busy", so a reply stays obviously safe
  // to send.
  const watching = calls.some(t => t.status === 'watching')
  const skills = []
  for (const c of calls) {
    if (c.skill && !skills.includes(c.skill)) skills.push(c.skill)
  }
  const took = ms || calls.reduce((n, t) => n + (t.ms || 0), 0)
  const parts = [h('b', null, live ? 'Working' : took > 0 ? `Worked for ${dur(took)}` : 'Worked')]
  if (calls.length) parts.push(plural(calls.length, 'tool call'))
  if (fails) parts.push(h('span', { class: 'fails' }, `${fails} failed`))
  if (skills.length) {
    const skText = skills.length <= 2 ? skills.join(', ') : `${skills.slice(0, 2).join(', ')} +${skills.length - 2}`
    parts.push(h('span', { class: 'act-skills', testid: 'activity-skills', title: skills.join(', ') }, `✦ ${skText}`))
  }
  if (thoughts && !calls.length) parts.push(plural(thoughts, 'thought'))
  if (watching) parts.push(h('span', { class: 'watching' }, 'watching'))
  else if (!inFlight && calls.length) parts.push(h('span', { class: 'last', testid: 'activity-last' }, didLast(calls)))
  // each step's fold is keyed by its place in the run, which only grows
  let n = 0
  const steps = items.flatMap(it => {
    if (it.t === 'tools') return (it.tools || []).map(t => toolRow(t, fold && `${fold}#${n++}`))
    const d = h('details', { class: 'tcall' },
      h('summary', { class: 'thead' }, h('span', { class: 'mark', 'aria-hidden': 'true' }, '∴'), h('b', null, 'Thought'),
        h('i', { class: 'target' }, firstLine(it.text))),
      h('div', { class: 'thought-body' }, md(it.text)))
    applyFold(d, fold && `${fold}#${n++}`, false)
    return [h('li', { class: 'tool thought', testid: 'thought-row' }, d)]
  })
  // the older steps a person asked for stay shown as the run grows
  const all = !!fold && unclamped.has(foldKey(fold))
  const hidden = !all && steps.length > ACTIVITY_SHOWN ? steps.slice(0, steps.length - ACTIVITY_SHOWN) : []
  const list = h('ol', { class: 'steps' }, ...steps.slice(hidden.length))
  if (hidden.length) {
    const more = h('li', { class: 'more-steps' }, h('button', {
      type: 'button',
      testid: 'activity-more',
      onclick: () => { if (fold) unclamped.add(foldKey(fold)); more.replaceWith(...hidden) }
    }, `+${hidden.length} more…`))
    list.prepend(more)
  }
  const el = h('details', { class: ['tools activity', live && 'livelist'], testid: 'activity' },
    h('summary', null, icon('right'), h('span', { class: 'x' }, parts.flatMap((p, i) => i ? [h('span', { class: p.classList?.contains('last') ? 'act-sep act-sep-last' : 'act-sep' }, ' · '), p] : [p]))),
    h('div', { class: 'body' }, list))
  applyFold(el, fold, live || watching || !!inFlight)
  return el
}

// runSpan is how long a run of turns took, off their own stamps.
function runSpan (run) {
  const at = run.filter(t => t.time).map(t => [new Date(t.time).getTime(), t.tool?.ms || 0])
  if (!at.length) return 0
  return Math.max(...at.map(([t, ms]) => t + ms)) - at[0][0]
}

// didLast is where a run got to, said as done: "ran go test", "read
// README.md, doc.go".
function didLast (calls) {
  const t = calls[calls.length - 1]
  if (t.skill) return `used skill ${t.skill}`
  const kind = toolKind(t.tool).kind
  const word = { shell: 'ran', read: 'read', edit: 'edited', search: 'searched' }[kind]
  const what = (c) => String(c.detail || String(c.label || '').replace(c.tool, '')).replace(/\s+/g, ' ').trim()
  if (!word) return lastStep(t)
  if (kind === 'read') {
    const same = []
    for (let i = calls.length - 1; i >= 0 && !calls[i].skill && toolKind(calls[i].tool).kind === 'read' && same.length < 3; i--) {
      const name = what(calls[i])
      if (!same.includes(name)) same.unshift(name)
    }
    return `${word} ${same.join(', ')}`
  }
  return `${word} ${what(t)}`
}

// lastStep is a call in the words its row uses: the verb and what it
// touched.
function lastStep (t) {
  if (t.skill) return `used skill ${t.skill}`
  const label = String(t.label || '').replace(/\s+/g, ' ').trim()
  const rest = label.startsWith(t.tool + ' ') || label === t.tool ? label.slice(t.tool.length).trim() : label
  const k = /^gummi \//.test(t.tool) ? { kind: 'gummi', verb: t.tool.slice(6) } : toolKind(t.tool)
  return [k.kind === 'other' ? t.tool : k.verb, rest || t.detail].filter(Boolean).join(' ')
}

// ---- the live block ----
// What the session's log does not hold yet: the message still streaming, the tool in flight, and
// the session's live conversation (freeform), which never reaches the
// log. Every part is kept by key and drawn again only when what it says
// moved, and the block is reconciled in place rather than refilled: a
// streaming delta redraws only the tail, and a workspace change elsewhere
// redraws nothing — a part that was taken out and put back would lose the
// reader's selection in it and the scroll of its output.
const turnNodes = new Map()
let turnsFor = null
// A live conversation sends only its newest turns and how many came before
// them (omitted). The earlier ones a person asked for are kept here, per
// conversation: from, the first one's number, and turns, the run of them
// up to where the block starts — kept that way as the block slides on, and
// cut back when the conversation is (a rewind, a clear).
const earlier = new Map() // kind -> { from, turns }
const fetching = new Set() // kinds with an earlier read on the way

function renderLive () {
  const box = $('#thread-live')
  const r = state.session || row(state.sel)
  const l = state.live
  // the log may have drawn "has not started" before the conversation came
  if (talking(l)) $('#thread-items [data-testid="thread-empty"]')?.remove()
  if (turnsFor !== state.sel) { turnNodes.clear(); earlier.clear(); turnsFor = state.sel }
  const parts = []
  if (r) {
    if (l) {
      if (l.busy) parts.push(busyLine('live', 'live', `agent is ${l.verb || 'working'}`, null))
      const c = l.freeform
      if (c && (c.turns?.length || c.streaming || c.busy || c.sending || c.err)) {
        parts.push(...talk('freeform', c, {
          role: c.role || 'implementer',
          busy: 'live-freeform',
          own: true
        }))
      }
    } else if (r.status === 'running') {
      parts.push(busyLine('live', 'run', `agent is ${r.running?.verb || 'working'}`, null))
    }
  }
  // the line the person just sent, until a live read draws it (or the
  // server says it went elsewhere): one the server already shows on its
  // way, or as its newest line, is not drawn twice
  const o = state.outgoing
  if (o && o.id === state.sel && !shows(l, o.text)) {
    parts.push(cached('outgoing', o.text, () => you({ text: o.text, via: 'sending' })))
  }
  const sc = $('#thread')
  reconcile(box, parts)
  stickToEnd(sc)
}

// talk is a conversation as the thread draws it under its head: its
// turns, the line on its way to it,
// the working line while it works — what it is doing, the call in flight,
// what it has cost and how full it is — and its error. own marks the
// session's own session, whose watches, objective and queued lines are the
// session's to act on.
function talk (key, c, { role, busy, own = false }) {
  const parts = conversation(key, c, role)
  if (c.sending) parts.push(cached(`${key}:sending`, c.sending, () => you({ text: c.sending, via: 'sending' })))
  if (own && c.watches?.length) parts.push(cached(`${key}:watches`, JSON.stringify(c.watches), () => watches(c.watches)))
  if (own && c.objective) parts.push(cached(`${key}:objective`, JSON.stringify(c.objective), () => objectiveStrip(state.sel, c.objective)))
  if (own && c.queued?.length) parts.push(cached(`${key}:queued`, JSON.stringify(c.queued), () => queued(state.sel, c.queued)))
  const stepping = c.busy && !c.streaming && c.tool && c.turns?.some(t => t.tool?.status === 'running')
  if (c.busy && !stepping) {
    const toolText = c.tool ? (c.tool.skill ? `using skill ${c.tool.skill}` : String(c.tool.label || c.tool.tool).replace(/\s+/g, ' ')) : null
    const words = [c.verb || 'thinking', toolText].filter(Boolean).join(' · ')
    const ctx = c.context?.limit ? `${Math.round(100 * c.context.tokens / c.context.limit)}% context` : null
    parts.push(busyLine(busy, `${key}:busy`, words, [c.spent ? cr(c.spent) : null, ctx].filter(Boolean).join(' · ') || null))
  }
  if (c.err) parts.push(cached(`${key}:err`, c.err, () => h('div', { class: 'live badc' }, c.err)))
  return parts
}

// reconcile makes parent's children els, in order, moving or taking out
// only the nodes that are not already where they belong.
function reconcile (parent, els) {
  els.forEach((el, i) => place(parent, el, i))
  while (parent.children.length > els.length) parent.lastChild.remove()
}

// busyLine is a run's working line: a spinner, what it is doing, and what
// it has cost. It keeps its node while it is busy, its words changed in
// place, so the spinner does not start over on every delta.
function busyLine (testid, key, words, spent) {
  const el = cached(`${key}:line`, testid, () => h('div', { class: 'live', testid },
    h('span', { class: 'spinner' }), h('span', { class: 'shimmer' }), h('span', { class: 'spent' })))
  const [, w, sp] = el.children
  if (w.textContent !== words) w.textContent = words
  if (sp.textContent !== (spent || '')) sp.textContent = spent || ''
  sp.hidden = !spent
  return el
}

// rewind takes a freeform conversation back to before one of the person's
// messages and puts it in the composer. Only the conversation: the workspace
// keeps what changed since, and the session says so.
async function rewind (id, back) {
  try {
    const r = await post(sessionPath(id, 'rewind'), { back })
    restoreComposer(r.text)
    toast('Rewound — edit and send. What it changed in the workspace stays.')
  } catch (e) { toast(e.message) }
}

// queued is what was said while the agent was mid-turn, waiting to go as
// its next turn: each line can be taken back to edit, or dropped.
function queued (id, lines) {
  const take = async (i, edit) => {
    try {
      const r = await post(sessionPath(id, `queue/${i}/take`))
      if (edit) restoreComposer(r.text)
    } catch (e) { toast(e.message) }
  }
  return h('div', { class: 'queued', testid: 'queued' },
    ...lines.map((text, i) => h('div', { class: 'queued-line' },
      h('span', { class: 'via' }, 'queued'), h('span', { class: 'text' }, text),
      h('button', { type: 'button', title: 'Edit', testid: 'queued-edit', onclick: () => take(i, true) }, 'edit'),
      h('button', { type: 'button', title: 'Cancel', testid: 'queued-cancel', onclick: () => take(i, false) }, '×'))))
}

// objectiveStrip is the session's objective (DESIGN §19.11): where it
// stands, what it is, the auditor's last note, and the verbs that act on
// it — each the session's own /objective command, sent as its menu row.
function objectiveStrip (id, o) {
  const act = async verb => {
    try {
      await post(sessionPath(id, 'actions/objective'), { message: verb })
    } catch (e) { toast(e.message) }
  }
  const verbs = o.state === 'active' ? ['pause', 'stop', 'clear'] : o.state === 'paused' ? ['resume', 'clear'] : ['clear']
  const head = [o.state, `${o.turns}/${o.cap} turns`, o.auditing ? 'auditing…' : null].filter(Boolean).join(' · ')
  return h('div', { class: ['objective', `obj-${o.state}`], testid: 'objective' },
    h('div', { class: 'objective-head' },
      h('span', { class: 'via' }, 'objective'), h('span', { class: 'obj-state', testid: 'objective-state' }, head),
      ...verbs.map(v => h('button', { type: 'button', testid: `objective-${v}`, onclick: () => act(v) }, v))),
    h('div', { class: 'obj-text' }, o.text),
    o.check ? h('div', { class: 'obj-note' }, `check: ${o.check}`) : null,
    o.note ? h('div', { class: 'obj-note', testid: 'objective-note' }, o.note) : null)
}

// watches are the gummi watches the session has running; each reports
// back to the agent as a turn of its own.
function watches (lines) {
  return h('div', { class: 'queued', testid: 'watches' },
    ...lines.map(text => h('div', { class: 'queued-line watch' },
      h('span', { class: 'via' }, 'watching'), h('span', { class: 'text' }, text))))
}

// activityItems shapes a live run of tool and thinking turns the way the
// server shapes a settled activity item.
function activityItems (run) {
  const items = []
  for (const t of run) {
    if (!t.tool) { items.push({ t: 'message', author: 'thinking', text: t.text }); continue }
    const last = items[items.length - 1]
    if (last?.t === 'tools') last.tools.push(t.tool)
    else items.push({ t: 'tools', tools: [t.tool] })
  }
  return items
}

// conversation draws a session's settled turns (each run of tool calls and
// thoughts folded into one activity row) and the message still streaming.
// earlierFor is the earlier turns kept for conversation kind that run
// straight on into its block, or null. A block that slid past them since
// asks for the turns between, and draws without them until those land.
function earlierFor (kind, c) {
  const e = earlier.get(kind)
  if (!e) return null
  const omitted = c.omitted || 0
  if (omitted <= e.from) { earlier.delete(kind); return null }
  const to = e.from + e.turns.length
  if (to > omitted) e.turns = e.turns.slice(0, omitted - e.from)
  if (to < omitted) { loadEarlier(kind, omitted); return null }
  return e
}

// loadEarlier reads the turns of conversation kind before turn before:
// the window above what is drawn, which a person asked for (asked), or
// the gap a sliding block opened below what is kept, which a redraw asks
// for on its own and so must neither redraw nor speak up.
async function loadEarlier (kind, before, asked = false) {
  if (fetching.has(kind)) return
  fetching.add(kind)
  if (asked) renderLive() // the button says it is loading
  const id = state.sel
  const sc = $('#thread')
  let grew = false
  try {
    const r = await get(sessionPath(id, `live/earlier?conv=${encodeURIComponent(kind)}&before=${before}`))
    if (state.sel !== id) return
    const e = earlier.get(kind)
    const to = e ? e.from + e.turns.length : 0
    if (!e) {
      earlier.set(kind, { from: r.from, turns: r.turns || [] })
      grew = true
    } else if (before === e.from) {
      e.turns = (r.turns || []).concat(e.turns)
      e.from = r.from
      grew = true
    } else if (r.from <= to) {
      e.turns = e.turns.concat((r.turns || []).slice(to - r.from))
    } else {
      earlier.delete(kind) // the block ran too far ahead to stitch: asked for again
    }
  } catch (err) {
    if (state.sel === id && asked) toast(`Earlier turns did not load: ${err.message}`)
    // a gap that would not fill is let go rather than asked for on every redraw
    if (!asked) earlier.delete(kind)
  } finally {
    fetching.delete(kind)
  }
  if (state.sel !== id) return
  // turns put above the reader keep what they were reading where it was
  const below = sc.scrollHeight - sc.scrollTop
  renderLive()
  if (grew && !following) sc.scrollTop = sc.scrollHeight - below
}

function conversation (kind, c, role) {
  const out = []
  const head = earlierFor(kind, c)
  const turns = head ? head.turns.concat(c.turns || []) : (c.turns || [])
  // first is the number of turns[0] in the whole conversation, which keys
  // its nodes: a key that moved with the block's window redrew every turn
  // on every one it slid
  const first = head ? head.from : (c.omitted || 0)
  if (first > 0) {
    const busy = fetching.has(kind)
    out.push(cached(`${kind}:earlier`, `${first}|${busy}`, () => h('div', { class: 'earlier-turns' }, h('button', {
      type: 'button',
      testid: `live-${kind}-earlier`,
      disabled: busy,
      onclick: () => loadEarlier(kind, first, true)
    }, busy ? 'Loading earlier turns…' : `Show earlier turns (${first} more)`))))
  }
  let run = []
  let start = 0
  // an agent's turn is headed once: who, on what, when
  let headed = false
  const head1 = (i, time) => {
    if (headed) return
    headed = true
    out.push(cached(`${kind}:agent:${first + i}`, `${time || ''}|${c.model || ''}`, () => agentHead(c.model, time)))
  }
  // live is the run a busy session is still adding to: the last one, with
  // nothing said after it yet
  const flush = (live = false) => {
    if (!run.length) return
    const sig = `${live}:` + run.map(t => t.tool ? `${t.tool.status}|${t.tool.label}|${t.tool.skill || ''}|${t.tool.ms || 0}|${(t.tool.output || '').length}|${t.tool.diff?.length || 0}` : `k|${(t.text || '').length}`).join(';')
    const key = `${kind}:act:${first + start}`
    const span = runSpan(run)
    head1(start, run[0].time)
    const el = cached(key, sig, () => activity(activityItems(run), key, live, span))
    const last = run[run.length - 1]
    if (live && last.tool?.status === 'running' && last.time) el.dataset.since = last.time
    out.push(el)
    run = []
  }
  turns.forEach((t, i) => {
    if (t.tool || t.author === 'thinking') {
      if (!run.length) start = i
      run.push(t)
      return
    }
    flush()
    const mine = t.author === 'you'
    // a freeform session's own messages can be rewound to, between turns:
    // back counts them from the newest, which is how the server names one.
    // A reply's "rewind to here" takes back what was said after it
    const idle = kind === 'freeform' && !c.busy
    const back = idle && mine ? turns.slice(i).filter(x => x.author === 'you').length : 0
    const after = idle && !mine && turns[i + 1]?.author === 'you' ? turns.slice(i + 1).filter(x => x.author === 'you').length : 0
    // back moves with every line sent after this one and with the busy
    // flag: it is set on the button rather than drawing the line again
    const sig = `${t.author}|${(t.text || '').length}|${(t.attachments || []).length}|${state.session?.files?.url || ''}|${c.model || ''}`
    const mkey = `${kind}:${first + i}`
    if (mine) headed = false
    else if (t.author !== 'gummi') head1(i, t.time)
    const el = cached(mkey, sig, () => mine
      ? you({ text: t.text, by: t.by, time: t.time, attachments: t.attachments, key: mkey, rewind: kind === 'freeform' ? (e) => rewind(state.sel, Number(e.currentTarget.dataset.back)) : null })
      : message({ author: t.author, text: t.text, key: mkey, time: t.time, rewind: kind === 'freeform' ? (e) => rewind(state.sel, Number(e.currentTarget.dataset.back)) : null }))
    const rw = el.querySelector('.rewind')
    const n = mine ? back : after
    if (rw) { rw.hidden = !n; rw.dataset.back = String(n) }
    out.push(el)
  })
  if (c.busy && !c.streaming && !headed && !run.length) head1(turns.length, null)
  if (run.length) flush(!!c.busy && !c.streaming)
  if (c.streaming) {
    // while it is still being written, the text ends in a caret: "Done:"
    // halfway through is the start of a sentence, not a verdict
    head1(turns.length, null)
    out.push(h('div', { class: ['msg reply live-msg', c.busy && 'writing'], testid: 'live-streaming' },
      // a message left half-written when its session stopped (paused,
      // parked, failed) says it was cut off, not that it is still coming
      c.busy ? null : h('div', { class: 'who' }, h('span', { class: 'mono badc', testid: 'live-interrupted' }, 'interrupted')), h('div', { class: 'body' }, md(c.streaming))))
  }
  return out
}

function cached (key, sig, make) {
  const have = turnNodes.get(key)
  if (have && have.sig === sig) return have.el
  const el = make()
  turnNodes.set(key, { sig, el })
  return el
}
