// dom.js — how this page builds elements, and the few words and glyphs every
// module shares. Elements come from h(), never from HTML strings, so server
// text is always text. Styles are set through element.style.setProperty
// (allowed by the CSP) and never as a style="" attribute (refused by it).

const PROPS = new Set(['value', 'checked', 'disabled', 'hidden', 'open', 'selected', 'tabIndex', 'htmlFor', 'indeterminate'])

export function h (tag, props, ...kids) {
  const el = document.createElement(tag)
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (v == null || v === false) continue
      if (k === 'class') el.className = Array.isArray(v) ? v.filter(Boolean).join(' ') : v
      else if (k === 'style') setVars(el, v)
      else if (k === 'data') for (const [d, dv] of Object.entries(v)) { if (dv != null) el.dataset[d] = dv }
      else if (k === 'testid') el.dataset.testid = v
      else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v)
      else if (PROPS.has(k)) el[k] = v
      else el.setAttribute(k, v === true ? '' : String(v))
    }
  }
  append(el, kids)
  return el
}

export function append (el, kids) {
  for (const k of [kids].flat(Infinity)) {
    if (k == null || k === false || k === '') continue
    el.append(k instanceof Node ? k : document.createTextNode(String(k)))
  }
  return el
}

// setVars sets style properties (custom properties included) one by one.
export function setVars (el, vars) {
  for (const [p, val] of Object.entries(vars)) {
    if (val == null) el.style.removeProperty(p)
    else el.style.setProperty(p, String(val))
  }
}

// busy marks a button as waiting on what it just started: off, with a
// spinner, until the returned function is called. A button a redraw has
// replaced by then is simply gone.
export function busy (btn) {
  if (!btn || btn.disabled) return () => {}
  const spin = h('span', { class: 'spinner sm' })
  btn.disabled = true
  btn.setAttribute('aria-busy', 'true')
  btn.prepend(spin)
  return () => { spin.remove(); btn.removeAttribute('aria-busy'); btn.disabled = false }
}

export function clear (el) {
  while (el.firstChild) el.firstChild.remove()
  return el
}

export function $ (sel, root = document) { return root.querySelector(sel) }
export function $$ (sel, root = document) { return [...root.querySelectorAll(sel)] }

