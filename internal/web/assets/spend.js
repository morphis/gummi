// spend.js — the Spend page: what the agents in the workspace cost over a
// range, by day, model and session. It reads GET /api/fleet (the TUI stats
// tab's fold) for the range, the stretch before it, today and the days the
// chart draws; the figures are the server's, summed no further than the
// page's tiles need.

import { $, h, clear, icon, cr, money, modelName, nearBudget, isMobile, sessionName } from './dom.js?v=__ASSET_V__'
import { get, sessionPath } from './api.js?v=__ASSET_V__'
import { on, set, state, row } from './store.js?v=__ASSET_V__'
import { runAction } from './actions.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'

const RANGES = [
  ['today', 'Today', 'Today', 'Today', null, 1],
  ['week', '7 days', 'Week', 'This week', 'last week', 7],
  ['month', '30 days', 'Month', 'These 30 days', 'the 30 days before', 30],
  ['all', 'All time', 'All', 'All time', null, 0]
]
const SHOWN = 6
let range = 'week'
let data = null
let err = null
let all = false
let seq = 0
let ctx = {}

let spendDone = null
function syncLayer () {
  const up = isMobile() && state.page === 'spend'
  if (up && !spendDone) {
    spendDone = pushLayer(() => { spendDone = null; if (state.page === 'spend') set({ page: null }) })
  } else if (!up && spendDone) {
    const d = spendDone
    spendDone = null
    d()
  }
}

export function initSpend (c) {
  ctx = c
  on(['page'], () => {
    $('#app').classList.toggle('on-spend', state.page === 'spend')
    $('#spend').hidden = state.page !== 'spend'
    syncLayer()
    if (state.page === 'spend') {
      if (location.hash !== '#spend') try { history.replaceState(history.state, '', '#spend') } catch {}
      render()
      load()
    } else if (location.hash === '#spend') {
      const next = state.sel && (!isMobile() || state.view !== 'sessions') ? `#${state.sel}` : location.pathname + location.search
      try { history.replaceState(history.state, '', next) } catch {}
    }
  })
  let t = 0
  on(['workspace'], () => { if (state.page === 'spend' && !t) t = setTimeout(() => { t = 0; load() }, 1500) })
  window.addEventListener('resize', () => { syncLayer(); if (state.page === 'spend') render() })
}

export function openSpend ({ keepView = false } = {}) {
  set({ page: 'spend', sessionDraft: null, ...(keepView && state.sel ? {} : { view: 'sessions' }) })
}

const midnight = (back = 0) => { const d = new Date(); d.setHours(0, 0, 0, 0); d.setDate(d.getDate() - back); return d }
const window_ = (from, to) => get(`/api/fleet?from=${from ? encodeURIComponent(from.toISOString()) : 'all'}${to ? `&to=${encodeURIComponent(to.toISOString())}` : ''}`)

async function load () {
  const mine = ++seq
  const [, , , , before, days] = RANGES.find(r => r[0] === range)
  const from = days ? midnight(days - 1) : null
  try {
    const [cur, prev, today, chart] = await Promise.all([
      window_(from),
      before ? window_(midnight(2 * days - 1), from) : null,
      window_(midnight(0)),
      range === 'today' ? window_(midnight(6)) : null
    ])
    if (mine !== seq) return
    data = { cur, prev, today, chart: chart || cur }
    err = null
  } catch (e) {
    if (mine !== seq) return
    err = e
  }
  render()
}

function pick (r) { range = r; data = null; all = false; render(); load() }

