// session.js — a session from the page's side (DESIGN §19.8). A session is
// a freeform session: one agent in the workspace, on the model its person
// picked, with no stages. Two things live here.
//
// The draft: starting a session opens no dialog. The conversation column becomes
// an empty session whose budget and model sit in the composer,
// and the first message sent is what creates it (POST /api/sessions) and its
// first turn.
//
// The model picker beside Send, on a draft and on an open session: the
// agents this host can run, the models each agent says it provides (the
// server asked them live) merged with the ids the workspace already runs,
// the pairs sessions in the workspace use, and any id typed in. On a session
// that exists, a pick is the session's "model" action. A retired workflow
// session shows no picker.

import { $, h, clear, icon, isMobile, cr, money, modelName, dollarsInput, parseDollars, sessionName } from './dom.js?v=__ASSET_V__'
import { get, post, sessionPath } from './api.js?v=__ASSET_V__'
import { on, set, state } from './store.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'
import { openPop, closePop, popKind, openModelPicker as openPairPicker, openEffortPicker as openEffortPop } from './modelpick.js?v=__ASSET_V__'

let ctx = {}
let form = null // webapi.Form: the draft's choices and the picker's catalog
let formLoad = null // the /api/form fetch in flight, for a send that cannot wait on nothing

const BUDGETS = [500, 1500, 5000, 0]
const DEFAULT_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max']
const KNOWN_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']

export function initSession (c) {
  ctx = c
  // opening a session leaves the draft; what was typed stays in the composer
  // only while the draft is what it was typed into
  on(['sel'], () => { if (state.sel && state.sessionDraft) set({ sessionDraft: null }); if (state.sel && state.page) set({ page: null }) })
  on(['sessionDraft', 'session', 'sel', 'conn'], render)
  on(['draft'], retitleDraft)
  render()
}

async function loadForm () {
  const mine = (formLoad = (async () => {
    try {
      form = await get('/api/form')
    } catch (err) {
      toast(`The model list did not load: ${err.message}`, { err: true })
    }
    return form
  })())
  try { return await mine } finally { if (formLoad === mine) formLoad = null }
}

// budgetOf reads a budget typed by a person in dollars, 0 for uncapped,
// and answers it in credits. Anything else — empty, negative, finer than a
// cent — is refused with a sentence, never quietly read as 0 (which would
// be no cap at all).
export function budgetOf (raw) {
  if (String(raw ?? '').trim() === '') return { err: 'Say a budget in dollars — 0 is uncapped.' }
  const b = parseDollars(raw)
  return b.err ? { err: b.err } : { n: b.credits }
}

// budgetWord is how a draft says its budget: none picked yet and the
// workspace's default still on its way says so, rather than "uncapped".
function budgetWord (env) {
  if (env == null) return 'the workspace default'
  return env ? cr(env) : 'uncapped'
}

// newSession opens a draft in the conversation column: no title, no
// description, just the composer — the first message sent starts the
// session, and gummi names it from that message. seed, when given, is a line
// already typed elsewhere (one that read as separate work), put back in
// the composer. cameFrom is the session open before it, which Cancel goes
// back to.
let cameFrom = null
export async function newSession (seed = '') {
  closePop()
  set({ page: null })
  if (state.sel) cameFrom = state.sel
  // the draft opens at once, on what the page already knows; the form's
  // defaults fill it when they arrive, without touching what was typed
  const known = form
  // envelope null is "the workspace's default, not here yet": never 0, which
  // would start the session uncapped
  const draftOf = (f) => {
    const d = f?.models?.default || {}
    return { envelope: f ? (f.envelope || 0) : null, backend: d.backend || '', model: d.model || '', effort: d.effort || '' }
  }
  set({
    sel: null,
    session: null,
    sessionErr: null,
    thread: null,
    live: null,
    gone: null,
    sessionDraft: draftOf(known),
    // a phone opens the draft as a session's screen, in the same change:
    // a draft over the sessions is one being left (mobile.js)
    ...(isMobile() ? { view: 'thread' } : {})
  })
  ctx.clearComposer?.()
  if (seed) ctx.restoreComposer?.(seed)
  $('#composer-input')?.focus()
  const f = await loadForm()
  if (!known && f && state.sessionDraft) set({ sessionDraft: { ...draftOf(f), ...pickedOnly(state.sessionDraft) } })
}

