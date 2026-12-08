// markdown.js — a small, safe markdown renderer for agent messages and documents.
// It builds DOM nodes, never HTML strings, so nothing in the source can
// become markup: raw HTML shows as text. Supported: paragraphs, headings,
// fenced code (with a hook for custom fences such as gummi-checks),
// indented code, code spans (both keep their spaces as written), bold, italic,
// ~~strikethrough~~, lists (nested by indent; a bullet run and a numbered run
// are two lists) with `- [ ]` / `- [x]` task items, block quotes, rules, pipe
// tables and links (http and https only, opened with rel=noopener).
// With opts.files (a session's webapi.Files) a path under the session's directory,
// as an agent names a file it wrote, links to the server's copy of it — by
// its absolute path anywhere, or relative to the session's directory in a code span.
// Lines starting with `%%` are gummi's notes and prompts to an agent, not
// text for a person, so they are dropped here.

import { h, icon, isMobile, setVars } from './dom.js?v=__ASSET_V__'
import { attachmentURL } from './api.js?v=__ASSET_V__'
import { pushLayer } from './back.js?v=__ASSET_V__'
import { toast } from './toast.js?v=__ASSET_V__'

const FENCE = /^\s{0,3}(`{3,}|~{3,})\s*([\w+-]*)/
const INDENTED = /^(?: {4}| {0,3}\t)/
const HEADING = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/
const RULE = /^\s{0,3}([-*_])(\s*\1){2,}\s*$/
const QUOTE = /^\s{0,3}>\s?/
const ITEM = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/
const TABLE_SEP = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/

// files is the directory a markdown() call links paths under, for as long
// as the call runs (the renderer is synchronous).
let files = null

// Headings are levelled against the page they land in, not the source:
// an agent's "#### Detail" under a session's h1 would skip two levels, which
// is how a screen reader's heading list loses its way. A fragment's first
// heading is at most opts.headingBase (default 2, under a page's h1; a
// caller under a section h2 passes 3), and none is more than one deeper
// than the heading before it.
export function markdown (src, opts = {}) {
  const frag = h('div', { class: ['md', opts.class] })
  const lines = String(src || '').replace(/\r\n?/g, '\n').split('\n').filter(l => !/^\s*%%/.test(l))
  files = opts.files?.dir && opts.files?.url ? opts.files : null
  try {
    frag.append(...blocks(lines, { ...opts, levels: { last: (opts.headingBase || 2) - 1 } }))
  } finally {
    files = null
  }
  return frag
}

function blocks (lines, opts) {
  const out = []
  let i = 0
  let para = []
  const flush = () => {
    if (para.length) out.push(h('p', null, inline(para.join('\n'))))
    para = []
  }
  while (i < lines.length) {
    const line = lines[i]
    let m
    if (!line.trim()) { flush(); i++; continue }
    if (!para.length && INDENTED.test(line)) {
      // an indented code block (CommonMark §4.4): four columns in, and
      // never one that interrupts a paragraph — an indented line under a
      // paragraph's text continues it. It runs through blank lines to the
      // first line that is less indented; its blank tail is not its own.
      const body = []
      while (i < lines.length && (INDENTED.test(lines[i]) || !lines[i].trim())) body.push(lines[i++].replace(INDENTED, ''))
      while (!body[body.length - 1].trim()) { body.pop(); i-- }
      out.push(h('pre', { tabindex: '0' }, h('code', null, body.join('\n'))))
      continue
    }
    if ((m = FENCE.exec(line))) {
      flush()
      const mark = m[1]
      const lang = m[2]
      const body = []
      i++
      while (i < lines.length && !lines[i].trimStart().startsWith(mark)) body.push(lines[i++])
      i++ // closing fence
      const custom = opts.fence?.(lang, body.join('\n'))
      out.push(custom || h('pre', { tabindex: '0' }, h('code', { class: lang ? `lang-${lang}` : null }, body.join('\n'))))
      continue
    }
    if ((m = HEADING.exec(line))) {
      flush()
      const level = Math.min(m[1].length, opts.levels.last + 1)
      opts.levels.last = level
      out.push(opts.heading?.(level, m[2]) || h('h' + level, null, inline(m[2])))
      i++
      continue
    }
    if (RULE.test(line) && !para.length) { flush(); out.push(h('hr')); i++; continue }
    if (QUOTE.test(line)) {
      flush()
      const body = []
      while (i < lines.length && lines[i].trim() && QUOTE.test(lines[i])) body.push(lines[i++].replace(QUOTE, ''))
      out.push(h('blockquote', null, blocks(body, opts)))
      continue
    }
    if (ITEM.test(line)) {
      flush()
      const body = []
      while (i < lines.length) {
        const l = lines[i]
        if (!l.trim()) {
          // a blank line ends the list unless the next line continues it
          const next = lines[i + 1]
          if (next && (ITEM.test(next) || /^\s{2,}\S/.test(next))) { body.push(l); i++; continue }
          break
        }
        if (ITEM.test(l) || /^\s{2,}\S/.test(l) || body.length) {
          if (!ITEM.test(l) && !/^\s/.test(l) && (HEADING.test(l) || FENCE.test(l))) break
          body.push(l); i++
          continue
        }
        break
      }
      out.push(...list(body, opts))
      continue
    }
    if (line.includes('|') && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
      flush()
      const head = cells(line)
      i += 2
      const rows = []
      while (i < lines.length && lines[i].includes('|') && lines[i].trim()) rows.push(cells(lines[i++]))
      out.push(h('table', null,
        h('thead', null, h('tr', null, head.map(c => h('th', null, inline(c))))),
        h('tbody', null, rows.map(r => h('tr', null, r.map(c => h('td', null, inline(c))))))))
      continue
    }
    para.push(line.replace(/^\s+/, ''))
    i++
  }
  flush()
  return out
}

function cells (line) {
  return line.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map(c => c.trim())
}

// list renders a run of list lines as lists: a new one starts where the
// items change kind (bullets, then numbers), as CommonMark has it.
function list (lines, opts) {
  const base = ITEM.exec(lines[0])[1].length
  const runs = []
  let run = null
  for (const l of lines) {
    const m = ITEM.exec(l)
    if (m && m[1].length <= base + 1) {
      const ordered = /\d/.test(m[2])
      if (!run || run.ordered !== ordered) runs.push(run = { ordered, lines: [] })
    }
    run.lines.push(l)
  }
  return runs.map(r => oneList(r.lines, opts))
}

// TASK is a task item's box: `[ ]` open, `[x]` done.
const TASK = /^\[([ xX])\]\s+/

// oneList renders one list: items at the smallest indent, and each item's
// deeper lines as its own blocks (which may hold a nested list).
function oneList (lines, opts) {
  const first = ITEM.exec(lines[0])
  const base = first[1].length
  const ordered = /\d/.test(first[2])
  const el = h(ordered ? 'ol' : 'ul')
  if (ordered) {
    const start = parseInt(first[2], 10)
    if (start !== 1) el.setAttribute('start', String(start))
  }
  let cur = null
  for (const l of lines) {
    const m = ITEM.exec(l)
    if (m && m[1].length <= base + 1) {
      const task = TASK.exec(m[3])
      cur = { text: [task ? m[3].slice(task[0].length) : m[3]], sub: [], task: task ? task[1] !== ' ' : null }
      el.append(cur.li = h('li', { class: task && 'task' }))
      cur.li._md = cur
      continue
    }
    if (!cur) continue
    const deIndented = l.replace(new RegExp(`^\\s{0,${base + 4}}`), '')
    if (!cur.sub.length && !ITEM.test(l) && l.trim()) cur.text.push(l.trim())
    else cur.sub.push(deIndented)
  }
  for (const li of el.children) {
    const it = li._md
    if (it.task !== null) li.append(h('input', { type: 'checkbox', disabled: true, checked: it.task, 'aria-label': it.task ? 'done' : 'not done' }), ' ')
    li.append(...inline(it.text.join('\n')))
    const sub = it.sub.filter((l, idx, a) => l.trim() || idx < a.length - 1)
    if (sub.some(l => l.trim())) li.append(...blocks(sub, opts))
    delete li._md
  }
  return el
}

// A link's destination may hold one level of balanced parentheses, so a
// `[x](javascript:alert(1))` is read whole (and refused whole) instead of
// leaving its last ")" behind as text.
// The image alternative matches only the attachment link grammar
// (internal/attachment.Link): !\[name\](.gummi/attachments/<id>.<ext>).
// Any other `![alt](url)` falls through — the `!` renders as text and the
// `[alt](url)` after it as an ordinary link — so markdown from a document,
// a note or an agent's own words can never make the browser fetch an
// arbitrary third-party URL as an image.
const INLINE = /(`+)([\s\S]*?[^`]|[^`])\1(?!`)|\*\*([\s\S]+?)\*\*|__([\s\S]+?)__|\*([^*\s](?:[^*]*?[^*\s])?)\*|(^|[^\w])_([^_\s](?:[^_]*?[^_\s])?)_(?!\w)|\[([^\]\n]+)\]\(((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"]*")?\)|!\[([^\]\n]*)\]\(\.gummi\/attachments\/([0-9a-f]{64})\.[A-Za-z0-9]+\)|(https?:\/\/[^\s<>()]+[^\s<>().,;:!?'"])|~~(?=\S)([\s\S]*?\S)~~|!\[([^\]\n]*)\]\(((?:[^()\s]|\([^()\s]*\))+)\)/g

export function inline (text) {
  const out = []
  let last = 0
  text = String(text || '')
  // a fresh regex per call: the recursion below must not share lastIndex
  const re = new RegExp(INLINE.source, 'g')
  let m
  while ((m = re.exec(text))) {
    let start = m.index
    if (m[7] !== undefined) start += m[6].length // keep the char before _em_
    if (start > last) out.push(...paths(text.slice(last, start)))
    // a code span keeps its spaces (app.css) but not its line breaks,
    // which CommonMark reads as spaces
    if (m[1]) out.push(fileLink(codePath(m[2].trim()), h('code', null, m[2].replace(/\n/g, ' '))))
    else if (m[3] !== undefined) out.push(h('strong', null, inline(m[3])))
    else if (m[4] !== undefined) out.push(h('strong', null, inline(m[4])))
    else if (m[5] !== undefined) out.push(h('em', null, inline(m[5])))
    else if (m[7] !== undefined) out.push(h('em', null, inline(m[7])))
    else if (m[8] !== undefined) out.push(link(m[9], inline(m[8])))
    else if (m[11] !== undefined) out.push(attachmentImage(m[11], m[10]))
    else if (m[12] !== undefined) out.push(link(m[12], [m[12]]))
    else if (m[13] !== undefined) out.push(h('del', null, inline(m[13])))
    else if (m[15] !== undefined) out.push(...otherImage(m[15], m[14]))
    last = re.lastIndex
  }
  if (last < text.length) out.push(...paths(text.slice(last)))
  return out
}

// paths links each workspace path in plain text, keeping the rest as breaks.
function paths (s) {
  if (!files) return breaks(s)
  const re = new RegExp(files.dir.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '/[^\\s<>()\\[\\]`\'"]*[^\\s<>()\\[\\]`\'".,;:!?]', 'g')
  const out = []
  let last = 0
  let m
  while ((m = re.exec(s))) {
    if (m.index > last) out.push(...breaks(s.slice(last, m.index)))
    out.push(workspaceImage(m[0], '') || fileLink(m[0], m[0]))
    last = re.lastIndex
  }
  if (last < s.length) out.push(...breaks(s.slice(last)))
  return out
}

