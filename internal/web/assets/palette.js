// palette.js — ⌘K / Ctrl-K: jump to any session by id or words (sessions that need
// you first), or open one of the workspace's surfaces by name. Also the `?`
// sheet that lists the keys.

import { h, clear, needsWord, ref } from './dom.js?v=__ASSET_V__'
import { rows } from './store.js?v=__ASSET_V__'
import { openOverlay, openView, VIEW_LABELS } from './views.js?v=__ASSET_V__'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform || '')

// GLYPH marks a session row by its status: closed, retired (a row of a
// retired kind, read-only) or open.
const GLYPH = { done: '✔', retired: '○' }

// said is a session's status in the palette's words.
function said (r) {
  if (r.status === 'needs') return needsWord(r.needs)
  return r.status === 'idle' ? 'open' : r.status === 'done' ? 'closed' : r.status
}

// extra is the page's own commands besides the views: [{ id, label, run }]
// (a new session, notifications on this device).
export function palette (select, extra = []) {
  const input = h('input', { testid: 'palette-input', placeholder: 'Jump to a session, or open a view', 'aria-label': 'Jump to a session', autocomplete: 'off', role: 'combobox', 'aria-expanded': 'true', 'aria-controls': 'palette-res' })
  const res = h('div', { class: 'res', id: 'palette-res', role: 'listbox', testid: 'palette-results' })
  const panel = h('div', { class: 'palette', role: 'dialog', 'aria-label': 'Jump to a session', testid: 'palette' },
    input, res,
    h('div', { class: 'foot' }, h('span', null, h('kbd', null, '↑↓'), ' move'), h('span', null, h('kbd', null, 'enter'), ' open'), h('span', null, h('kbd', null, 'esc'), ' close')))
  const ov = openOverlay(panel, { returnTo: '#btn-palette' })
  let hi = 0
  const commands = [
    ...extra.map(c => ({ cmd: c.id, label: c.label, run: c.run })),
    ...Object.entries(VIEW_LABELS).map(([k, label]) => ({ cmd: k, label, run: () => openView(k) }))
  ]
  const list = () => {
    const q = input.value.toLowerCase().trim()
    // the words a session matches on are the rail filter's (rail.js matches)
    const sessions = rows().filter(r => !q || `${r.id} ${ref(r.id)} ${r.type || ''} ${r.title} ${said(r)}`.toLowerCase().includes(q))
      .sort((a, b) => (b.status === 'needs') - (a.status === 'needs'))
      .map(r => ({ session: r }))
    // the commands are listed after the sessions from the start, so what the
    // palette can open is seen before anything is typed
    const cmds = commands.filter(c => !q || c.label.toLowerCase().includes(q))
    return [...sessions, ...cmds]
  }
  const choose = (it) => {
    ov.close()
    if (it.session) select(it.session.id)
    else it.run()
  }
  const draw = () => {
    const l = list()
    hi = Math.min(hi, Math.max(0, l.length - 1))
    clear(res)
    if (!l.length) { res.append(h('div', { class: 'none' }, 'Nothing matches.')); return }
    l.forEach((it, i) => {
      const r = it.session
      res.append(h('button', {
        class: i === hi && 'hi', type: 'button', role: 'option', 'aria-selected': String(i === hi),
        testid: r ? `palette-row-${r.id}` : `palette-view-${it.cmd}`,
        onclick: () => choose(it)
      }, r
        ? [h('span', { class: 'g', 'aria-hidden': 'true' }, GLYPH[r.status] || '◆'), h('span', { class: 'id' }, ref(r.id)), h('span', { class: 't' }, r.title), h('span', { class: 's' }, said(r))]
        : [h('span', { class: 'g' }, '→'), h('span', { class: 'id' }, 'open'), h('span', { class: 't' }, it.label), h('span', { class: 's' }, '')]))
    })
    res.querySelector('.hi')?.scrollIntoView({ block: 'nearest' })
  }
  input.addEventListener('input', () => { hi = 0; draw() })
  input.addEventListener('keydown', (e) => {
    const l = list()
    if (e.key === 'ArrowDown') { e.preventDefault(); hi = Math.min(hi + 1, l.length - 1); draw() }
    if (e.key === 'ArrowUp') { e.preventDefault(); hi = Math.max(hi - 1, 0); draw() }
    if (e.key === 'Enter' && l[hi]) { e.preventDefault(); choose(l[hi]) }
  })
  draw()
  input.focus()
}

export function keysHelp () {
  const k = (...keys) => h('span', null, keys.map((x, i) => [i ? ' ' : '', h('kbd', null, x)]))
  const panel = h('div', { class: 'palette', role: 'dialog', 'aria-label': 'Keyboard shortcuts', tabindex: '-1', testid: 'keys-help' },
    h('h2', { class: 'sr-only' }, 'Keyboard shortcuts'),
    h('div', { class: 'keys' },
      h('h3', null, 'Anywhere'),
      k(MAC ? '⌘K' : 'Ctrl K'), h('span', null, 'Jump to a session, or open a view'),
      k('n'), h('span', null, 'Next session that needs you'),
      k('j', 'k'), h('span', null, 'Next session · previous session'),
      k('/'), h('span', null, 'Filter the sessions · ', h('kbd', null, 'esc'), ' clears it'),
      k('c'), h('span', null, 'Write in the composer · ', h('kbd', null, 'esc'), ' leaves it'),
      k('['), h('span', null, 'Collapse or expand the rail'),
      k(']'), h('span', null, 'Close the surface beside the thread, or open it again'),
      h('h3', null, 'The open session'),
      k('.'), h('span', null, 'Its actions'),
      h('h3', null, 'Beside the thread'),
      k('g', 'm'), h('span', null, 'Memory (a session’s only)'),
      k('g', 'r'), h('span', null, 'Cost'),
      k('g', 't'), h('span', null, 'Terminal (a workspace served with --terminal)'),
      h('h3', null, 'Open decision'),
      k('1–9'), h('span', null, 'Pick an answer — in an empty composer too, so to start a message with a digit type something before it'),
      k('↑', '↓'), h('span', null, 'Move between answers (composer empty)'),
      k('enter'), h('span', null, 'Does what the line under the composer says')),
    h('div', { class: 'foot' }, 'Letter keys work when the composer is not focused. No alt chords: alt+d is the browser’s address bar on Windows and Linux.'))
  openOverlay(panel, { returnTo: '#btn-keys' })
  panel.focus()
}