// pickedOnly is what a person changed in a draft before its defaults came.
function pickedOnly (d) {
  const out = {}
  for (const k of ['backend', 'model', 'effort']) if (d[k]) out[k] = d[k]
  if (d.envelope != null) out.envelope = d.envelope
  return out
}

// startSession sends the draft's first message: the session is created with
// it, the page moves onto the session, and its first turn is already running.
// A refusal is thrown back to the composer, which keeps the line. atts
// are the ids of images already uploaded (the composer's paperclip) —
// they ride the description the session is seeded with, and its first turn
// carries them natively when the agent it starts on can take images.
export async function startSession (text, atts = []) {
  let d = state.sessionDraft
  if (d.envelope == null) {
    // sent before the form came: its default budget is what the session
    // starts on, so wait for it — and refuse rather than start uncapped
    await (formLoad || loadForm())
    d = state.sessionDraft || d
    if (d.envelope == null && form) d = { ...d, envelope: form.envelope || 0 }
    if (d.envelope == null) throw new Error('The workspace’s default budget did not load. Set a budget beside the composer, then send again.')
  }
  const req = { kind: 'freeform', description: text, backend: d.backend, model: d.model, envelope: d.envelope }
  if (d.effort) req.effort = d.effort
  if (atts.length) req.attachments = atts
  const c = await post('/api/sessions', req)
  set({ sessionDraft: null })
  // the workspace and the new session are read side by side: on a slow link each
  // read waited for is a round trip before the session is on screen
  await Promise.all([ctx.refreshWorkspace?.(), ctx.select(c.id)])
  toast(`${sessionName(c.id)} started on ${pairLabel(c.model || d)}`)
  return c
}

export function pairLabel (p) {
  return [p.model, p.backend].filter(Boolean).join(' · ') || 'its agent'
}

// A draft's head is named the way the session will be: by the first line
// of what is typed, live (it is the title until gummi names the session
// from its first message). Nothing typed yet, it says how a session starts.
const DRAFT_TITLE_EMPTY = 'Your first message starts it'

function draftTitle () {
  return (state.draft || '').trim().split('\n')[0].trim()
}

// retitleDraft keeps the open draft's heading on the composer's first line
// without redrawing the head under the person's typing.
function retitleDraft () {
  if (state.sel || !state.sessionDraft) return
  const t = $('#head .draft-title')
  if (!t) return
  const line = draftTitle()
  t.textContent = line || DRAFT_TITLE_EMPTY
  t.classList.toggle('untitled', !line)
}