// REL_PATH is a code span that reads as a path relative to the session's directory, as
// most agents name the files they touched: `notes/out.txt`, `README.md:12`.
// It must hold a slash or end in a file extension with a letter in it, so a
// word or a version in code (`ls`, `true`, `1.2.3`) is not one.
const REL_PATH = /^(?:\.\/)?\.?[\w@+-][\w.@+-]*(?:\/[\w.@+-]+)*(?::\d+){0,2}$/
const FILE_EXT = /\.(?=[A-Za-z0-9]{0,7}[A-Za-z])[A-Za-z0-9]{1,8}$/

// codePath is a code span's text as the path fileLink reads: a relative
// path is taken under the session's directory, anything else is left as it is.
function codePath (p) {
  if (!files || !REL_PATH.test(p) || /(^|\/)\.\.(\/|$)/.test(p)) return p
  const bare = p.replace(/(?::\d+){1,2}$/, '')
  if (!bare.includes('/') && !FILE_EXT.test(bare)) return p
  return files.dir + '/' + p.replace(/^\.\//, '')
}

const IMAGE_EXT = /\.(?:png|jpe?g|gif|webp|svg|avif)$/i
// INLINE_EXT are files browsers render inline cleanly (web pages, plain text /
// source files served as text/plain by routes_files.go, and audio/video).
// Everything else downloads in place without target=_blank so mobile never
// opens a stuck blank/black window behind the OS download dialog.
const INLINE_EXT = /\.(?:html?|txt|md|markdown|json|xml|js|mjs|cjs|ts|tsx|jsx|css|scss|go|py|rs|rb|sh|bash|zsh|fish|yaml|yml|toml|ini|cfg|conf|env|log|diff|patch|c|h|cc|cpp|hpp|java|kt|swift|sql|scad|mk|cmake|nix|tf|hcl|proto|graphql|gql|mp4|webm|mov|mp3|wav|ogg|m4a)$/i
const PDF_EXT = /\.pdf$/i
const MAX_IOS_SHARE_BYTES = 50 * 1024 * 1024

function fileBasename (rel) {
  const parts = String(rel || '').split('/')
  return parts[parts.length - 1] || 'download'
}

function isPrimaryClick (e) {
  return e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey
}

function downloadURL (href) {
  const u = new URL(href, location.href)
  u.searchParams.set('download', '1')
  return u.pathname + u.search
}

function triggerDirectDownload (url, filename) {
  const a = h('a', { href: url, download: filename, hidden: true })
  document.body.append(a)
  a.click()
  a.remove()
}

function triggerBlobDownload (blob, filename) {
  const blobUrl = URL.createObjectURL(blob)
  triggerDirectDownload(blobUrl, filename)
  setTimeout(() => URL.revokeObjectURL(blobUrl), 60_000)
}

async function shareOrDownloadIOS (url, filename) {
  let res
  try {
    res = await fetch(url)
  } catch {
    toast(`Could not download ${filename}`, { err: true })
    return
  }
  if (!res.ok) {
    toast(res.status === 404 ? `File not found: ${filename}` : `Could not download ${filename}`, { err: true })
    return
  }
  const len = Number(res.headers.get('content-length') || 0)
  if (len > MAX_IOS_SHARE_BYTES) {
    try { await res.body?.cancel() } catch {}
    triggerDirectDownload(url, filename)
    return
  }
  const blob = await res.blob()
  const type = blob.type || 'application/octet-stream'
  const file = new File([blob], filename, { type })
  if (navigator.canShare?.({ files: [file] })) {
    try {
      await navigator.share({ files: [file], title: filename })
      return
    } catch (err) {
      if (err?.name === 'AbortError') return
      if (err?.name === 'NotAllowedError') {
        // iOS expired transient user activation while fetching; offer a 1-tap
        // Save button so navigator.share runs synchronously inside the tap.
        toast(`Ready to save ${filename}`, {
          action: {
            label: 'Save',
            run: () => {
              navigator.share({ files: [file], title: filename }).catch((e) => {
                if (e?.name !== 'AbortError') triggerBlobDownload(blob, filename)
              })
            }
          }
        })
        return
      }
    }
  }
  triggerBlobDownload(blob, filename)
}

// downloadFile downloads a served workspace file without navigating away or
// opening a blank/black tab. Uses ?download=1 (Content-Disposition: attachment)
// directly on standard browsers and Android PWAs; uses the native Share Sheet
// on iOS standalone PWAs where WebKit has no download manager chrome.
export function downloadFile (href, filename) {
  const name = filename || fileBasename(decodeURIComponent(new URL(href, location.href).pathname))
  const dlURL = downloadURL(href)
  if (window.navigator.standalone === true) {
    void shareOrDownloadIOS(dlURL, name)
    return
  }
  triggerDirectDownload(dlURL, name)
}

// fileLink is kids linked to the served copy of p when p is a file under
// the session's directory (a trailing :line or :line:col is dropped), else kids.
function fileLink (p, kids) {
  if (!files || !p.startsWith(files.dir + '/')) return kids
  const rel = p.slice(files.dir.length + 1).replace(/(?::\d+){1,2}$/, '')
  if (!rel || /\n/.test(rel)) return kids
  const href = files.url + rel.split('/').map(encodeURIComponent).join('/')
  const name = fileBasename(rel)
  if (IMAGE_EXT.test(rel)) {
    return h('a', {
      href, target: '_blank', rel: 'noopener noreferrer', class: 'flink',
      onclick: (e) => { if (isPrimaryClick(e)) { e.preventDefault(); lightbox(href, name) } }
    }, kids)
  }
  if (PDF_EXT.test(rel)) {
    const mobile = isMobile()
    const props = mobile
      ? { href, download: name, class: 'flink', data: { fileAction: 'download' } }
      : { href, target: '_blank', rel: 'noopener noreferrer', class: 'flink' }
    return h('a', {
      ...props,
      onclick: (e) => { if (isMobile() && isPrimaryClick(e)) { e.preventDefault(); downloadFile(href, name) } }
    }, kids)
  }
  if (INLINE_EXT.test(rel)) {
    return h('a', { href, target: '_blank', rel: 'noopener noreferrer', class: 'flink' }, kids)
  }
  return h('a', {
    href, download: name, class: 'flink', data: { fileAction: 'download' },
    onclick: (e) => { if (isPrimaryClick(e)) { e.preventDefault(); downloadFile(href, name) } }
  }, kids)
}

// workspaceImage is the image at p drawn inline when p names an image file
// under the session's directory (absolute, or relative to it), else null. The
// served copy is the only source it ever uses, so the page still fetches
// nothing from outside the session's own files route.
function workspaceImage (p, alt) {
  if (!files) return null
  if (!p.startsWith('/') && !/^[a-z][a-z0-9+.-]*:/i.test(p)) p = files.dir + '/' + p.replace(/^\.\//, '')
  if (!p.startsWith(files.dir + '/') || !IMAGE_EXT.test(p) || /(^|\/)\.\.(\/|$)/.test(p)) return null
  const a = fileLink(p, null)
  const href = a?.getAttribute?.('href')
  if (!href) return null
  return figure(href, alt || p.slice(files.dir.length + 1))
}

// shapes remembers each served image's size, so a thread that redraws puts
// the image back in a box of its final shape and nothing below it jumps.
const shapes = new Map()

// figure draws an image with a loading placeholder, a visible failure box
// and a click that opens it large.
function figure (href, alt) {
  const box = h('span', { class: 'md-figure loading', role: 'button', tabindex: '0', title: alt })
  const shape = shapes.get(href)
  if (shape) setVars(box, { 'aspect-ratio': shape })
  const img = h('img', { src: href, alt, loading: 'lazy' })
  img.addEventListener('load', () => {
    shapes.set(href, `${img.naturalWidth} / ${img.naturalHeight}`)
    box.classList.remove('loading')
    setVars(box, { 'aspect-ratio': null })
  })
  img.addEventListener('error', () => {
    box.classList.remove('loading')
    box.classList.add('broken')
    setVars(box, { 'aspect-ratio': null })
    box.replaceChildren(h('span', { class: 'md-figure-err' }, `Could not load ${alt}`))
  })
  const open = () => { if (!box.classList.contains('broken')) lightbox(href, alt) }
  box.addEventListener('click', open)
  box.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open() } })
  box.append(img)
  return box
}

