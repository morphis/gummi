// todopanel.js — the agent's todo / plan list above the composer: "Todo 3/7",
// folded to its title by a tap. The server decides when there is a list worth
// showing (the live block's `todos`: not all done, or the session busy).
import { $, h, clear } from './dom.js?v=__ASSET_V__'
import { on, state } from './store.js?v=__ASSET_V__'

let collapsed = false
let drawn = ''

const MARK = { done: '✓', active: '▸', pending: '○' }

function render () {
  const box = $('#todo-panel')
  if (!box) return
  const t = state.live?.freeform?.todos
  if (!t?.items?.length) { drawn = ''; clear(box); return }
  const sig = `${collapsed}|${JSON.stringify(t)}`
  if (sig === drawn) return
  drawn = sig
  clear(box)
  const toggle = h('button', {
    class: 'todo-head', type: 'button', testid: 'todo-toggle',
    'aria-expanded': String(!collapsed), 'aria-controls': 'todo-list',
    onclick: () => { collapsed = !collapsed; render() }
  },
  h('b', { testid: 'todo-title' }, `Todo ${t.done}/${t.total}`),
  h('span', { class: 'todo-hint' }, collapsed ? 'show' : 'hide'))
  const parts = [toggle]
  if (!collapsed) {
    parts.push(h('ul', { class: 'todo-list', id: 'todo-list', testid: 'todo-list' }, t.items.map(it =>
      h('li', { class: ['todo-item', `todo-${it.status}`], testid: 'todo-item', 'data-status': it.status },
        h('span', { class: 'todo-mark', 'aria-hidden': 'true' }, MARK[it.status] || MARK.pending),
        h('span', { class: 'todo-text' }, it.status === 'active' && it.active ? it.active : it.text)))))
  }
  box.append(h('div', { class: 'todo-panel', testid: 'todo-panel' }, ...parts))
}

export function initTodoPanel () {
  on(['live', 'sel'], render)
  render()
}
