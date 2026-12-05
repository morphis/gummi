// views/settings.js — the workspace's own settings: the name this gummi
// instance goes by, so boards running side by side can be told apart in a
// header and a browser tab (the terminal's settings dialog writes the same
// config key), the agent and model a new session runs on when none is
// picked, who git writes this workspace's commits as, and who those
// commits name as co-authors.

import { h, clear } from '../dom.js?v=__ASSET_V__'
import { registerView } from '../views.js?v=__ASSET_V__'
import { field, errorBox } from './kit.js?v=__ASSET_V__'

// tip is the "?" beside a label: the explanation a person asks for instead
// of one the form always carries. Hover, focus or a tap shows it; the
// styles do the showing, so it needs no listeners.
let tips = 0
function tip (text, testid) {
  const id = `settings-tip-${++tips}`
  return h('span', { class: 'vtip' },
    h('button', { type: 'button', class: 'vtip-b', 'aria-label': 'What is this?', 'aria-describedby': id, testid }, '?'),
    h('span', { class: 'vtip-t', role: 'tooltip', id }, text))
}

// tipField is kit's field with a tip beside its words. The tip sits
// outside the <label>, which would otherwise name the tip's button rather
// than the control.
function tipField (words, text, control, testid) {
  control.id = control.id || `settings-f-${++tips}`
  return h('div', { class: 'field' },
    h('div', { class: 'vlab' }, h('label', { for: control.id }, words), tip(text, testid)),
    control)
}

