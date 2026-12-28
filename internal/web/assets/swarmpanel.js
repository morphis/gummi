// swarmpanel.js — the Swarm beside the thread: Overview, Milestones, Board,
// Members, Artifacts and Graph, one surface on a session that coordinates a
// swarm or sits on one (DESIGN §3x, DESIGN-teamwork-p1.md §3.6).

import { h, clear, storage, ago } from './dom.js?v=__ASSET_V__'
import { get, post, sessionPath } from './api.js?v=__ASSET_V__'
import { markdown } from './markdown.js?v=__ASSET_V__'

let styles = false
function ensureStyles () {
  if (styles) return
  styles = true
  document.head.append(h('link', { rel: 'stylesheet', href: '/assets/sw.css?v=__ASSET_V__' }))
}

// what the pane is looking at, kept across renders: the sub-view, the
// graph's replay position and mode, the board's search and follow — reset
// when the pane turns to a different swarm
const look = {
  view: 'overview',
  at: null,
  mode: 'mentions',
  search: '',
  follow: true,
  retired: false,
  playing: null,
  jumpPost: null,
  confirmRetire: null,
  holdOpen: null,
  holdNote: '',
  actionErr: '',
  busyAction: '',
  artList: null,
  artFor: null,
  artName: '',
  artContent: '',
  artErr: '',
  artLoading: false
}
let lastSwarm = null

// the newest post the person has read, per swarm: the board's NEW divider
const readN = {}
const readKey = (id) => `swarm-read-${id}`

export const swarmTab = {
  name: 'swarm',
  label: 'Swarm',
  key: 'g w',
  hidden: (session) => !session?.swarm && !session?.teamwork,
  fetch: (id) => get(sessionPath(id, 'swarm')),
  empty: () => false,
  render
}

function render (pane, e, tctx) {
  ensureStyles()
  clear(pane)
  const d = e.data
  if (!d) return
  if (lastSwarm !== d.id) {
    clearInterval(look.playing)
    look.playing = null
    look.view = 'overview'
    look.at = null
    look.search = ''
    look.retired = false
    look.mode = 'mentions'
    look.jumpPost = null
    look.confirmRetire = null
    look.holdOpen = null
    look.holdNote = ''
    look.actionErr = ''
    look.busyAction = ''
    look.artList = null
    look.artFor = null
    look.artName = ''
    look.artContent = ''
    look.artErr = ''
    look.artLoading = false
    lastSwarm = d.id
  }
  const box = h('div', { class: 'sw-root' })
  box.style.display = 'flex'
  box.style.flexDirection = 'column'
  box.style.height = '100%'
  box.append(head(d, tctx))
  box.append(views[look.view]?.(d, tctx) || views.overview(d, tctx))
  pane.append(box)
  if (look.view === 'board') {
    const feed = pane.querySelector('.sw-feed')
    if (look.jumpPost !== null) {
      const target = pane.querySelector(`[data-testid="swarm-post-${look.jumpPost}"]`)
      if (target) {
        target.scrollIntoView({ block: 'center' })
      }
      look.jumpPost = null
    } else if (look.follow && feed) {
      feed.scrollTop = feed.scrollHeight
      readN[d.id] = d.lastN
      storage.set(readKey(d.id), d.lastN)
    }
  }
  if (look.playing && look.at !== null && look.at >= (d.posts || []).length) {
    clearInterval(look.playing)
    look.playing = null
  }
}

const membersOf = (d) => d.members || []
const onRoster = (m) => m.state !== 'retired'
const live = (d) => membersOf(d).some(m => onRoster(m) && m.state === 'active')

const ROLE_ORDER = ['sentinel', 'orchestrator', 'success-auditor', 'coordinator']
const LEAD_NAMES = new Set(ROLE_ORDER)
const ROLE_INFO = {
  coordinator: {
    badge: 'Coordinator',
    desc: 'Holds the gate: split the task, posts briefs, wakes the verifier and the monitor, reports to you. Members share its budget.',
    hiveLabel: 'coord'
  },
  sentinel: {
    badge: 'Sentinel',
    desc: 'Your point of contact: scopes the project, tracks milestones, approves gates with you, and steers the Project Orchestrator.',
    hiveLabel: 'sentinel'
  },
  orchestrator: {
    badge: 'Orchestrator',
    desc: 'Staffs and runs the team on the shared board, dispatches workers, and reports milestones to Sentinel.',
    hiveLabel: 'orch'
  },
  'success-auditor': {
    badge: 'Auditor',
    desc: 'Independently checks deliverables against the project criteria and reports findings on the board.',
    hiveLabel: 'auditor'
  }
}
const isLeadName = (name) => LEAD_NAMES.has(name)

