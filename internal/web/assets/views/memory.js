// views/memory.js — the workspace's global memory: what a person writes for
// every session here, drawn the way a session's memory documents were.

import { h, clear } from '../dom.js?v=__ASSET_V__'
import { registerView } from '../views.js?v=__ASSET_V__'
import { globalMemory } from '../memory.js?v=__ASSET_V__'
import { errorBox } from './kit.js?v=__ASSET_V__'

registerView('memory', {
  title: 'Global memory',
  render (body, ctx) {
    body.append(h('div', { class: 'empty' }, h('span', { class: 'spinner' })))
    ctx.api.get('/api/memory').then(
      m => { clear(body).append(globalMemory(m)) },
      err => { clear(body).append(errorBox(err)) })
  }
})