registerView('settings', {
  title: 'Settings',
  css: 'views/settings.css',
  mount (body, ctx) {
    const v = { cur: null, err: null, saving: false, alive: true }
    body.classList.add('vsettings')

    async function load () {
      try {
        const [cur, form] = await Promise.all([ctx.api.get('/api/settings'), ctx.api.get('/api/form').catch(() => null)])
        v.cur = cur
        v.agents = (form?.sessions?.agents || []).filter(a => a.installed)
      } catch (err) { v.err = err }
      if (v.alive) draw()
    }

    async function save (name) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings', { name })
        ctx.refreshBoard?.()
        ctx.toast?.(v.cur.name ? `Named “${v.cur.name}”` : 'Name cleared')
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    async function saveAgent (backend, model) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings/agent', { backend, model })
        const a = v.cur.agent || {}
        ctx.toast?.(a.backend ? `New sessions run on ${a.backend}${a.model ? ' · ' + a.model : ''}` : 'New sessions run on the agent found on this host')
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    // drawAgent is the workspace's default agent and model: what a new
    // session runs on when nothing is picked for it. The agents offered
    // are the ones the session picker offers (GET /api/form).
    function drawAgent () {
      const cur = v.cur.agent || {}
      const names = (v.agents || []).map(a => a.name)
      if (cur.backend && !names.includes(cur.backend)) names.push(cur.backend)
      const backend = h('select', { testid: 'settings-agent' },
        h('option', { value: '', selected: !cur.backend }, 'the one found on this host'),
        names.map(n => h('option', { value: n, selected: n === cur.backend }, n)))
      const model = h('input', { type: 'text', testid: 'settings-model', value: cur.model || '', placeholder: 'its own default', autocomplete: 'off', spellcheck: 'false' })
      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Default agent'),
          tip('The coding agent and model a new session runs on when none is picked for it. A session can still pick its own when it starts, and switch later. Saved to agent in .gummi/config.yaml.', 'settings-agent-tip')),
        h('form', { class: 'vform', onsubmit: (e) => { e.preventDefault(); saveAgent(backend.value, model.value.trim()) } },
          h('div', { class: 'vrow' }, field('Agent', backend), field('Model', model)),
          h('div', { class: 'vrow' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-agent-save', disabled: v.saving }, 'Save'))))
    }

    async function saveIdentity (name, email) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings/identity', { name, email })
        ctx.toast?.(v.cur.identity.name ? `Commits are written as ${v.cur.identity.name}` : 'Git identity cleared')
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    function drawIdentity () {
      const id = v.cur.identity || {}
      const name = h('input', { type: 'text', testid: 'settings-git-name', value: id.name || '', placeholder: 'Your Name', autocomplete: 'off' })
      const email = h('input', { type: 'email', testid: 'settings-git-email', value: id.email || '', placeholder: 'you@example.com', autocomplete: 'off' })
      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Git identity'),
          tip('Who commits in this workspace are written as: the ones a card’s agent makes and the ones made in a card’s terminal. Saved to the repository’s own git configuration, not the machine’s. Clear both to use the machine’s.', 'settings-git-tip')),
        h('form', { class: 'vform', onsubmit: (e) => { e.preventDefault(); saveIdentity(name.value, email.value) } },
          h('div', { class: 'vrow' }, field('Name', name), field('Email', email)),
          h('div', { class: 'vrow' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-git-save', disabled: v.saving }, 'Save'))))
    }

    async function saveCoAuthors (coAuthors) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings/coauthors', { coAuthors })
        const n = v.cur.coAuthors.length
        ctx.toast?.(n ? `Commits name ${n} co-author${n === 1 ? '' : 's'}` : 'Commits name no co-author')
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    function drawCoAuthors () {
      const list = h('textarea', { class: 'mono', testid: 'settings-coauthors', 'aria-label': 'Co-authors', rows: 3, placeholder: 'Ada Lovelace <ada@example.com>', autocomplete: 'off', spellcheck: 'false' })
      list.value = (v.cur.coAuthors || []).join('\n')
      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Co-authors'),
          tip('One per line, written Name <email>. Each is added as a Co-authored-by trailer to every commit made in this workspace from here on: a git hook of gummi’s own adds them to the commits a card’s agent makes, whatever the repository’s instructions say about trailers. Nothing is written to the repository. A session started before the first co-author was set commits through the hook from its next start. Leave empty for no trailer.', 'settings-coauthors-tip')),
        h('form', { class: 'vform', onsubmit: (e) => { e.preventDefault(); saveCoAuthors(list.value.split('\n').map((s) => s.trim()).filter(Boolean)) } },
          h('div', { class: 'field' }, list),
          h('div', { class: 'vrow' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-coauthors-save', disabled: v.saving }, 'Save'))))
    }

    async function restart () {
      if (!window.confirm('Restart gummi? Running sessions keep their conversation and resume on their next turn.')) return
      v.saving = true
      draw()
      try { await ctx.api.post('/api/restart', {}) } catch (err) { v.err = err; v.saving = false; draw(); return }
      body.replaceChildren(h('p', { testid: 'settings-restarting' }, 'Restarting… this page reconnects when gummi is back.'))
    }

    function drawRestart () {
      return h('div', { class: 'vrow' },
        h('button', { type: 'button', class: 'btn', testid: 'settings-restart', disabled: v.saving, onclick: restart }, 'Restart gummi'),
        tip('Stops gummi the way a quit does and starts the same command again, so a new build of the binary and any setting read only at start take effect.', 'settings-restart-tip'))
    }

    function draw () {
      clear(body)
      if (v.err) body.append(errorBox(v.err))
      if (!v.cur) return
      const input = h('input', { type: 'text', testid: 'settings-name', value: v.cur.name, maxlength: v.cur.maxName, placeholder: `e.g. staging, laptop, ${v.cur.repo}`, autocomplete: 'off' })
      const form = h('form', { class: 'vform', onsubmit: (e) => { e.preventDefault(); save(input.value) } },
        tipField('Instance name', 'Shown in this header, the browser tab and the terminal’s status bar. Leave empty for none.', input, 'settings-name-tip'),
        h('div', { class: 'vrow' },
          h('button', { type: 'submit', class: 'btn primary', testid: 'settings-save', disabled: v.saving }, 'Save')))
      body.append(form, drawAgent(), drawIdentity(), drawCoAuthors(), drawRestart())
    }

    load()
    return () => { v.alive = false }
  }
})
