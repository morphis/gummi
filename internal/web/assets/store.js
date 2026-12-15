// store.js — the page's state in one object, and who wants to hear when a
// part of it changes. set() merges a patch and notifies the subscribers of
// each key it touched, once per key, after the whole patch is applied.
// There is no derived state here: the server's projections are stored as
// they arrive, and modules render from them.

import { storage, nameRows } from './dom.js?v=__ASSET_V__'

export const state = {
  identity: null, // webapi.Identity
  workspace: null, // webapi.Workspace
  sel: null, // selected session id
  tab: 'terminal', // the tab that shows, or waits, beside the thread
  session: null, // webapi.Session of sel
  sessionErr: null,
  thread: null, // { items: Item[], lastSeq, unavailable?, err? }
  live: null, // webapi.Live or null
  conn: 'connecting', // connecting | live | reconnecting
  viewers: [],
  hi: 0, // highlighted decision option
  picked: [], // option ids picked on a multi-pick question
  decNote: null, // { text, tone, testid }: what happened to the last answer
  decConfirm: null, // { question, yes, go }: a confirmation an answer's flow asked for
  showNext: null, // id of the next session needing you, after an answer
  railManual: storage.get('railManual', null), // null: follow the width
  page: null, // 'spend' | 'channel' | 'view:...'
  channel: null, // active channel slug or '__new__'
  channelData: null, // webapi.ChannelDetail
  channelSide: null, // null | 'thread' | 'threads' | 'info'
  channelThread: null, // active thread sessionId in channel
  channelThreadData: null, // { session, thread, live }
  rightHidden: storage.get('rightHidden', true), // the surface beside the thread starts closed
  view: 'sessions', // phone view: sessions | thread | panel — the sessions are the root screen
  mdecOpen: false,
  decAll: false, // a phone's pinned decision shows every answer, not its first alone
  filter: '',
  kinds: [], // the rail's kind filter: session id prefixes, none meaning all
  statuses: [], // and its status filter: the rail's groups, none meaning all
  railShow: storage.get('railShow', ['spend']), // what a row's second line adds
  doneAll: false,
  draft: '' // composer text, so decision code can read it
}

const subs = new Map()

export function on (keys, fn) {
  for (const k of [].concat(keys)) {
    if (!subs.has(k)) subs.set(k, new Set())
    subs.get(k).add(fn)
  }
  return () => { for (const k of [].concat(keys)) subs.get(k)?.delete(fn) }
}

export function set (patch) {
  const fired = new Set()
  Object.assign(state, patch)
  for (const k of Object.keys(patch)) {
    for (const fn of subs.get(k) || []) {
      if (fired.has(fn)) continue
      fired.add(fn)
      try { fn(state) } catch (err) { console.error(err) }
    }
  }
}

// emit re-notifies a key's subscribers without changing it (a nested
// value changed in place).
export function emit (key) { set({ [key]: state[key] }) }

// rows is the workspace's rows, or none yet.
export function rows () { return state.workspace?.rows || [] }
export function row (id) { return rows().find(r => r.id === id) || null }
nameRows(row)

// shownTab is the document on screen beside (on a phone, instead of) the
// thread, or null when none is: what the address names.
export function shownTab () {
  const narrow = matchMedia('(max-width:760px)').matches
  return (narrow ? state.view === 'panel' : !state.rightHidden) ? state.tab : null
}