// lightbox shows an image over the page until a click outside, Close,
// Escape, or the phone's back gesture.
function lightbox (href, alt) {
  let closed = false
  const finish = () => {
    if (closed) return
    closed = true
    veil.remove()
    document.removeEventListener('keydown', onKey)
  }
  const done = pushLayer(finish)
  const close = () => { finish(); done() }
  const onKey = e => { if (e.key === 'Escape') close() }
  let name = 'image'
  try { name = fileBasename(decodeURIComponent(new URL(href, location.href).pathname)) } catch {}
  const bar = h('div', { class: 'lightbox-bar', onclick: e => e.stopPropagation() },
    h('button', {
      class: 'lightbox-btn', type: 'button', testid: 'lightbox-download',
      title: `Download ${name}`, 'aria-label': `Download ${name}`,
      onclick: () => downloadFile(href, name)
    }, icon('download'), h('span', null, 'Download')),
    h('button', {
      class: 'lightbox-btn', type: 'button', testid: 'lightbox-close',
      title: 'Close', 'aria-label': 'Close',
      onclick: close
    }, icon('close')))
  const img = h('img', { src: href, alt: alt || name, onclick: e => e.stopPropagation() })
  img.addEventListener('error', () => {
    img.replaceWith(h('span', { class: 'lightbox-err' }, `Could not load ${alt || name}`))
  })
  const veil = h('div', { class: 'lightbox', role: 'dialog', 'aria-label': alt || name, testid: 'lightbox', onclick: close }, bar, img)
  document.addEventListener('keydown', onKey)
  document.body.append(veil)
}