// draftHead is the conversation's head while a draft is open.
export function draftHead () {
  const d = state.sessionDraft
  // a phone opens a new session as a session's own screen: back leaves
  // it, and the budget sits where a session's does, in its head, since
  // the composer's field has room for the model alone
  if (isMobile()) {
    const bud = h('button', {
      class: 'btn bbtn dbtn', type: 'button', testid: 'draft-budget', 'aria-haspopup': 'dialog',
      onclick: () => (popKind() === 'budget' ? closePop() : openBudget(bud))
    }, h('span', null, 'Budget '), h('b', null, d.envelope ? money(d.envelope) : budgetWord(d.envelope)))
    return [
      h('button', { class: 'iconbtn mback', type: 'button', testid: 'draft-back', title: 'Back to the sessions', 'aria-label': 'Back to the sessions', onclick: cancelDraft }, icon('back')),
      h('div', { class: 'who' },
        h('h1', { testid: 'session-title', class: ['draft-title', !draftTitle() && 'untitled'] }, draftTitle() || 'New session'),
        h('div', { class: 'meta' }, h('span', null, `in ${state.workspace?.repo || 'the workspace'}`))),
      h('div', { class: 'budget' }, bud)
    ]
  }
  return [
    h('div', { class: 'who' },
      h('h1', { testid: 'session-title', class: ['draft-title', !draftTitle() && 'untitled'] }, draftTitle() || DRAFT_TITLE_EMPTY),
      h('div', { class: 'meta' },
        h('span', null, `in ${state.workspace?.repo || 'the workspace'}`),
        h('span', null, `budget ${budgetWord(d.envelope)}`))),
    h('div', { class: 'head-actions' },
      h('button', { class: 'btn', type: 'button', testid: 'draft-cancel', onclick: cancelDraft }, 'Cancel'))
  ]
}

// draftHero is the empty conversation a draft shows.
export function draftHero () {
  const where = state.workspace?.repo || 'this workspace'
  const starters = ['Fix a failing test', 'Explain how this part of the code works', 'Look after the open pull requests']
  return h('div', { class: 'draft-hero', testid: 'draft-hero' },
    h('b', null, 'What should we work on?'),
    h('p', null, 'An agent starts in ', h('em', null, where), ' as soon as you send.'),
    h('div', { class: 'starters' }, starters.map(s => h('button', {
      class: 'btn', type: 'button', testid: 'draft-starter', onclick: () => { ctx.restoreComposer?.(s + ' '); $('#composer-input')?.focus() }
    }, s))))
}

export { cancelDraft }

function cancelDraft () {
  closePop()
  set({ sessionDraft: null })
  ctx.clearComposer?.()
  // a phone's draft is a screen over the sessions: leaving it is the list
  if (isMobile()) { set({ view: 'sessions' }); return }
  const back = state.workspace?.rows?.some(r => r.id === cameFrom) ? cameFrom : state.workspace?.rows?.[0]?.id
  if (back) ctx.select(back)
}

// draftTakesImages is whether the session this draft would start can
// take a turn's images: the agent its pair names, the form's default
// pair answering for one that has not picked (or has not loaded its
// form) — the backend-level half of the live answer a session's composer
// state reports once the session exists. The first message's attachments
// ride the description the session is seeded with, and an agent that cannot
// take them natively still gets each one by its path, so nothing here
// can be refused.
export function draftTakesImages () {
  const d = state.sessionDraft
  if (!d) return false
  const backend = d.backend || form?.models?.default?.backend || ''
  const a = (form?.models?.agents || []).find((x) => x.name === backend)
  return !!a?.images
}

// sessionPair is what the picker shows: the draft's pick, or the pair an
// open session runs on. null hides the picker.
function sessionPair () {
  if (state.sessionDraft) return state.sessionDraft
  const c = state.session
  if (c && c.model && c.status !== 'done' && c.actions?.some(a => a.id === 'model')) return c.model
  return null
}

function effortInfoFor (p) {
  if (!p) return { supported: false, levels: [], known: true }
  const backend = p.backend || form?.models?.default?.backend || ''
  const model = p.model || (backend === form?.models?.default?.backend ? (form?.models?.default?.model || '') : '')
  const ag = (form?.models?.agents || []).find((a) => a.name === backend)
  if (ag) {
    if (ag.effort === false) return { supported: false, levels: [], known: true }
    if (ag.modelEfforts && model && Object.prototype.hasOwnProperty.call(ag.modelEfforts, model)) {
      const lvls = ag.modelEfforts[model] || []
      return { supported: lvls.length > 0, levels: lvls, known: true }
    }
  }
  return { supported: true, levels: DEFAULT_EFFORTS, known: false }
}