const spent = (f) => (f?.lanes || []).filter(l => l.credits > 0).sort((a, b) => b.credits - a.credits)
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`
const median = (v) => { if (!v.length) return 0; const s = [...v].sort((a, b) => a - b); const m = s.length >> 1; return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2 }
const day = (s) => new Date(`${s}T12:00:00`)
const weekday = (s) => day(s).toLocaleDateString('en-US', { weekday: 'short' })

function change (cur, prev) {
  if (!prev) return null
  const d = cur.credits - prev.credits
  const before = RANGES.find(r => r[0] === range)[4]
  if (Math.abs(d) < 0.5) return `level with ${before}`
  return `${d > 0 ? '▲' : '▼'} ${cr(Math.abs(d))} on ${before}`
}

function render () {
  const box = $('#spend')
  const top = box.scrollTop
  clear(box)
  const phone = isMobile()
  const rng = h('div', { class: 'rng', role: 'group', 'aria-label': 'Range' }, RANGES.map(([k, label, short]) => h('button', {
    type: 'button', class: k === range && 'on', 'aria-pressed': String(k === range), testid: `spend-range-${k}`, onclick: () => pick(k)
  }, phone ? short : label)))
  const repo = state.workspace?.repo || 'this workspace'
  const sv = h('div', { class: 'sv' },
    h('div', { class: 'svh' },
      h('div', null, h('h1', null, 'Spend'), phone ? null : h('div', { class: 'sub' }, `Everything the agents in ${repo} cost, by day, model and session.`)),
      rng))
  box.append(sv)
  if (err) sv.append(h('div', { class: 'empty err', testid: 'spend-error' }, h('b', null, 'Spend did not load'), err.message))
  else if (!data) sv.append(h('div', { class: 'empty', testid: 'spend-loading' }, h('span', { class: 'spinner' })))
  else sv.append(...(phone ? phoneBody() : deskBody()))
  box.scrollTop = top
}

function bars (list, cls) {
  const days = list.slice(-30)
  const max = Math.max(1, ...days.map(d => d.credits))
  const today = new Date().toLocaleDateString('sv-SE')
  const dense = days.length > 10
  return [
    h('div', { class: ['days', cls, dense && 'dense'], testid: 'spend-days', style: { '--n': String(Math.max(1, days.length)) } }, days.map(d => h('div', {
      class: ['b', d.date === today && 'today', d.credits === max && 'peak'], title: `${weekday(d.date)}: ${cr(d.credits)}`
    }, dense || cls ? null : h('span', null, d.credits ? cr(d.credits) : ''), h('i', { style: { '--pct': `${d.credits ? Math.max(2, d.credits / max * 82) : 0}%` } })))),
    h('div', { class: ['dl', cls, dense && 'dense'], style: { '--n': String(Math.max(1, days.length)) } }, days.map((d, i) => h('span', { class: d.date === today && 't' },
      d.date === today ? 'Today' : dense ? ((days.length - 1 - i) % 7 === 0 ? String(day(d.date).getDate()) : '') : cls ? weekday(d.date)[0] : weekday(d.date))))
  ]
}

function hero () {
  const { cur, prev } = data
  const n = spent(cur).length
  return { label: RANGES.find(r => r[0] === range)[3], value: cr(cur.credits), detail: [change(cur, prev), plural(n, 'session')].filter(Boolean).join(' · ') }
}

const stateOf = (l) => {
  const r = row(l.id)
  if (r?.schedule) return ['', `Schedule · ${plural(l.blocks.length, 'run')}`, 'schedule']
  if (r?.status === 'needs') return ['needs', 'Needs you']
  if (r?.status === 'running') return ['run', 'Running']
  if (!r || r.status === 'done') return ['', 'Done']
  return ['', r.status === 'retired' ? 'Retired' : 'Open']
}

function raise (id) {
  return h('button', {
    class: 'lnk', type: 'button', testid: `spend-raise-${id}`,
    onclick: async (e) => {
      e.stopPropagation()
      const c = await get(sessionPath(id))
      const a = c.actions?.find(x => x.id === 'envelope')
      if (a) runAction(c, a)
      else ctx.select(id)
    }
  }, 'Raise')
}

const near = (l) => { const r = row(l.id); return r && r.status !== 'done' && nearBudget(r.spend, r.envelope) ? r : null }

function budgetCell (l) {
  const r = row(l.id)
  if (r?.schedule) return h('div', { class: 'bm' }, h('span', null, `${cr(l.credits / Math.max(1, l.blocks.length))} a run`))
  if (r?.dispatchedBy) return h('div', { class: 'bm' }, h('span', null, 'shared'))
  if (!r?.envelope) return h('div', { class: 'bm' }, h('span', null, 'no cap'))
  const pct = Math.min(100, r.spend / r.envelope * 100)
  return h('div', { class: ['bm', near(l) && 'near'] }, h('span', { class: 'meter' }, h('i', { style: { '--pct': pct + '%' } })), h('span', null, `of ${money(r.envelope)}`))
}

const open = (id) => { if (row(id)) ctx.select(id) }

function deskBody () {
  const { cur, today, chart } = data
  const lanes = spent(cur)
  const h0 = hero()
  const running = (state.workspace?.rows || []).filter(r => r.status === 'running')
  const each = lanes.map(l => l.credits)
  const kpi = (tid, label, value, detail, cls) => h('div', { class: ['kpi', cls], testid: `spend-kpi-${tid}` }, h('div', { class: 'l' }, label), h('div', { class: 'v' }, value), h('div', { class: 'd' }, detail))
  const kpis = h('div', { class: 'kpis' },
    kpi('period', h0.label, h0.value, h0.detail, 'hero'),
    kpi('today', 'Today', cr(today.credits), plural(spent(today).length, 'session')),
    kpi('running', 'Running now', cr(running.reduce((n, r) => n + r.spend, 0)), `${plural(running.length, 'session')}, so far`),
    kpi('each', 'Per session', cr(lanes.length ? cur.credits / lanes.length : 0), `median ${cr(median(each))}`))
  const days = chart.byDay || []
  const peak = days.slice(-30).reduce((p, d) => d.credits > (p?.credits || 0) ? d : p, null)
  const peakWords = peak ? `${peak.date === new Date().toLocaleDateString('sv-SE') ? 'Today is' : weekday(peak.date) + ' was'} the peak${peak.top ? `: ${peak.top}` : ''}` : 'nothing spent'
  const models = [...(cur.byModel || [])].sort((a, b) => b.credits - a.credits)
  const total = models.reduce((n, m) => n + m.credits, 0) || 1
  const lead = models[0]
  const led = lead ? lanes.filter(l => l.model === lead.name).length : 0
  const note = lead && led ? `${modelName(lead.name)} leads ${led} of ${plural(lanes.length, 'session')} and ${Math.round(lead.credits / total * 100)}% of the spend.` : ''
  const grid = h('div', { class: 'grid2' },
    h('div', { class: 'panel2', testid: 'spend-byday' }, h('h2', null, 'By day ', h('span', null, peakWords)), bars(days)),
    h('div', { class: 'panel2', testid: 'spend-bymodel' }, h('h2', null, 'By model ', h('span', null, `share of ${range === 'week' ? 'the week' : 'the range'}`)),
      models.map(m => h('div', { class: 'hb' }, h('span', { title: m.name }, modelName(m.name) || 'unnamed'), h('span', { class: 'trk' }, h('i', { style: { '--pct': (m.credits / total * 100) + '%' } })), h('b', null, cr(m.credits)))),
      note ? h('div', { class: 'mnote' }, note) : null))
  const shown = all ? lanes : lanes.slice(0, SHOWN)
  const rest = lanes.slice(shown.length)
  const table = h('div', { class: 'panel2', testid: 'spend-bysession' }, h('h2', null, 'By session ', h('span', null, 'most spent first')),
    h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, ['Session', 'State', 'Model', 'Budget', 'Spent', ''].map((t, i) => h('th', { class: i === 4 && 'num' }, t)))),
      h('tbody', null,
        shown.map(l => {
          const [cls, words] = stateOf(l)
          const n = near(l)
          return h('tr', { testid: `spend-row-${l.id}`, class: 'clickrow', onclick: (e) => { if (!e.target.closest('button,a,input')) open(l.id) } },
            h('td', null, h('button', { class: 't', type: 'button', title: sessionName(l.id), onclick: () => open(l.id) }, l.title), n ? h('span', { class: 'near-tag' }, `${Math.round(n.spend / n.envelope * 100)}% of budget`) : null),
            h('td', null, h('span', { class: ['st2', cls] }, h('i'), words)),
            h('td', { class: 'm' }, modelName(l.model) || '—'),
            h('td', null, budgetCell(l)),
            h('td', { class: 'num' }, h('b', null, cr(l.credits))),
            h('td', null, n ? raise(l.id) : null))
        }),
        rest.length ? h('tr', null, h('td', { class: 'm', colspan: '4' }, h('button', { type: 'button', class: 'more', testid: 'spend-more', onclick: () => { all = true; render() } }, `${rest.length} more ${rest.length === 1 ? 'session' : 'sessions'}`)), h('td', { class: 'num m' }, cr(rest.reduce((n, l) => n + l.credits, 0))), h('td')) : null,
        lanes.length ? null : h('tr', null, h('td', { class: 'm', colspan: '6' }, 'Nothing was spent in this range.')))))
  return [kpis, grid, table]
}

function phoneBody () {
  const { cur, chart } = data
  const lanes = spent(cur)
  const h0 = hero()
  const alerts = lanes.map(near).filter(Boolean)
  // a session with its own alert above is not listed twice
  const listed = lanes.filter(l => !alerts.slice(0, 2).some(r => r.id === l.id))
  const shown = all ? listed : listed.slice(0, SHOWN)
  return [
    h('div', { class: 'hero2', testid: 'spend-kpi-period' }, h('div', { class: 'd' }, h0.label), h('div', { class: 'v' }, h0.value), h('div', { class: 'd' }, h0.detail), bars(chart.byDay || [], 'mini')),
    ...alerts.slice(0, 2).map(r => h('div', { class: 'alert', testid: `spend-alert-${r.id}` }, h('i'),
      h('div', null, h('b', null, r.title), h('span', null, `${cr(r.spend)} of ${money(r.envelope)} · ${Math.round(r.spend / r.envelope * 100)}% of its budget`)), raise(r.id))),
    h('div', { class: 'sgrp' }, h('span', null, 'By session'), h('span', null, 'most first')),
    h('div', { class: 'srows', testid: 'spend-bysession' }, shown.map(l => {
      const [, words, kind] = stateOf(l)
      const m = modelName(l.model).split(' ')[0]
      return h('button', { class: 'srow', type: 'button', testid: `spend-row-${l.id}`, onclick: () => open(l.id) },
        h('span', { class: 't' }, l.title), h('b', null, cr(l.credits)), budgetCell(l),
        h('span', { class: 'm2' }, [m, kind ? plural(l.blocks.length, 'run') : words.toLowerCase()].filter(Boolean).join(' · ')))
    })),
    listed.length > shown.length ? h('button', { type: 'button', class: 'more-done', testid: 'spend-more', onclick: () => { all = true; render() } }, `${listed.length - shown.length} more sessions`) : null
  ].filter(Boolean)
}
