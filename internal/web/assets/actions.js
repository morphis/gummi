// actions.js — a session's menu (Session.actions): the things the TUI offers on a
// session besides answering its decision. An action that needs input (a
// message, a number, or a yes) collects it in a dialog first, prefilled
// with the action's default (the current budget, the title); then POST /api/sessions/{id}/actions/{action} runs it on the server,
// through the code the TUI's key runs.
//
// The server may still stop on a question the request did not answer (a
// "needs" or "confirm" question — a 202, which api.js throws as the 409 it
// used to be — with the question): the dialog asks it and sends
// again. A yes is never the page's to give on its own: an action that asks
// one (delete, clean, close …) is sent bare first, and the question the
// server answers with — its own words, line breaks and all — is what the
// dialog shows; the yes sent back is the token that question came with,
// which answers that question and nothing else. A refusal stays in the
// dialog, in the workspace's own words.

import { h, clear, isMobile, dollarsInput, parseDollars, sessionName } from './dom.js?v=__ASSET_V__'
import { post, sessionPath } from './api.js?v=__ASSET_V__'
import { openModal, openView } from './views.js?v=__ASSET_V__'
import { toast, hush } from './toast.js?v=__ASSET_V__'
import { state, set } from './store.js?v=__ASSET_V__'
import { openModelPicker, openEffortPicker } from './session.js?v=__ASSET_V__'

const NOUN = { message: 'Message', number: 'Dollars', text: 'Value' }

// GO is the confirm button of an entry whose label is a noun (the menu
// row names what it sets): the button says what pressing it does.
const GO = { envelope: 'Set budget' }

function cap (s) { s = String(s || ''); return s ? s[0].toUpperCase() + s.slice(1) : s }

// goLabel is the dialog's confirm button for an action.
function goLabel (a) { return GO[a.id] || cap(a.label) }

export async function runAction (session, a) {
  // a session's model has a surface of its own (session.js): the generic
  // one-field dialog cannot carry an agent and a model
  if (a.needs === 'model') { openModelPicker(); return }
  if (a.needs === 'effort') { openEffortPicker(); return }
  // a heartbeat is a schedule: the Schedules view's form, aimed at this session
  if (a.needs === 'schedule') { openView('schedules', { heartbeat: session.id }); return }
  if (!a.needs || a.needs === 'confirm') {
    try {
      await send(session.id, a, {})
    } catch (err) {
      // an action with no input can still stop on a question: ask it
      if (err.status === 409 && (err.data?.error === 'needs' || err.data?.error === 'confirm')) {
        dialog(session, a, { ask: err.data })
      } else {
        toast(err.message, { err: true })
      }
    }
    return
  }
  dialog(session, a)
}

// dialog collects an action's input. ask is the question the server
// answered a first try with: what it stopped on, and what it needs.
function dialog (session, a, { ask = null } = {}) {
  const fields = new Map() // need -> { el, value() }
  const body = h('div', { class: 'aform' })
  const question = h('p', { class: 'aq', testid: 'action-question' }, a.detail ? cap(a.detail) + '.' : `${cap(a.label)} on ${sessionName(session.id)}.`)
  const error = h('p', { class: 'aerr', testid: 'action-error', role: 'alert', hidden: true })
  // the tokens of the questions the server asked and this dialog showed:
  // clicking yes under one sends it back, with any asked before it
  const confirms = []
  let asked = ''
  body.append(question)
  const addField = (need) => {
    if (!need || need === 'confirm' || fields.has(need)) return
    const f = fieldFor(session, a, need)
    fields.set(need, f)
    body.append(f.el)
  }
  addField(a.needs)
  body.append(error)
  const takeAsk = (e) => {
    if (e.error === 'confirm' || e.needs === 'confirm') {
      // the server's question, verbatim; its token is the only yes
      asked = e.confirm || ''
      question.classList.add('asked')
      clear(question).append(sentence(e.text) || `${cap(a.label)} ${sessionName(session.id)}?`)
      go.textContent = `Yes, ${a.label}`
      go.classList.add('danger')
    } else {
      addField(e.needs)
      clear(question).append(sentence(e.text) || question.textContent)
    }
  }
  const m = openModal({
    title: `${cap(a.label)} · ${sessionName(session.id)}`,
    testid: 'action-dialog',
    session: session.id,
    // the head redraws under a dialog: focus goes back to its menu button
    returnTo: '[data-testid="session-actions"]',
    body,
    actions: [
      { label: 'Cancel', testid: 'action-cancel' },
      {
        label: goLabel(a),
        primary: true,
        danger: a.danger,
        testid: 'action-confirm',
        onClick: async () => {
          const req = {}
          for (const [need, f] of fields) {
            const v = f.value()
            if (v === undefined) {
              // a field that cannot be sent as it stands says why, here,
              // before the workspace is asked
              const why = f.problem?.()
              if (why) { clear(error).append(why); error.hidden = false }
              f.focus?.()
              return false
            }
            Object.assign(req, v)
            void need
          }
          if (asked) { confirms.push(asked); asked = '' }
          if (confirms.length) req.confirm = confirms.join(' ')
          error.hidden = true
          go.disabled = true
          try {
            await send(session.id, a, req)
            return true
          } catch (err) {
            const e = err.data || {}
            if (err.status === 409 && (e.error === 'needs' || e.error === 'confirm')) {
              takeAsk(e)
            } else {
              // said here, where it was asked; the workspace's broadcast of
              // the same refusal is not repeated over the dialog as a toast
              hush(err.message)
              clear(error).append(sentence(err.message))
              error.hidden = false
            }
            return false
          } finally {
            go.disabled = false
          }
        }
      }
    ]
  })
  const go = m.el.querySelector('[data-testid="action-confirm"]')
  if (ask) takeAsk(ask)
  // the message box opens with the cursor at the start
  const ta = m.el.querySelector('textarea')
  if (ta) { ta.focus(); ta.setSelectionRange(0, 0); ta.scrollTop = 0 }
}