function render () {
  const slot = $('#composer-model')
  const row = $('#composer-draft')
  if (!slot || !row) return
  clear(slot)
  clear(row)
  row.hidden = true
  const p = sessionPair()
  if (p) {
    const btn = h('button', {
      class: 'mbtn', type: 'button', testid: 'model-picker-btn',
      title: 'The agent and model this session runs on',
      'aria-haspopup': 'dialog', 'aria-expanded': 'false',
      onclick: () => (popKind() === 'model' ? closePop() : openPicker(btn))
    }, h('i', { class: 'lg', 'aria-hidden': 'true' }), h('span', { class: 'm' }, (isMobile() ? modelName(p.model).split('/').pop() : modelName(p.model)) || p.backend || 'agent'), h('span', { class: 'sr-only' }, ' ' + (p.model ? p.backend : '')), icon('chev'))
    slot.append(btn)
    const canEffort = state.sessionDraft || state.session?.actions?.some(a => a.id === 'effort')
    const eff = effortInfoFor(p)
    if (canEffort && eff.supported) {
      const ebtn = h('button', {
        class: 'mbtn ebtn', type: 'button', testid: 'effort-picker-btn',
        title: 'Reasoning effort for the selected model (/effort)',
        'aria-haspopup': 'dialog', 'aria-expanded': 'false',
        onclick: () => (popKind() === 'effort' ? closePop() : openEffort(ebtn))
      }, h('span', { class: p.effort ? 'm' : 'a' }, p.effort || 'Effort'), icon('chev'))
      slot.append(ebtn)
    }
  }
  const d = state.sessionDraft
  if (!d || isMobile()) return
  const bud = h('button', {
    class: 'dsel dbtn', type: 'button', testid: 'draft-budget', 'aria-haspopup': 'dialog',
    onclick: () => (popKind() === 'budget' ? closePop() : openBudget(bud))
  }, h('span', null, 'Budget '), h('b', null, d.envelope ? money(d.envelope) : budgetWord(d.envelope)))
  slot.append(bud)
}

// ---- popovers ----

function openBudget (anchor) {
  const d = state.sessionDraft
  const input = h('input', { class: 'inp', type: 'text', inputmode: 'decimal', value: dollarsInput(d.envelope ?? form?.envelope ?? 0), testid: 'draft-budget-input', 'aria-label': 'Budget in dollars', 'aria-describedby': 'draft-budget-err' })
  const err = h('p', { class: 'ferr', id: 'draft-budget-err', testid: 'draft-budget-error', role: 'alert', hidden: true })
  // a preset is already credits; only what was typed is dollars to read
  const apply = (v) => {
    const b = typeof v === 'number' ? { n: v } : budgetOf(v)
    if (b.err) { err.textContent = b.err; err.hidden = false; input.focus(); return }
    set({ sessionDraft: { ...state.sessionDraft, envelope: b.n } })
    closePop()
  }
  input.addEventListener('input', () => { err.hidden = true })
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); apply(input.value) } })
  const el = h('div', { class: 'spop', role: 'dialog', 'aria-label': 'Budget for the new session', testid: 'draft-budget-pop' },
    h('div', { class: 'fl' }, 'Budget for the new session'),
    h('div', { class: 'presets' }, BUDGETS.map(v => h('button', {
      class: ['btn', v === d.envelope && 'pri'], type: 'button', testid: `draft-budget-${v}`, onclick: () => apply(v)
    }, v ? cr(v) : 'uncapped'))),
    h('div', { class: 'row' }, input, h('button', { class: 'btn', type: 'button', testid: 'draft-budget-set', onclick: () => apply(input.value) }, 'Set')),
    err,
    h('p', { class: 'fh' }, 'When it runs out the session stops and asks. Raise it from the session’s head and the same conversation carries on.'))
  openPop('budget', anchor, el, { alignLeft: true })
  input.focus()
  input.select()
}

export function openModelPicker () {
  const btn = document.querySelector('[data-testid=model-picker-btn]')
  if (btn) openPicker(btn)
}

