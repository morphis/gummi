// views/settings.js — the workspace's own settings: the name this gummi
// instance goes by, so workspaces running side by side can be told apart in a
// header and a browser tab (the terminal's settings dialog writes the same
// config key), and the agent and model a new session runs on when none is
// picked.

import { h, clear } from '../dom.js?v=__ASSET_V__'
import { registerView } from '../views.js?v=__ASSET_V__'
import { field, errorBox } from './kit.js?v=__ASSET_V__'
import { pairField } from '../modelpick.js?v=__ASSET_V__'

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
    const v = { cur: null, err: null, saving: false, testing: false, testRes: null, alive: true }
    body.classList.add('vsettings')

    async function load () {
      try {
        const [cur, form] = await Promise.all([ctx.api.get('/api/settings'), ctx.api.get('/api/form').catch(() => null)])
        v.cur = cur
        v.catalog = form?.models || null
      } catch (err) { v.err = err }
      if (v.alive) draw()
    }

    async function save (name) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings', { name })
        ctx.refreshWorkspace?.()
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

    async function saveSwarm (orchestrator, executor) {
      v.saving = true
      v.err = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings/swarm', { orchestrator, executor })
        const s = v.cur.swarm || {}
        const fmt = (p) => p?.backend ? `${p.backend}${p.model ? ' · ' + p.model : ''}` : 'default'
        ctx.toast?.(`Swarm models saved · orchestrator: ${fmt(s.orchestrator)}, executor: ${fmt(s.executor)}`)
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    // drawSwarm configures the default orchestrator and executor models
    // for /swarm and /teamwork sessions, using the same model picker as
    // the default agent.
    function drawSwarm () {
      const cur = v.cur.swarm || {}
      const orch = cur.orchestrator || {}
      const exec = cur.executor || {}
      const orchPair = pairField({
        catalog: v.catalog,
        value: { backend: orch.backend, model: orch.model },
        testid: 'settings-swarm-orchestrator',
        blank: { label: 'same as default agent', sub: 'use the session or workspace default agent' },
        note: 'Used for /swarm coordinators and /teamwork Project Orchestrators when no model is explicitly picked.'
      })
      const execPair = pairField({
        catalog: v.catalog,
        value: { backend: exec.backend, model: exec.model },
        testid: 'settings-swarm-executor',
        blank: { label: 'same as default agent', sub: 'use the workspace default agent unless overridden' },
        note: 'Used for workers added to a swarm or teamwork when no model is specified.'
      })
      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Swarm & teamwork'),
          tip('Default agent and model for swarm and teamwork roles: Orchestrator (coordinator / Project Orchestrator) and Executor (workers). Saved to swarm in .gummi/config.yaml.', 'settings-swarm-tip')),
        h('form', {
          class: 'vform',
          onsubmit: (e) => { e.preventDefault(); saveSwarm(orchPair.value(), execPair.value()) }
        },
          h('div', { class: 'vrow' }, field('Orchestrator', orchPair.el)),
          h('div', { class: 'vrow' }, field('Executor', execPair.el)),
          h('div', { class: 'vrow' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-swarm-save', disabled: v.saving }, 'Save'))))
    }

    // drawAgent is the workspace's default agent and model: what a new
    // session runs on when nothing is picked for it, chosen in the
    // composer's own picker (GET /api/form's catalog), with the agent
    // found on this host as its first row.
    function drawAgent () {
      const cur = v.cur.agent || {}
      const pair = pairField({
        catalog: v.catalog,
        value: { backend: cur.backend, model: cur.model },
        testid: 'settings-pair',
        blank: { label: 'the one found on this host', sub: 'whichever agent gummi finds installed, on its own default model' },
        note: 'New sessions run on this agent and model unless one is picked for them.'
      })
      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Default agent'),
          tip('The coding agent and model a new session runs on when none is picked for it. A session can still pick its own when it starts, and switch later. Saved to agent in .gummi/config.yaml.', 'settings-agent-tip')),
        h('form', { class: 'vform', onsubmit: (e) => { e.preventDefault(); const p = pair.value(); saveAgent(p.backend, p.model) } },
          h('div', { class: 'vrow' }, field('Agent and model', pair.el)),
          h('div', { class: 'vrow' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-agent-save', disabled: v.saving }, 'Save'))))
    }

    async function saveTranscribe (req) {
      v.saving = true
      v.err = null
      v.testRes = null
      draw()
      try {
        v.cur = await ctx.api.put('/api/settings/transcribe', req)
        ctx.refreshWorkspace?.()
        ctx.toast?.(v.cur.transcribe?.enabled ? 'Voice transcription saved' : 'Voice transcription turned off')
      } catch (err) { v.err = err }
      v.saving = false
      if (v.alive) draw()
    }

    async function testTranscribe (req) {
      v.testing = true
      v.testRes = null
      draw()
      try {
        v.testRes = await ctx.api.post('/api/settings/transcribe/test', req)
      } catch (err) {
        v.testRes = { ok: false, error: err?.message || 'Test failed' }
      }
      v.testing = false
      if (v.alive) draw()
    }

    function drawTranscribe () {
      const cur = v.cur.transcribe || {}
      const urlIn = h('input', {
        type: 'url',
        testid: 'settings-transcribe-url',
        value: cur.url || '',
        placeholder: 'https://skoll.mab.systems',
        autocomplete: 'off'
      })
      const keyPlaceholder = cur.hasApiKey
        ? '•••••••• (saved in config; leave blank to keep)'
        : (cur.envApiKey ? 'Using PUDER_API_KEY from environment' : 'Optional bearer token (or set PUDER_API_KEY)')
      const keyIn = h('input', {
        type: 'password',
        testid: 'settings-transcribe-key',
        value: '',
        placeholder: keyPlaceholder,
        autocomplete: 'new-password'
      })
      const modelIn = h('input', {
        type: 'text',
        testid: 'settings-transcribe-model',
        value: cur.model || '',
        placeholder: 'cohere-transcribe-2-nano (optional)',
        autocomplete: 'off'
      })
      const langIn = h('input', {
        type: 'text',
        testid: 'settings-transcribe-lang',
        value: cur.language || '',
        placeholder: 'en (leave blank for auto)',
        autocomplete: 'off'
      })
      const modeSel = h('select', { testid: 'settings-transcribe-mode' },
        h('option', { value: 'clean', selected: (cur.mode || 'clean') === 'clean' }, 'Clean (punctuated)'),
        h('option', { value: 'verbatim', selected: cur.mode === 'verbatim' }, 'Verbatim')
      )

      const readReq = () => ({
        url: urlIn.value.trim(),
        apiKey: keyIn.value.trim(),
        model: modelIn.value.trim(),
        language: langIn.value.trim(),
        mode: modeSel.value
      })

      let statusEl = null
      if (v.testRes) {
        statusEl = v.testRes.ok
          ? h('span', { class: 'vtstatus ok', testid: 'settings-transcribe-status' },
            h('i'),
            v.testRes.model ? `Connected · ${v.testRes.model}` : 'Connected')
          : h('span', { class: 'vtstatus err', testid: 'settings-transcribe-status' },
            h('i'),
            v.testRes.error || 'Connection failed')
      }

      const clearBtn = cur.hasApiKey
        ? h('button', {
            type: 'button',
            class: 'btn',
            testid: 'settings-transcribe-clear-key',
            disabled: v.saving || v.testing,
            onclick: () => saveTranscribe({ ...readReq(), apiKey: '', clearKey: true })
          }, 'Clear key')
        : null

      return h('section', { class: 'vcreds' },
        h('div', { class: 'vhead' }, h('b', null, 'Voice transcription'),
          tip('Connect an OpenAI-compatible Realtime transcription server (such as Puder) to enable microphone dictation in the composer. Requests are proxied through gummi so the API key never reaches the browser. Clear the URL to turn it off.', 'settings-transcribe-tip')),
        h('form', {
          class: 'vform',
          onsubmit: (e) => { e.preventDefault(); saveTranscribe(readReq()) }
        },
          field('Endpoint URL', urlIn),
          field('API key', keyIn),
          h('div', { class: 'vtgrid' },
            field('Model', modelIn),
            field('Language', langIn),
            field('Transcript mode', modeSel)),
          h('div', { class: 'vrow vtfoot' },
            h('button', { type: 'submit', class: 'btn primary', testid: 'settings-transcribe-save', disabled: v.saving || v.testing }, 'Save'),
            h('button', {
              type: 'button',
              class: 'btn',
              testid: 'settings-transcribe-test',
              disabled: v.saving || v.testing,
              onclick: () => testTranscribe(readReq())
            }, v.testing ? 'Testing…' : 'Test connection'),
            clearBtn,
            statusEl)))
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
      body.append(form, drawAgent(), drawSwarm(), drawTranscribe(), drawRestart())
    }

    load()
    return () => { v.alive = false }
  }
})