async function runSwarmAction (key, fn, tctx) {
  look.busyAction = key
  look.actionErr = ''
  tctx.rerender()
  try {
    await fn()
    look.confirmRetire = null
    look.holdOpen = null
    look.holdNote = ''
    look.busyAction = ''
    tctx.swap(null)
  } catch (err) {
    look.busyAction = ''
    look.actionErr = err?.message || String(err)
    tctx.rerender()
  }
}

function jumpToBoardPost (n, tctx) {
  look.view = 'board'
  look.search = ''
  look.follow = false
  look.jumpPost = n
  tctx.rerender()
}

function evidenceChip (ev, tctx) {
  const s = String(ev || '').trim()
  const bm = /^board:#?(\d+)$/i.exec(s)
  if (bm) {
    const n = Number(bm[1])
    return h('button', {
      class: 'sw-chip',
      type: 'button',
      title: `Jump to board post #${n}`,
      testid: `swarm-evidence-board-${n}`,
      onclick: () => jumpToBoardPost(n, tctx)
    }, `board:#${n}`)
  }
  const am = /^artifact:(.+)$/i.exec(s)
  if (am) {
    const name = am[1].trim()
    return h('button', {
      class: 'sw-chip',
      type: 'button',
      title: `Open artifact ${name}`,
      onclick: () => {
        look.view = 'artifacts'
        openArtifact(name, tctx)
      }
    }, s)
  }
  return h('span', { class: 'sw-chip' }, s)
}

// milestones is the teamwork's ledger, when the roster serves one: one
// card per milestone in plan order — what it delivers, the gate the person
// reviews, P1 metadata (track, depends_on, assignees, evidence), and
// Approve / Hold actions on gated milestones.
function milestones (d, tctx) {
  const tw = d.teamwork
  if (!tw) return null
  const stateWord = { pending: 'pending', active: 'active', gated: 'gated — awaiting approval', done: 'done' }
  const gateMode = tw.gateMode || tw.gate_mode || 'autonomous'
  const wrap = h('div', { class: 'sw-cards', testid: 'swarm-milestones' },
    h('div', { class: 'sw-grouplab' },
      `Phase ${tw.phase}`,
      tw.integrity ? h('span', null, ` · integrity ${tw.integrity}`) : null,
      h('span', { class: ['sw-badge', gateMode === 'human' ? 'human' : 'auto'] }, gateMode)))
  if (look.actionErr) {
    wrap.append(h('div', { class: 'sw-err', role: 'alert' }, look.actionErr))
  }
  for (const m of tw.milestones || []) {
    const deps = m.dependsOn || m.depends_on || []
    const assignees = m.assignees || []
    const evidence = m.evidence || []
    const isGated = m.state === 'gated'
    const holdKey = `hold-${m.n}`
    const approveKey = `approve-${m.n}`
    wrap.append(h('div', { class: 'sw-card', testid: `swarm-milestone-${m.n}` },
      h('div', { class: 'sw-card-top' },
        h('span', { class: ['sw-dot', m.state === 'active' && 'run', isGated && 'needs'] }),
        h('b', null, `${m.n}. ${m.title}`),
        m.track ? h('span', { class: 'sw-badge track' }, m.track) : null,
        h('span', { class: ['sw-state', m.state === 'active' && 'run'] }, stateWord[m.state] || m.state)),
      (deps.length || assignees.length)
        ? h('div', { class: 'sw-chips' },
            deps.length ? h('span', { class: 'sw-chip' }, `depends: ${deps.map(x => '#' + x).join(', ')}`) : null,
            ...assignees.map(a => h('span', { class: 'sw-chip' }, a.startsWith('@') ? a : '@' + a)))
        : null,
      m.gate ? h('div', { class: 'sw-own' }, 'Gate: ', h('b', null, m.gate)) : null,
      evidence.length
        ? h('div', { class: 'sw-chips' },
            h('span', { class: 'sw-n' }, 'Evidence:'),
            ...evidence.map(ev => evidenceChip(ev, tctx)))
        : null,
      m.notes ? h('div', { class: 'sw-last' }, m.notes) : null,
      isGated
        ? h('div', { class: 'sw-actions' },
            h('button', {
              class: 'btn primary',
              type: 'button',
              testid: `swarm-milestone-approve-${m.n}`,
              disabled: look.busyAction === approveKey,
              onclick: () => runSwarmAction(approveKey, () => post(sessionPath(tctx.id, `teamwork/milestones/${encodeURIComponent(String(m.n))}/approve`)), tctx)
            }, look.busyAction === approveKey ? 'Approving…' : 'Approve'),
            h('button', {
              class: 'btn danger',
              type: 'button',
              testid: `swarm-milestone-hold-${m.n}`,
              onclick: () => {
                look.holdOpen = look.holdOpen === m.n ? null : m.n
                look.holdNote = ''
                tctx.rerender()
              }
            }, look.holdOpen === m.n ? 'Cancel hold' : 'Hold'))
        : null,
      isGated && look.holdOpen === m.n
        ? h('div', { class: 'sw-hold-form' },
            h('input', {
              type: 'text',
              placeholder: 'Reason / requested changes (optional)',
              value: look.holdNote,
              testid: `swarm-milestone-hold-note-${m.n}`,
              oninput: (ev) => { look.holdNote = ev.target.value }
            }),
            h('button', {
              class: 'btn danger',
              type: 'button',
              testid: `swarm-milestone-hold-submit-${m.n}`,
              disabled: look.busyAction === holdKey,
              onclick: () => runSwarmAction(holdKey, () => post(sessionPath(tctx.id, `teamwork/milestones/${encodeURIComponent(String(m.n))}/hold`), { note: look.holdNote }), tctx)
            }, look.busyAction === holdKey ? 'Holding…' : 'Send hold'))
        : null))
  }
  if (!(tw.milestones || []).length) {
    wrap.append(h('div', { class: 'sw-hint' }, 'The ledger is empty: no plan is set yet.'))
  }
  wrap.append(h('div', { class: 'sw-hint' }, gateMode === 'human'
    ? 'Human gate mode: approve or hold gated milestones here or in the thread.'
    : 'Autonomous mode: milestones advance automatically after verification passes.'))
  return wrap
}