// ---- icons: fixed markup, never built from data ----
const ICONS = {
  chev: '<path d="m7 10 5 5 5-5"/>',
  right: '<path d="m9 6 6 6-6 6"/>',
  bars: '<path d="M5 20V10M12 20V4M19 20v-7"/>',
  list: '<path d="M4 6h16M4 12h16M4 18h10"/>',
  funnel: '<path d="M4 6h16M7 12h10M10 18h4"/>',
  clip: '<path d="m21 11-8.5 8.5a5 5 0 0 1-7-7L14 4a3.5 3.5 0 0 1 5 5l-8.5 8.5a2 2 0 0 1-3-3L15 7"/>',
  up: '<path d="M12 19V5M5 12l7-7 7 7"/>',
  stop: '<rect x="6" y="6" width="12" height="12" rx="2.5" fill="currentColor"/>',
  agent: '<path d="M12 3v3M12 18v3M3 12h3M18 12h3M6 6l2 2M16 16l2 2M6 18l2-2M16 8l2-2"/>',
  ask: '<circle cx="12" cy="12" r="9"/><path d="M9.5 9a2.5 2.5 0 1 1 3.5 2.3c-.6.3-1 .9-1 1.6M12 17h.01"/>',
  star: '<path d="M12 3l2.5 5 5.5.8-4 3.9.9 5.5L12 15.6 7.1 18.2 8 12.7 4 8.8 9.5 8z"/>',
  expand: '<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M9 4v16M13 10l2 2-2 2"/>',
  rail: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>',
  panel: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M14 4v16"/>',
  search: '<circle cx="11" cy="11" r="6"/><path d="M20 20l-4-4"/>',
  moon: '<path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>',
  fleet: '<path d="M4 19V9M10 19V5M16 19v-7M22 19H2"/>',
  more: '<circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  back: '<path d="M15 5l-7 7 7 7"/>',
  sessions: '<rect x="4" y="4" width="16" height="4" rx="1.5"/><rect x="4" y="10" width="16" height="4" rx="1.5"/><rect x="4" y="16" width="16" height="4" rx="1.5"/>',
  thread: '<path d="M4 5h16v11H9l-5 4z"/>',
  doc: '<path d="M7 4h7l4 4v12H7z"/><path d="M14 4v4h4"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
  doctor: '<path d="M12 21s-7-4.5-7-10a4 4 0 0 1 7-2.6A4 4 0 0 1 19 11c0 5.5-7 10-7 10z"/>',
  memory: '<path d="M5 5h14v14H5z"/><path d="M9 9h6M9 12h6M9 15h3"/>',
  skill: '<path d="M12 3l2.2 5.3L20 9l-4.4 3.8L17 19l-5-3-5 3 1.4-6.2L4 9l5.8-.7z"/>',
  terminal: '<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M7 10l3 2.5L7 15M13 15h4"/>',
  swarm: '<circle cx="7.5" cy="7.5" r="2.4"/><circle cx="16.5" cy="7.5" r="2.4"/><circle cx="7.5" cy="16.5" r="2.4"/><circle cx="16.5" cy="16.5" r="2.4"/><path d="M9.9 7.5h4.2M7.5 9.9v4.2M16.5 9.9v4.2M9.9 16.5h4.2"/>',
  filter: '<path d="M4 7h16M7 12h10M10 17h4"/>',
  settings: '<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  chevron: '<path d="M7 10l5 5 5-5"/>',
  bell: '<path d="M6 16V11a6 6 0 0 1 12 0v5l2 2H4z"/><path d="M10 21h4"/>',
  unpair: '<path d="M15 7h3a4 4 0 0 1 0 8h-3M9 17H6a4 4 0 0 1 0-8h3M4 4l16 16"/>',
  download: '<path d="M12 4v12M7 11l5 5 5-5M5 20h14"/>',
  mic: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3M8.5 21h7"/>',
  stop: '<rect x="6" y="6" width="12" height="12" rx="2"/>'
}

export function icon (name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('class', 'i')
  svg.setAttribute('aria-hidden', 'true')
  svg.innerHTML = ICONS[name] || ''
  return svg
}

// ---- shared words ----
// kindTag is a session's kind as a short key (FD, BG, RS, FF, GL): what the
// rail's kind filter and its test ids are keyed on. It is read from the
// session's kind, never from its id. A person reads typeName instead.
const KIND_TAGS = { feature: 'FD', bug: 'BG', research: 'RS', goal: 'GL', freeform: 'FF' }
export function kindTag (row) {
  return KIND_TAGS[row.kind] || (row.kind || '').slice(0, 2).toUpperCase()
}

// typeName is what kind of session a row is, in the server's word: Feature,
// Bug, Research, Goal, Session or Agent (domain.Feature.TypeName).
export function typeName (row) {
  return row?.type || ''
}

// ref is how the page names a session: its number alone ("#178"), the way
// domain.FeatureID.Ref says it. Anything that is not a session id (a stack's
// name, an empty value) reads as itself.
export function ref (id) {
  const m = /^(?:FD|BG|RS|GL|FF)-0*(\d+)$/.exec(id || '')
  return m ? `#${m[1]}` : (id || '')
}

// sessionName is how a sentence on the page names a session: its title in
// quotes, cut short, the way domain.Feature.Name says it. A person knows a
// session by what it is about; its number (ref) is for the session's own head and
// for a session the workspace holds no row for.
const NAME_WIDTH = 40
let rowOf = () => null
export function nameRows (fn) { rowOf = fn }
export function sessionName (id) {
  let t = (rowOf(id)?.title || '').trim().replace(/\s+/g, ' ')
  if (!t) return ref(id)
  const cs = [...t]
  if (cs.length > NAME_WIDTH) t = cs.slice(0, NAME_WIDTH - 1).join('').trimEnd() + '…'
  return `“${t}”`
}

