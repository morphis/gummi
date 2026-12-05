// top.js — the header bar: the workspace and its menu, the box that opens
// the palette, the workspace's two counts while they are above zero (each
// jumps to the next such session), the connection state while it is
// anything but live, the theme and who is looking.

import { $, h, icon, initials, clear } from './dom.js?v=__ASSET_V__'
import { on, state } from './store.js?v=__ASSET_V__'

const VIEWER_TINTS = ['#2F7D5B', 'var(--accent)', 'var(--needs)', 'var(--run)', 'var(--err)']

export function initTop ({ nextNeeding, nextRunning, palette, toggleRail }) {
  $('#rail-toggle').append(icon('rail'))
  $('#rail-toggle').addEventListener('click', toggleRail)
  const mac = /Mac|iPhone|iPad/.test(navigator.platform || '')
  $('#btn-palette').append(icon('search'), h('span', null, 'Jump to a session, search threads, run a command…'), h('kbd', null, mac ? '⌘K' : 'Ctrl K'))
  $('#ws-menu').append(icon('chev'))
  if (!mac) $('#btn-palette').title = 'Jump to a session, or open a view (Ctrl K)'
  $('#btn-palette').addEventListener('click', palette)
  $('#p-next').addEventListener('click', nextNeeding)
  $('#p-running').addEventListener('click', nextRunning)
  on(['workspace', 'identity'], renderCounts)
  on(['conn'], renderConn)
  on(['viewers', 'identity'], renderPresence)
  renderConn()
}

function renderCounts () {
  const b = state.workspace
  $('#ws-repo').textContent = b?.repo || state.identity?.repo || ''
  const name = b?.name || ''
  $('#ws-name').textContent = name
  $('#ws-name').hidden = !name
  $('#p-needs').textContent = b?.counts?.needs ?? 0
  $('#p-run').textContent = b?.counts?.running ?? 0
  $('#p-next').hidden = !b?.counts?.needs
  $('#p-running').hidden = !b?.counts?.running
  // a named instance leads the tab title, ahead of "gummi": a tab strip
  // truncates long titles, and several workspaces open side by side are told
  // apart by the name only if it survives that truncation
  const title = [b?.name, 'gummi', b?.repo].filter(Boolean).join(' · ')
  document.title = b?.counts?.needs ? `(${b.counts.needs}) ${title}` : title
}

function renderConn () {
  const pill = $('#p-conn')
  const live = state.conn === 'live'
  pill.dataset.state = state.conn
  pill.classList.toggle('live', live)
  pill.classList.toggle('off', state.conn === 'reconnecting')
  clear(pill)
  const words = live ? 'live' : state.conn === 'reconnecting' ? 'reconnecting · answers paused' : 'connecting'
  // the words fold away on a narrow window, where the dot alone is shown:
  // they stay its name and its tooltip
  pill.title = `Connection: ${words}`
  pill.setAttribute('aria-label', `Connection: ${words}`)
  pill.append(live ? h('span', { class: 'dot ok' }) : h('span', { class: 'spinner' }), h('span', { class: 'ct' }, words))
}

// The avatar is you; anyone else looking stands beside it.
function renderPresence () {
  const box = $('#presence')
  clear(box)
  const vs = state.viewers || []
  const me = state.identity?.deviceId
  const mine = state.identity?.person || vs.find(v => v.deviceId === me)?.person || 'you'
  const names = vs.map(v => `${v.deviceId === me ? 'you' : v.person} (${v.device})`)
  box.title = vs.length ? `Viewing now: ${names.join(', ')}` : ''
  box.setAttribute('aria-label', box.title || 'Nobody else is viewing')
  const people = [{ person: mine, device: 'this browser' }]
  for (const v of vs) if (!people.some(p => p.person === v.person)) people.push(v)
  people.slice(0, 4).forEach((v, i) => {
    box.append(h('span', { testid: i || vs.length ? 'viewer' : 'avatar', title: `${v.person} · ${v.device}`, style: { '--vc': i ? VIEWER_TINTS[hash(v.person) % VIEWER_TINTS.length] : VIEWER_TINTS[0] } }, initials(v.person)))
  })
  if (people.length > 4) box.append(h('span', { class: 'more' }, `+${people.length - 4}`))
}

function hash (s) {
  let n = 0
  for (const c of String(s)) n = (n * 31 + c.charCodeAt(0)) >>> 0
  return n
}