function head (d, tctx) {
  const tabs = d.teamwork
    ? ['overview', 'milestones', 'board', 'members', 'artifacts', 'graph']
    : ['overview', 'board', 'members', 'graph']
  return h('div', { class: 'sw-head' },
    h('span', { class: 'sw-name' }, d.teamwork?.project || d.name || 'swarm'),
    live(d) ? h('span', { class: 'sw-live' }, h('i'), 'Live') : null,
    seg(tabs, look.view, (v) => { look.view = v; look.actionErr = ''; tctx.rerender() }))
}

function seg (names, on, pick) {
  const words = { overview: 'Overview', milestones: 'Milestones', board: 'Board', members: 'Members', artifacts: 'Artifacts', graph: 'Graph', mentions: 'Mentions', hive: 'Hive' }
  return h('div', { class: 'sw-seg', role: 'tablist' },
    names.map(n => h('button', { class: n === on && 'on', type: 'button', onclick: () => pick(n) }, words[n] || n)))
}

// ---- overview ----

function overview (d, tctx) {
  const roster = membersOf(d).filter(onRoster)
  const counts = { active: 0, waiting: 0, paused: 0 }
  for (const m of roster) if (counts[m.state] !== undefined) counts[m.state]++
  const copies = roster.filter(m => m.copy).length
  const waiting = roster.find(m => m.state === 'waiting' && !isLeadName(m.name) && m.lastN === 0)
  const tw = d.teamwork
  const gateMode = tw ? (tw.gateMode || tw.gate_mode || 'autonomous') : ''
  const gen = tw ? (tw.generation || 1) : 0
  const tiles = [
    h('div', { class: 'tile' }, h('b', null, counts.active ? `${counts.active} active` : 'quiet'), h('span', null, `${counts.waiting} waiting · ${counts.paused} paused`)),
    h('div', { class: 'tile' }, h('b', null, `${d.lastN} posts`), h('span', null, 'on the board')),
    h('div', { class: 'tile' }, h('b', null, copies ? `${copies} ${copies === 1 ? 'copy' : 'copies'}` : 'one workspace'), h('span', null, copies ? 'of the workspace, for the builders' : 'everyone shares the tree'))
  ]
  if (tw) {
    tiles.push(h('div', { class: 'tile' }, h('b', null, `phase ${tw.phase}`), h('span', null, `${(tw.milestones || []).length} milestones · integrity ${tw.integrity || 'development'}`)))
  }
  const badges = tw
    ? h('div', { class: 'sw-badges', testid: 'swarm-teamwork-badges' },
        h('span', { class: ['sw-badge', gateMode === 'human' ? 'human' : 'auto'], testid: 'swarm-gate-mode' }, gateMode),
        h('span', { class: 'sw-badge', testid: 'swarm-generation' }, `gen ${gen}`),
        tw.dir ? h('span', { class: 'sw-chip', title: tw.dir }, tw.dir) : null)
    : null
  const actions = tw?.dir && tctx.setTab
    ? h('div', { class: 'sw-ovactions' },
        h('button', {
          class: 'btn',
          type: 'button',
          testid: 'swarm-open-terminal',
          title: `Open terminal in ${tw.dir}`,
          onclick: () => tctx.setTab('terminal')
        }, 'Open Terminal'))
    : null
  return h('div', { class: 'sw-view' },
    h('div', { class: 'sw-ovwrap' },
      h('div', { class: 'sw-ovtiles' }, tiles),
      badges,
      actions,
      h('p', { class: 'sw-ovnote' },
        d.name ? h('span', null, `The swarm's roster is `, h('b', null, roster.filter(m => !isLeadName(m.name)).map(m => '@' + m.name).join(', ') || 'being formed'), '. ') : null,
        waiting ? h('span', null, h('b', null, '@' + waiting.name), ' has not posted yet. ') : null,
        tw ? h('span', null, gateMode === 'human' ? 'A gate reached is your decision, in Milestones or the thread. ' : 'Milestones advance autonomously after verification. ') : null,
        tw ? 'Steer Sentinel in the thread; message the orchestrator or a member on its own page.' : 'Steer the coordinator in the thread; message a member on its own page.')))
}