// needsColor maps a needs-you entry to the colour token it is tinted with.
export function needsColor (needs) {
  switch (needs?.color) {
    case 'err': return 'var(--err)'
    case 'warn': return 'var(--warn)'
    default: return 'var(--accent)'
  }
}

export function needsWord (needs) {
  if (!needs) return ''
  // the server says the word; the kind is only a fallback for an older one
  if (needs.word) return needs.word
  switch (needs.kind) {
    case 'question': return 'question'
    case 'failure': return 'failed'
    case 'budget': return 'budget'
    default: return needs.kind
  }
}

export function decisionWord (d) {
  // the server says the word (an idle session may be working); the kind is
  // only a fallback
  if (d.word) return d.word
  switch (d.kind) {
    case 'ask': return 'question'
    case 'budget': return 'envelope spent'
    case 'idle': return 'idle'
    case 'confirm': return 'confirm'
    default: return d.kind
  }
}

export function decisionColor (d) {
  if (d.tone) return needsColor({ color: d.tone })
  switch (d.kind) {
    case 'budget': case 'confirm': return 'var(--warn)'
    case 'idle': return 'var(--fg3)'
    default: return 'var(--accent)'
  }
}

// ---- formatting ----
// cr renders a credit figure as dollars (a credit is a cent), the way
// domain.FormatDollars does: "$4.20", gaining a place below a cent so a
// real cost never reads as free. The contract carries credits; only this
// and the budget inputs below know the rate.
export function cr (n) {
  const d = (Number(n) || 0) / 100
  if (d <= 0) return '$0.00'
  if (d >= 0.01) return '$' + d.toFixed(2)
  if (d >= 0.001) return '$' + d.toFixed(3)
  return `${Number((Number(n) || 0).toPrecision(2))} credits`
}

// dollarsInput is a credit figure the way a budget input holds it, for
// parseDollars to read back: 500 → "5", 550 → "5.5".
export function dollarsInput (n) { return String((Number(n) || 0) / 100) }

// parseDollars reads a budget a person typed — "5", "5.50", "$5",
// "1,200" — as dollars and answers it in credits, refusing a figure finer
// than a cent or below zero, like domain.ParseDollars. "" is an error;
// callers that read an empty field as "no change" check that first.
export function parseDollars (raw) {
  const t = String(raw ?? '').trim().replace(/^\$/, '').trim().replace(/,/g, '')
  if (t === '') return { err: 'Enter a dollar amount, like 5 or 12.50.' }
  if (t.startsWith('-')) return { err: `“${raw}” is negative; a budget is $0 (uncapped) or more.` }
  if (!/^\d*\.?\d*$/.test(t) || t === '.') return { err: `“${raw}” is not a dollar amount, like 5 or 12.50.` }
  if (/\.\d{3,}$/.test(t)) return { err: `“${raw}” is finer than a cent.` }
  const credits = Math.round(Number(t) * 100)
  if (!Number.isSafeInteger(credits) || credits > 2147483647) return { err: `“${raw}” is too large a budget.` }
  return { credits }
}

// ctxMeter renders a session's context-window occupancy: a green/yellow/red
// bar (the same thresholds as the budget nudges, DESIGN §5.1) with a
// breakdown on hover — tokens used, the limit, and what is left. null while
// the backend has reported no limit, which every surface that places this
// takes as "nothing to show".
export function ctxMeter (ctx, testid = 'ctx-meter') {
  if (!ctx || !ctx.limit) return null
  const pct = Math.min(100, ctx.tokens / ctx.limit * 100)
  const tier = pct >= 95 ? 'err' : pct >= 80 ? 'warn' : 'ok'
  const left = Math.max(0, ctx.limit - ctx.tokens)
  const title = [
    `${ctx.tokens.toLocaleString()} of ${ctx.limit.toLocaleString()} tokens used (${Math.round(pct)}%)`,
    `${left.toLocaleString()} tokens left`
  ].join('\n')
  return h('span', { class: ['ctxm', tier], testid, title },
    h('span', { class: 'bar' }, h('i', { style: { '--pct': pct.toFixed(1) + '%' } })),
    `${Math.round(pct)}% context`)
}