function fieldFor (session, a, need) {
  const label = h('span', { class: 'fl' }, NOUN[need] || 'Value')
  const def = a.needs === need ? (a.default || '') : ''
  if (need === 'message') {
    const ta = h('textarea', { id: 'action-input', testid: 'action-input', value: def, rows: 4, spellcheck: 'true' })
    return {
      el: h('label', { class: 'field' }, label, ta),
      value: () => ({ message: ta.value.trim() }),
      focus: () => ta.focus()
    }
  }
  if (need === 'number') {
    // a budget is typed in dollars and sent in credits, the unit the
    // contract carries; what is not a dollar amount is said here, not sent
    // for the workspace to refuse as malformed
    const inp = h('input', { id: 'action-input', testid: 'action-input', type: 'text', inputmode: 'decimal', value: def === '' ? '' : dollarsInput(def) })
    return {
      el: h('label', { class: 'field' }, label, inp, a.id === 'envelope' ? h('span', { class: 'fh' }, 'In dollars. 0 means uncapped.') : null),
      value: () => { const b = parseDollars(inp.value); return b.err ? undefined : { number: b.credits } },
      problem: () => inp.value.trim() === '' ? '' : parseDollars(inp.value).err,
      focus: () => inp.focus()
    }
  }
  if (a.id === 'rename') clear(label).append('Title')
  const inp = h('input', {
    id: 'action-input', testid: 'action-input', value: def, autocomplete: 'off', spellcheck: 'false'
  })
  return { el: h('label', { class: 'field' }, label, inp), value: () => ({ message: inp.value.trim() }), focus: () => inp.focus() }
}

// send runs the action. It throws the ApiError for the caller to place.
async function send (id, a, body) {
  // every action is sent against the stop the page shows, so one meant
  // for it is refused with "moved" rather than run at another; the server
  // refuses one that carries none while a decision is pinned
  const d = state.sel === id ? state.session?.decision : null
  if (d?.against?.token && !body.against) body = { ...body, against: d.against.token }
  const res = await post(sessionPath(id, `actions/${encodeURIComponent(a.id)}`), body)
  // what the action changed is read again, documents included
  if (res && res.id === state.sel) set({ session: res, sessionRev: (state.sessionRev || 0) + 1 })
  if (res?.ok && !res.id) {
    toast(`${cap(a.label)}: ${sessionName(id)} is gone`, { ack: id })
    // the action removed the session this page has open, and it was this
    // page's own doing: on a phone the session's screen covers the sessions, so
    // the page goes back the way the screen's back chevron does. A
    // deletion that arrives from elsewhere keeps the page still (the
    // workspace watcher in selection.js), and so does the desktop, where the
    // sessions stay beside the open session.
    if (state.sel === id && isMobile()) set({ view: 'sessions' })
  } else {
    toast(`${cap(a.label)} · ${sessionName(id)}`, { ack: id })
  }
  return res
}

function sentence (s) {
  s = String(s || '').trim()
  return s ? s[0].toUpperCase() + s.slice(1) : ''
}