// ---- board ----

function board (d, tctx) {
  const wrap = h('div', { class: 'sw-view' })
  const q = look.search.toLowerCase()
  const shown = (d.posts || []).filter(p => !q || p.text.toLowerCase().includes(q) || p.from.toLowerCase().includes(q))
  const seen = readN[d.id] ?? storage.get(readKey(d.id), 0)
  const feed = h('div', { class: 'sw-feed', testid: 'swarm-board' })
  let dividerDone = false
  for (const p of shown) {
    if (!dividerDone && seen && p.n > seen) {
      feed.append(h('div', { class: 'sw-new' }, 'New'))
      dividerDone = true
    }
    feed.append(renderPost(p, membersOf(d), look.jumpPost === p.n))
  }
  wrap.append(
    h('div', { class: 'sw-tools' },
      h('label', { class: 'search' },
        h('input', { placeholder: 'Search the board', value: look.search, oninput: (ev) => { look.search = ev.target.value; tctx.rerender() } })),
      h('span', { class: ['sw-follow', look.follow && 'on'], role: 'button', tabindex: '0', onclick: () => { look.follow = !look.follow; tctx.rerender() } }, h('i'), 'Follow')),
    feed)
  return wrap
}

function renderPost (p, members, highlighted) {
  const retired = !members.find(m => m.name === p.from && onRoster(m))
  const body = h('div', { class: 'sw-body' })
  // the words, with the @mentions drawn as chips over a plain copy
  for (const part of String(p.text).split(/(@[A-Za-z0-9-]+)/)) {
    if (/^@[A-Za-z0-9-]+$/.test(part)) body.append(h('span', { class: 'sw-ment' }, part))
    else body.append(document.createTextNode(part))
  }
  return h('div', { class: ['sw-post', highlighted && 'highlight'], testid: `swarm-post-${p.n}` },
    h('div', { class: 'sw-gut' },
      h('span', { class: ['sw-from', isLeadName(p.from) && 'coord', retired && 'retired'] }, p.from),
      h('span', { class: 'sw-n' }, `#${p.n}`),
      h('span', { class: 'sw-when' }, ago(p.at))),
    body)
}

// ---- members ----