// otherImage reads a `![alt](dest)` that is not an attachment: an image of
// the session's directory, or else the `!` as text and the rest as an ordinary link.
function otherImage (dest, alt) {
  let p = dest
  try { p = decodeURI(dest) } catch { p = dest }
  return [workspaceImage(p, alt) || ['!', link(dest, inline(alt))]].flat()
}

function attachmentImage (id, alt) {
  return h('a', { class: 'thumb md-img', href: attachmentURL(id), target: '_blank', rel: 'noopener' },
    h('img', { src: attachmentURL(id), alt: alt || 'attached image', loading: 'lazy' }))
}

// breaks keeps a hard line break (two trailing spaces or a backslash).
function breaks (s) {
  const parts = s.split(/(?: {2,}|\\)\n/)
  const out = []
  parts.forEach((p, i) => { if (i) out.push(h('br')); out.push(p) })
  return out
}

function link (href, kids) {
  if (files && href.startsWith(files.dir + '/')) {
    // a link's destination is URL-encoded (%20 for a space); fileLink
    // takes the path as written on disk
    let p = href
    try { p = decodeURI(href) } catch { p = href }
    const a = fileLink(p, kids)
    if (a !== kids) return a
  }
  let url = null
  try { url = new URL(href, location.href) } catch { url = null }
  if (!url || !/^https?:$/.test(url.protocol) || !/^https?:\/\//i.test(href)) {
    return h('span', null, kids)
  }
  return h('a', { href: url.href, target: '_blank', rel: 'noopener noreferrer' }, kids)
}
