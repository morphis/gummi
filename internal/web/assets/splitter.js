// splitter.js — the drag edge of a pane: one separator that resizes the pane
// it stands on, by pointer, by arrow keys, and back to its default on a
// double click. The pane says where the edge is (side), what widths there is
// room for now (bounds), how to apply one (apply) and what the default is
// (reset); splitter.js does the grabbing and says the width aloud.

import { h } from './dom.js?v=__ASSET_V__'

// makeHandle is the separator element: a thin edge that shows an accent while
// the pointer rests on it or drags it, at the pane's right edge.
export function makeHandle ({ label, testid }) {
  return h('div', {
    class: ['splitter', 'edge-right'],
    testid,
    role: 'separator',
    'aria-orientation': 'vertical',
    'aria-label': label,
    tabindex: '0'
  })
}

// bindSplitter wires handle to the pane it resizes. bounds() answers the
// room there is for a width now — the floor and the ceiling — and apply
// sets one inside them; reset goes back to the default. Keys move by the
// same step the terminal's resizer uses, and a double click resets. It
// answers with sync, for a caller whose window resize redraws the width
// behind the handle's back.
export function bindSplitter (handle, pane, { bounds, apply, reset }) {
  let drag = false
  const widthAt = (clientX) => clientX - pane.getBoundingClientRect().left
  const sync = () => requestAnimationFrame(() => {
    const w = Math.round(pane.getBoundingClientRect().width)
    if (!w) return
    const [min, max] = bounds()
    handle.setAttribute('aria-valuemin', String(min))
    handle.setAttribute('aria-valuemax', String(max))
    handle.setAttribute('aria-valuenow', String(w))
    handle.setAttribute('aria-valuetext', `${w} pixels wide`)
  })
  const set = (w) => {
    const [min, max] = bounds()
    apply(Math.round(Math.min(Math.max(w, min), max)))
    sync()
  }
  handle.addEventListener('pointerdown', (e) => {
    drag = true
    handle.classList.add('drag')
    handle.setPointerCapture(e.pointerId)
  })
  handle.addEventListener('pointermove', (e) => { if (drag) set(widthAt(e.clientX)) })
  const stop = () => { drag = false; handle.classList.remove('drag') }
  handle.addEventListener('pointerup', stop)
  handle.addEventListener('pointercancel', stop)
  handle.addEventListener('keydown', (e) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
    e.preventDefault()
    set(pane.getBoundingClientRect().width + (e.key === 'ArrowRight' ? 24 : -24))
  })
  handle.addEventListener('dblclick', () => { reset(); sync() })
  sync()
  return { sync }
}