function members (d, tctx) {
  const all = membersOf(d)
  const leads = ROLE_ORDER.map(name => all.find(m => m.name === name && onRoster(m))).filter(Boolean)
  const roster = all.filter(m => onRoster(m) && !isLeadName(m.name))
  const active = roster.filter(m => m.state === 'active')
  const standing = roster.filter(m => m.state === 'waiting' || m.state === 'paused')
  const retired = all.filter(m => !onRoster(m))
  const fmtCtx = (c) => {
    if (!c || !c.tokens) return ''
    if (c.limit > 0) return ` · ${Math.min(100, Math.round((c.tokens * 100) / c.limit))}% ctx`
    return ` · ${c.tokens >= 1000 ? `${(c.tokens / 1000).toFixed(0)}k` : c.tokens} ctx`
  }
  const card = (m) => {
    const info = ROLE_INFO[m.name]
    const desc = info
      ? `${info.desc}${m.model ? ` (${m.model})` : ''}`
      : `${m.model || 'the workspace default'}${m.copy ? ' · its own copy of the workspace' : ''}`
    const owns = m.owns || []
    const isRO = !!(m.readOnly ?? m.read_only)
    const canManage = !isLeadName(m.name) && onRoster(m)
    const stopKey = `stop-${m.name}`
    const retireKey = `retire-${m.name}`
    const acts = []
    if (m.state !== 'retired' && m.session && m.session !== tctx.id) {
      acts.push(h('button', { class: 'btn', type: 'button', onclick: () => tctx.select(m.session) }, 'Open its session'))
    }
    if (canManage && m.state === 'active') {
      acts.push(h('button', {
        class: 'btn',
        type: 'button',
        testid: `swarm-member-stop-${m.name}`,
        disabled: look.busyAction === stopKey,
        onclick: () => runSwarmAction(stopKey, () => post(sessionPath(tctx.id, `swarm/members/${encodeURIComponent(m.name)}/stop`)), tctx)
      }, look.busyAction === stopKey ? 'Stopping…' : 'Stop turn'))
    }
    if (canManage) {
      if (look.confirmRetire === m.name) {
        acts.push(h('span', { class: 'sw-confirm' },
          'Retire?',
          h('button', {
            class: 'btn danger',
            type: 'button',
            testid: `swarm-member-retire-confirm-${m.name}`,
            disabled: look.busyAction === retireKey,
            onclick: () => runSwarmAction(retireKey, () => post(sessionPath(tctx.id, `swarm/members/${encodeURIComponent(m.name)}/retire`)), tctx)
          }, look.busyAction === retireKey ? 'Retiring…' : 'Confirm'),
          h('button', {
            class: 'btn',
            type: 'button',
            onclick: () => { look.confirmRetire = null; tctx.rerender() }
          }, 'Cancel')))
      } else {
        acts.push(h('button', {
          class: 'btn danger',
          type: 'button',
          testid: `swarm-member-retire-${m.name}`,
          onclick: () => { look.confirmRetire = m.name; tctx.rerender() }
        }, 'Retire'))
      }
    }
    return h('div', { class: 'sw-card', testid: `swarm-member-${m.name}` },
      h('div', { class: 'sw-card-top' },
        h('span', { class: ['sw-dot', m.state === 'active' && 'run'] }),
        h('b', null, '@' + m.name),
        info ? h('span', { class: 'sw-from coord' }, info.badge) : null,
        isRO ? h('span', { class: 'sw-badge ro', testid: `swarm-member-ro-${m.name}` }, 'read-only') : null,
        h('span', { class: ['sw-state', m.state === 'active' && 'run'] }, m.state),
        h('span', { class: 'sw-mspend' }, (m.envelope ? `$${(m.spent / 100).toFixed(2)} of $${(m.envelope / 100).toFixed(2)}` : `$${(m.spent / 100).toFixed(2)} spent`) + fmtCtx(m.context))),
      h('div', { class: 'sw-own' }, desc),
      owns.length
        ? h('div', { class: 'sw-chips', testid: `swarm-member-owns-${m.name}` },
            ...owns.map(p => h('span', { class: 'sw-chip' }, p)))
        : null,
      h('div', { class: 'sw-last' }, m.lastN ? [h('span', { class: 'sw-n' }, `#${m.lastN}`), document.createTextNode(`“${m.lastWords}”`)] : 'never posted'),
      acts.length ? h('div', { class: 'sw-actions' }, acts) : null)
  }
  const wrap = h('div', { class: 'sw-cards', testid: 'swarm-members' })
  if (look.actionErr) {
    wrap.append(h('div', { class: 'sw-err', role: 'alert' }, look.actionErr))
  }
  for (const m of leads) wrap.append(card(m))
  if (active.length) {
    wrap.append(h('div', { class: 'sw-grouplab' }, 'Active ', h('span', null, String(active.length))))
    for (const m of active) wrap.append(card(m))
  }
  if (standing.length) {
    wrap.append(h('div', { class: 'sw-grouplab' }, 'Standing by ', h('span', null, String(standing.length))))
    for (const m of standing) wrap.append(card(m))
  }
  if (retired.length) {
    wrap.append(h('div', { class: 'sw-grouplab retired', onclick: () => { look.retired = !look.retired; tctx.rerender() } }, 'Retired ', h('span', null, String(retired.length)), h('i', null, look.retired ? '▾' : '▸')))
    if (look.retired) for (const m of retired) wrap.append(card(m))
  }
  wrap.append(h('div', { class: 'sw-hint' }, d.teamwork
    ? 'A removed member is gone for good — the orchestrator adds a new one instead of reviving it.'
    : 'A removed member is gone for good — the coordinator adds a new one instead of reviving it.'))
  return wrap
}

