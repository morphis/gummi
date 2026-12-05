// views/newsession.js — the new-session form: a session (the workspace's one
// kind), with the choices GET /api/form offers — the agents a session can
// run on and the default budget.
// Submitting is POST /api/sessions, which fills in and submits the
// TUI's own session form: its validation is the one that runs, and its
// refusal comes back as a sentence, shown beside the field it is about.

import { h, clear, dollarsInput, parseDollars, sessionName } from '../dom.js?v=__ASSET_V__'
import { registerView } from '../views.js?v=__ASSET_V__'
import { hush } from '../toast.js?v=__ASSET_V__'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform || '')

// What a session is, under the form's head.
const ABOUT = 'No stages and no gates: an agent works in this workspace while you talk to it. It opens at once.'

// Which field a refusal is about, read from the sentence the form wrote.
const FIELD_OF = [
  [/title|first line/i, 'title'],
  [/description/i, 'desc'],
  [/budget|envelope|credits/i, 'envelope'],
  [/agent|model/i, 'agent']
]

function fieldFor (msg) {
  for (const [re, f] of FIELD_OF) if (re.test(msg)) return f
  return ''
}

registerView('newsession', {
  title: 'New session',
  css: 'views/newsession.css',
  mount (body, ctx) {
    const seed = String(ctx.params?.text || '').trim()
    const [seedTitle, ...seedRest] = seed.split('\n')
    const st = {
      kind: 'freeform',
      form: null,
      busy: false,
      // attachments are stored by reference, so the description always
      // offers the control — every stage gets at least the file's path.
      attachments: []
    }
    clear(body).append(h('div', { class: 'empty', testid: 'newsession-loading' }, h('span', { class: 'spinner' })))

    const el = {}
    const errs = {}

    const load = async () => {
      try {
        st.form = await ctx.api.get('/api/form')
      } catch (err) {
        clear(body).append(h('div', { class: 'empty err', testid: 'newsession-error' }, h('b', null, 'The form did not load'), err.message))
        return false
      }
      return true
    }

    const errEl = (name) => (errs[name] = h('span', { class: 'ferr', testid: `newsession-error-${name}`, role: 'alert', hidden: true }))
    const field = (name, label, control, hint) => h('label', { class: 'field', data: { f: name } },
      h('span', { class: 'fl' }, label), control, hint ? h('span', { class: 'fh' }, hint) : null, errEl(name))

    const draw = () => {
      const f = st.form
      clear(body)
      el.title = h('input', { testid: 'newsession-title', placeholder: 'A short title', autocomplete: 'off', value: st.title ?? seedTitle ?? '' })
      el.desc = h('textarea', { testid: 'newsession-desc', placeholder: 'Say what you want done', rows: 5, value: st.desc ?? seedRest.join('\n').trim() })
      const chips = h('div', { class: 'chips', testid: 'newsession-chips', hidden: st.attachments.length === 0 })
      const renderChips = () => {
        clear(chips)
        chips.hidden = st.attachments.length === 0
        for (const a of st.attachments) {
          chips.append(h('span', { class: ['chip', a.error && 'err', a.pending && 'pending'] },
            a.pending ? 'Uploading…' : (a.error || a.name),
            h('button', { type: 'button', title: 'Remove', onclick: () => { st.attachments = st.attachments.filter((x) => x !== a); renderChips() } }, '×')))
        }
      }
      renderChips()
      const file = h('input', {
        type: 'file', testid: 'newsession-file', accept: 'image/png,image/jpeg,image/gif,image/webp,image/svg+xml', multiple: true, hidden: true,
        onchange: async (e) => {
          const files = [...e.target.files]
          e.target.value = ''
          for (const f of files) {
            const chip = { id: null, name: f.name || 'image', pending: true, error: null }
            st.attachments.push(chip)
            renderChips()
            try {
              Object.assign(chip, await ctx.api.uploadAttachment(f), { pending: false })
            } catch (err) {
              chip.pending = false
              chip.error = (err.data && err.data.error) || err.message || 'upload failed'
            }
            renderChips()
          }
        }
      })
      const attach = h('button', { class: 'attach', type: 'button', testid: 'newsession-attach', title: 'Attach an image', onclick: () => file.click() }, '📎')
      const main = [
        h('div', { class: 'nc-kindrow' }, h('p', { class: 'nc-about', testid: 'newsession-about' }, ABOUT)),
        field('title', 'Title', el.title),
        field('desc', 'What to do', el.desc),
        h('div', { class: 'nc-attach' }, attach, file, chips)
      ]

      const side = []
      // the agent and model the session runs on; the default is the
      // workspace's own (Settings)
      const def = f.models?.default || {}
      const agents = (f.models?.agents || []).filter(a => a.installed)
      el.agent = h('select', { testid: 'newsession-agent' },
        h('option', { value: '' }, def.backend ? `default — ${def.backend}${def.model ? ' · ' + def.model : ''}` : 'the default agent'),
        agents.map(a => h('option', { value: a.name, selected: a.name === st.agent }, a.name)))
      el.model = h('input', { testid: 'newsession-model', type: 'text', autocomplete: 'off', spellcheck: 'false', placeholder: 'its default model', value: st.model || '' })
      side.push(field('agent', 'Agent', el.agent, 'Which coding agent runs the session.'))
      side.push(field('model', 'Model', el.model, 'Empty runs the agent on its own default.'))
      el.envelope = h('input', { testid: 'newsession-envelope', type: 'text', inputmode: 'decimal', value: st.envelope ?? (f.envelope ? dollarsInput(f.envelope) : '') })
      side.push(field('envelope', 'Budget', el.envelope, 'Dollars this session may spend. 0 is uncapped.'))

      const err = h('p', { class: 'aerr', testid: 'newsession-error', role: 'alert', hidden: true })
      errs._ = err
      const create = h('button', { class: 'btn pri', type: 'submit', testid: 'newsession-create' }, 'Create and open')
      const form = h('form', { class: 'nc', testid: 'newsession-form', novalidate: true, onsubmit: (e) => { e.preventDefault(); submit() } },
        h('div', { class: 'nc-grid' }, h('div', { class: 'nc-main' }, main), h('div', { class: 'nc-side' }, side)),
        h('div', { class: 'nc-foot' }, err, h('span', { class: 'nc-keys' }, h('kbd', null, MAC ? '⌘' : 'Ctrl'), h('kbd', null, 'enter'), ' creates'),
          h('button', { class: 'btn', type: 'button', testid: 'newsession-cancel', onclick: () => ctx.close() }, 'Cancel'), create))
      form.addEventListener('keydown', (e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); submit() } })
      // a refusal is about what was sent: editing the field clears it
      const clearField = (e) => {
        const f = e.target.closest?.('.field')
        if (!f || !f.classList.contains('bad')) return
        f.classList.remove('bad')
        const fe = f.querySelector('.ferr')
        if (fe) fe.hidden = true
      }
      form.addEventListener('input', clearField)
      form.addEventListener('change', clearField)
      el.create = create
      body.append(form)
      el.title.focus()
    }

    // keep holds what was typed across a redraw.
    const keep = () => {
      if (!el.title) return
      st.title = el.title.value
      st.desc = el.desc.value
      st.agent = el.agent?.value
      st.model = el.model?.value
      st.envelope = el.envelope?.value
    }

    const showErr = (msg) => {
      for (const e of Object.values(errs)) { e.hidden = true; e.closest('.field')?.classList.remove('bad') }
      if (!msg) return
      const name = fieldFor(msg)
      const target = (name && errs[name]) || errs._
      // said here, beside its field: the server's broadcast of the same
      // refusal would stand over the form as a toast as well
      hush(msg)
      clear(target).append(sentence(msg))
      target.hidden = false
      target.closest('.field')?.classList.add('bad')
      target.closest('.field')?.querySelector('input,textarea,select')?.focus()
    }

    // sentence capitalises a refusal's first word, unless it is not a
    // plain word (a name, a path), which is shown as it is spelled
    const sentence = (msg) => {
      const first = msg.split(/\s/)[0]
      if (!/^[a-z]+$/.test(first)) return msg
      return msg[0].toUpperCase() + msg.slice(1)
    }

    const submit = async () => {
      if (st.busy) return
      if (st.attachments.some((a) => a.pending)) { showErr('still uploading an image — wait a moment and try again'); return }
      if (st.attachments.some((a) => a.error)) { showErr('remove the failed attachment before creating'); return }
      keep()
      // typed in dollars, sent in credits
      const env = el.envelope.value.trim() === '' ? null : parseDollars(el.envelope.value)
      if (env?.err) { showErr(env.err); return }
      const req = {
        kind: st.kind,
        title: el.title.value.trim(),
        description: el.desc.value.trim() || undefined,
        backend: el.agent.value || undefined,
        model: el.model.value.trim() || undefined,
        envelope: env ? env.credits : undefined,
        attachments: st.attachments.length ? st.attachments.map((a) => a.id) : undefined
      }
      showErr('')
      st.busy = true
      el.create.disabled = true
      try {
        const session = await ctx.api.post('/api/sessions', req)
        ctx.close()
        ctx.toast(`Created ${sessionName(session.id)}`)
        await ctx.refreshWorkspace?.()
        ctx.select(session.id)
      } catch (err) {
        showErr(err.data?.text || err.message)
      } finally {
        st.busy = false
        if (el.create.isConnected) el.create.disabled = false
      }
    }

    load().then(ok => { if (ok) draw() })
  }
})
