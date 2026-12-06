// memory.js — project memory as the page draws it: a document per fold,
// plain files under .gummi/memory/, never committed.

import { h, storage } from './dom.js?v=__ASSET_V__'
import { markdown } from './markdown.js?v=__ASSET_V__'

// globalMemory draws the workspace's global memory.
export function globalMemory (m) {
  return h('div', { class: 'memory', testid: 'memory' },
    h('div', { class: 'src', testid: 'memory-src' },
      m.dir ? `${m.dir} — plain files, never committed; editable by hand` : ''),
    doc('global', 'Global memory', m.global, true,
      'Nothing written yet: every session here reads this file when it starts; it is filled by hand.'))
}

// hint is a document's own first line — what the header row shows of a
// closed fold. Markdown heading markers are stripped so the hint reads
// as a line, not as markup.
function hint (text) {
  const first = (text || '').split('\n').map((l) => l.trim()).find(Boolean) || ''
  return first.replace(/^#+\s*/, '')
}

// doc builds one memory document as a fold. The default open/closed
// state comes from the viewport at render; a reader's choice is stored
// per document and per browser and wins over the default from then on.
// The choice is recorded from the summary's click — the fold's toggle
// runs as that click's default action, so el.open still holds the
// pre-toggle state and the write lands synchronously, before any
// navigation can beat the async toggle event to it.
function doc (tid, title, d, defOpen, ph) {
  const saved = storage.get(`memory-open:${tid}`, null)
  const el = h('details', { class: ['doc', 'memdoc'], testid: `memory-${tid}`, open: saved == null ? defOpen : saved },
    h('summary', null,
      h('span', { class: 'dtitle' }, title),
      d?.text ? h('span', { class: 'dhint' }, hint(d.text)) : null,
      h('span', { class: 'dpath' }, d?.path || ''),
      h('span', { class: 'chev', 'aria-hidden': 'true' }, '▸')),
    d?.text ? markdown(d.text) : h('div', { class: 'empty' }, ph))
  el.addEventListener('click', (e) => {
    if (e.target.closest('summary')) storage.set(`memory-open:${tid}`, !el.open)
  })
  return el
}