// ---- artifacts ----

function loadArtifactList (tctx) {
  if (look.artFor === tctx.id && (look.artList !== null || look.artLoading)) return
  look.artFor = tctx.id
  look.artLoading = true
  look.artErr = ''
  get(sessionPath(tctx.id, 'teamwork/artifacts')).then((res) => {
    const files = Array.isArray(res) ? res : (res?.files || res?.artifacts || [])
    look.artList = files
    look.artLoading = false
    if (!look.artName && files.length) {
      const first = typeof files[0] === 'string' ? files[0] : (files[0]?.name || '')
      if (first) openArtifact(first, tctx)
      else tctx.rerender()
    } else {
      tctx.rerender()
    }
  }).catch((err) => {
    look.artList = []
    look.artLoading = false
    look.artErr = err?.message || 'Could not load artifacts'
    tctx.rerender()
  })
}

function openArtifact (name, tctx) {
  look.artName = name
  look.artContent = ''
  look.artErr = ''
  look.artLoading = true
  tctx.rerender()
  const encoded = String(name).split('/').map(encodeURIComponent).join('/')
  get(sessionPath(tctx.id, `teamwork/artifacts/${encoded}`)).then((res) => {
    look.artContent = typeof res === 'string' ? res : (res?.content || '')
    look.artLoading = false
    tctx.rerender()
  }).catch((err) => {
    look.artErr = err?.message || 'Could not load artifact'
    look.artLoading = false
    tctx.rerender()
  })
}

function artifacts (d, tctx) {
  if (!d.teamwork) return null
  loadArtifactList(tctx)
  const wrap = h('div', { class: 'sw-art-wrap', testid: 'swarm-artifacts' })
  const list = look.artList || []
  if (list.length) {
    wrap.append(h('div', { class: 'sw-art-list' },
      list.map((entry) => {
        const name = typeof entry === 'string' ? entry : (entry?.name || '')
        return h('button', {
          class: ['sw-art-item', name === look.artName && 'on'],
          type: 'button',
          testid: `swarm-artifact-${name}`,
          onclick: () => openArtifact(name, tctx)
        }, name)
      })))
  }
  const body = h('div', { class: 'sw-art-body' })
  if (look.artLoading) {
    body.append(h('div', { class: 'sw-hint' }, 'Loading…'))
  } else if (look.artErr) {
    body.append(h('div', { class: 'sw-err', role: 'alert' }, look.artErr))
  } else if (look.artName) {
    body.append(markdown(look.artContent))
  } else {
    body.append(h('div', { class: 'sw-hint' }, 'No artifacts yet.'))
  }
  wrap.append(body)
  return wrap
}

// ---- graph ----