export function clock (t) {
  if (!t) return ''
  const d = new Date(t)
  if (isNaN(d) || d.getFullYear() < 2000) return ''
  const now = new Date()
  const hm = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  if (d.toDateString() === now.toDateString()) return hm
  const y = new Date(now); y.setDate(now.getDate() - 1)
  if (d.toDateString() === y.toDateString()) return `yesterday ${hm}`
  return d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' ' + hm
}

export function dur (ms) {
  ms = Number(ms) || 0
  if (ms < 1000) return `${ms}ms`
  const s = ms / 1000
  if (s < 60) return `${s.toFixed(s < 10 ? 1 : 0)}s`
  const m = Math.round(s / 60)
  if (m < 60) return `${m}m`
  const hr = Math.floor(m / 60)
  return `${hr}h ${m % 60}m`
}

export function initials (name) {
  const parts = String(name || '?').trim().split(/\s+/)
  return ((parts[0] || '?')[0] + (parts.length > 1 ? parts[parts.length - 1][0] : (parts[0][1] || ''))).toUpperCase()
}

export function plural (n, one, many = one + 's') { return `${n} ${n === 1 ? one : many}` }

export function isMobile () { return matchMedia('(max-width:760px)').matches }

// storage wraps localStorage: a private window or blocked storage must
// never break the page, only forget.
export const storage = {
  get (k, d = null) { try { const v = localStorage.getItem('gummi-web:' + k); return v == null ? d : JSON.parse(v) } catch { return d } },
  set (k, v) { try { localStorage.setItem('gummi-web:' + k, JSON.stringify(v)) } catch { /* forget */ } }
}

// modelName says a model id as a person reads it: claude-sonnet-5-5 is
// "Sonnet 5.5" (long: "Claude Sonnet 5.5"). Any other id is said as it is.
export function modelName (id, long = false) {
  const m = /(?:^|\/)claude-([a-z]+)-(\d+)(?:[-.](\d{1,2}))?(?:-\d{8})?$/.exec(String(id || ''))
  if (!m) return String(id || '')
  const name = `${m[1][0].toUpperCase()}${m[1].slice(1)} ${m[2]}${m[3] ? '.' + m[3] : ''}`
  return long ? `Claude ${name}` : name
}

// ago is a time as a row says it: now, 4m, 3h, Yesterday, Mon, Nov 3.
export function ago (t) {
  const d = new Date(t)
  if (!t || Number.isNaN(d.getTime())) return ''
  const now = new Date()
  const s = (now - d) / 1000
  const day = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate())
  const days = Math.round((day(now) - day(d)) / 864e5)
  if (s < 60) return 'now'
  if (s < 3600) return `${Math.floor(s / 60)}m`
  if (days === 0 || s < 43200) return `${Math.floor(s / 3600)}h`
  if (days === 1) return 'Yesterday'
  if (days < 7) return d.toLocaleDateString('en-US', { weekday: 'short' })
  return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })
}

// until is how far off a time ahead is: "in 14h".
export function until (t) {
  const s = (new Date(t) - Date.now()) / 1000
  if (!t || !(s > 0)) return 'due'
  if (s < 3600) return `in ${Math.max(1, Math.round(s / 60))}m`
  if (s < 172800) return `in ${Math.round(s / 3600)}h`
  return `in ${Math.round(s / 86400)}d`
}

// NEAR is how much of its budget a session has spent before the page turns
// the figure amber.
export const NEAR = 0.9
export const nearBudget = (spend, envelope) => !!envelope && spend / envelope >= NEAR

// money is a budget said short: "$20", "$1.42".
export const money = (credits) => cr(credits).replace(/\.00$/, '')

// ring is the budget as a small dial.
export function ring (spend, envelope) {
  const pct = envelope ? Math.min(100, (spend / envelope) * 100) : 0
  return h('span', { class: ['ring', nearBudget(spend, envelope) && 'near'], 'aria-hidden': 'true', style: { '--p': String(Math.round(pct)) } })
}