export function openEffortPicker () {
  const btn = document.querySelector('[data-testid=effort-picker-btn]') || document.querySelector('[data-testid=model-picker-btn]')
  if (btn) openEffort(btn)
}

async function openEffort (anchor) {
  if (!form) await loadForm()
  const p = sessionPair() || {}
  const info = effortInfoFor(p)
  openEffortPop(anchor, {
    levels: info.levels,
    current: p.effort || '',
    model: modelName(p.model) || p.backend || '',
    onPick: chooseEffort,
    note: state.sessionDraft
      ? 'Controls reasoning effort for the selected model.'
      : 'Changes reasoning effort for this session while keeping the conversation intact.'
  })
}

export function setDraftEffort (raw) {
  const d = state.sessionDraft
  if (!d) return { err: 'No draft open.' }
  const v = String(raw || '').trim().toLowerCase()
  if (!v || ['default', 'auto', 'clear', 'reset'].includes(v)) {
    set({ sessionDraft: { ...d, effort: '' } })
    toast('New session effort reset to default')
    return { ok: true }
  }
  const info = effortInfoFor(d)
  if (info.known && !info.supported) return { err: 'This model does not support configurable reasoning effort.' }
  if (info.known && !info.levels.includes(v)) return { err: `Effort "${v}" is not supported by this model (supported: ${info.levels.join(', ')}, or default).` }
  if (!info.known && !KNOWN_EFFORTS.includes(v)) return { err: `Unknown effort "${v}" (try ${DEFAULT_EFFORTS.join(', ')}, or default).` }
  set({ sessionDraft: { ...d, effort: v } })
  toast(`New session effort set to ${v}`)
  return { ok: true }
}

async function chooseEffort (effort) {
  closePop()
  if (state.sessionDraft) {
    set({ sessionDraft: { ...state.sessionDraft, effort } })
    toast(`New session effort set to ${effort || 'default'}`)
    return
  }
  const id = state.sel
  if (!id) return
  try {
    const c = await post(sessionPath(id, 'actions/effort'), { effort })
    if (c && state.sel === id) set({ session: c })
    toast(`${sessionName(id)} effort set to ${effort || 'default'}`)
    ctx.refresh?.(id)
  } catch (err) {
    const e = err.data || {}
    toast(e.error === 'busy' ? 'The session is mid-turn — change effort once this turn ends.' : (e.error || err.message), { err: true })
  }
}

async function openPicker (anchor) {
  if (!form) await loadForm()
  openPairPicker(anchor, {
    catalog: form?.models,
    current: sessionPair() || {},
    onPick: choose,
    note: state.sessionDraft
      ? 'Any model an installed agent runs — the ones it names itself, plus the ids this workspace has used.'
      : 'Switching keeps the conversation: the next turn runs on the new model with what was said so far.'
  })
}

// choose applies a pick: to the draft, or as the open session's "model"
// action, whose refusal (a turn in flight, an id the agent would refuse)
// is said where the picker was.
async function choose (backend, model) {
  closePop()
  if (state.sessionDraft) {
    const next = { ...state.sessionDraft, backend, model }
    if (next.effort) {
      const info = effortInfoFor(next)
      if (info.known && (!info.supported || !info.levels.includes(next.effort))) next.effort = ''
    }
    set({ sessionDraft: next })
    return
  }
  const id = state.sel
  if (!id) return
  try {
    const c = await post(sessionPath(id, 'actions/model'), { backend, model })
    if (c && state.sel === id) set({ session: c })
    toast(`${sessionName(id)} now runs on ${pairLabel({ backend, model })}`)
    ctx.refresh?.(id)
  } catch (err) {
    const e = err.data || {}
    toast(e.error === 'busy' ? 'The session is mid-turn — switch once this turn ends.' : (e.error || err.message), { err: true })
  }
}