function graph (d, tctx) {
  const roster = membersOf(d).filter(onRoster)
  const total = (d.posts || []).length
  if (look.at !== null) look.at = Math.max(0, Math.min(look.at, total))
  const at = look.at === null ? total : look.at
  const upto = (d.posts || []).slice(0, at)
  const counts = new Map()
  for (const p of upto) {
    for (const to of p.mentions || []) {
      const k = `${p.from}>${to}`
      counts.set(k, (counts.get(k) || 0) + 1)
    }
  }
  const wrap = h('div', { class: 'sw-view' })
  const bar = h('div', { class: 'sw-replay' },
    seg(['mentions', 'hive'], look.mode, (m) => { look.mode = m; tctx.rerender() }),
    h('button', { class: 'icon', type: 'button', title: 'First post', onclick: () => { look.at = 0; tctx.rerender() } }, '⏮'),
    h('button', { class: 'icon', type: 'button', title: 'Back one post', onclick: () => { look.at = Math.max(0, at - 1); tctx.rerender() } }, '◀'),
    h('button', { class: 'icon', type: 'button', title: 'Play', onclick: () => togglePlay(tctx) }, look.playing ? '⏸' : '▶'),
    h('button', { class: 'icon', type: 'button', title: 'Latest post', onclick: () => { look.at = null; tctx.rerender() } }, '⏭'),
    h('span', { class: 'sw-n2' }, `post ${at} of ${(d.posts || []).length}`),
    h('span', { class: 'sw-scrub' }, h('i', { style: `width:${(d.posts || []).length ? Math.round(at * 100 / d.posts.length) : 0}%` })),
    h('span', { class: ['sw-follow', 'on'] }, h('i'), 'Live'))
  const nodes = d.teamwork
    ? [
        ...ROLE_ORDER.map(name => roster.find(m => m.name === name)).filter(Boolean),
        ...roster.filter(m => !isLeadName(m.name))
      ]
    : [roster.find(m => m.name === 'coordinator') || { name: 'coordinator' }, ...roster.filter(m => m.name !== 'coordinator')]
  wrap.append(bar, h('div', { class: 'sw-graph' }, look.mode === 'hive' ? hive(nodes) : mentions(nodes, counts, retiredNames(d), !!d.teamwork)))
  return wrap
}

function togglePlay (tctx) {
  if (look.playing) { clearInterval(look.playing); look.playing = null; tctx.rerender(); return }
  look.playing = setInterval(() => {
    if (look.at === null) { look.at = 0; tctx.rerender(); return }
    look.at++
    tctx.rerender()
  }, 900)
  tctx.rerender()
}

function retiredNames (d) {
  return new Set(membersOf(d).filter(m => !onRoster(m)).map(m => m.name))
}

function mentions (nodes, counts, retired, isTeamwork) {
  const W = 460, H = 300
  const pos = new Map()
  if (isTeamwork) {
    const hasSentinel = nodes.some(n => n.name === 'sentinel')
    const hasOrch = nodes.some(n => n.name === 'orchestrator')
    const hasAuditor = nodes.some(n => n.name === 'success-auditor')
    if (hasSentinel) pos.set('sentinel', [68, hasOrch ? 95 : 150])
    if (hasOrch) pos.set('orchestrator', [68, hasSentinel ? 205 : 150])
    if (hasAuditor) pos.set('success-auditor', [168, 255])
    const workers = nodes.filter(n => !isLeadName(n.name))
    workers.forEach((m, i) => {
      const col = i % 2
      const row = Math.floor(i / 2)
      pos.set(m.name, [265 + col * 125, 55 + row * 90])
    })
  } else {
    pos.set('coordinator', [70, 150])
    const others = nodes.filter(n => n.name !== 'coordinator')
    others.forEach((m, i) => {
      const col = i % 3
      const row = Math.floor(i / 3)
      pos.set(m.name, [255 + col * 130, 55 + row * 90])
    })
  }
  const svgNS = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(svgNS, 'svg')
  svg.setAttribute('viewBox', `0 0 ${W} ${H}`)
  const edge = (from, to, n) => {
    const [x1, y1] = pos.get(from)
    const [x2, y2] = pos.get(to)
    const mx = (x1 + x2) / 2, my = (y1 + y2) / 2
    const dx = x2 - x1, dy = y2 - y1
    const len = Math.hypot(dx, dy) || 1
    const bow = Math.min(24, len / 4)
    const cx = mx - (dy / len) * bow, cy = my + (dx / len) * bow
    const p = document.createElementNS(svgNS, 'path')
    p.setAttribute('d', `M${x1} ${y1} Q${cx} ${cy} ${x2} ${y2}`)
    p.setAttribute('fill', 'none')
    p.setAttribute('stroke', 'var(--fg3)')
    p.setAttribute('stroke-width', String(1.5 + Math.min(n, 4) * 0.8))
    p.setAttribute('marker-end', 'url(#swarw)')
    svg.append(p)
    const t = document.createElementNS(svgNS, 'text')
    t.setAttribute('x', String(cx))
    t.setAttribute('y', String(cy - 4))
    t.setAttribute('font-size', '9.5')
    t.setAttribute('fill', 'var(--fg3)')
    t.setAttribute('text-anchor', 'middle')
    t.setAttribute('font-family', 'var(--mono)')
    t.textContent = String(n)
    svg.append(t)
  }
  for (const [k, n] of counts) {
    const [from, to] = k.split('>')
    if (pos.has(from) && pos.has(to)) edge(from, to, n)
  }
  for (const n of nodes) {
    if (!pos.has(n.name)) continue
    const [x, y] = pos.get(n.name)
    const lead = isLeadName(n.name)
    const c = document.createElementNS(svgNS, 'circle')
    c.setAttribute('cx', String(x))
    c.setAttribute('cy', String(y))
    c.setAttribute('r', '13')
    c.setAttribute('fill', lead ? 'var(--accent-soft)' : 'var(--panel)')
    c.setAttribute('stroke', lead ? 'var(--accent)' : n.state === 'active' ? 'var(--q-run)' : 'var(--fg3)')
    c.setAttribute('stroke-width', n.state === 'retired' ? '1.5' : n.state === 'active' ? '2' : '1.5')
    if (retired.has(n.name)) { c.setAttribute('stroke-dasharray', '4 3'); c.setAttribute('fill', 'var(--sunk)') }
    svg.append(c)
    const t = document.createElementNS(svgNS, 'text')
    t.setAttribute('x', String(x))
    t.setAttribute('y', String(y + 28))
    t.setAttribute('font-size', '11')
    t.setAttribute('font-weight', '600')
    t.setAttribute('text-anchor', 'middle')
    t.setAttribute('fill', retired.has(n.name) ? 'var(--fg4)' : 'var(--fg2)')
    if (retired.has(n.name)) t.setAttribute('text-decoration', 'line-through')
    t.textContent = lead ? n.name : '@' + n.name
    svg.append(t)
  }
  const defs = document.createElementNS(svgNS, 'defs')
  defs.innerHTML = '<marker id="swarw" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0 8 4 0 8z" fill="var(--fg3)"/></marker>'
  svg.prepend(defs)
  return svg
}

// hive is the replay's second face: the roster as hex cells, colored by
// state, watching the same scrubber.
function hive (nodes) {
  const W = 460, H = 300
  const svgNS = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(svgNS, 'svg')
  svg.setAttribute('viewBox', `0 0 ${W} ${H}`)
  const R = 34
  nodes.forEach((n, i) => {
    const col = i % 4
    const row = Math.floor(i / 4)
    const x = 90 + col * 95 + (row % 2 ? 47 : 0)
    const y = 70 + row * 78
    const pts = [0, 1, 2, 3, 4, 5].map(k => {
      const a = Math.PI / 3 * k + Math.PI / 6
      return `${(x + R * Math.cos(a)).toFixed(1)},${(y + R * Math.sin(a)).toFixed(1)}`
    }).join(' ')
    const poly = document.createElementNS(svgNS, 'polygon')
    poly.setAttribute('points', pts)
    poly.setAttribute('fill', n.state === 'active' ? 'var(--accent-soft)' : 'var(--panel)')
    poly.setAttribute('stroke', n.state === 'active' ? 'var(--accent)' : n.state === 'waiting' ? 'var(--line2)' : 'var(--fg4)')
    poly.setAttribute('stroke-width', '2')
    svg.append(poly)
    const t = document.createElementNS(svgNS, 'text')
    t.setAttribute('x', String(x))
    t.setAttribute('y', String(y + 4))
    t.setAttribute('font-size', '10.5')
    t.setAttribute('font-weight', '600')
    t.setAttribute('text-anchor', 'middle')
    t.setAttribute('fill', 'var(--fg2)')
    t.setAttribute('font-family', 'var(--mono)')
    t.textContent = ROLE_INFO[n.name]?.hiveLabel || n.name
    svg.append(t)
  })
  return svg
}

const views = { overview, board, members, graph, milestones, artifacts }
