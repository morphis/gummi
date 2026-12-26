// views/firstrun.js — the first-run setup: the start that seeded
// .gummi/config.yaml offers one short wizard (an agent, then its model)
// that writes the workspace's default agent there. It decides nothing:
// every agent, hint and preselection comes from GET /api/firstrun, and the
// answer is posted back to be checked there. Closing it any other way
// posts a skip, which leaves the default to the agent found on the host.

import { h, clear } from '../dom.js?v=__ASSET_V__'
import { registerView } from '../views.js?v=__ASSET_V__'
import { pushLayer } from '../back.js?v=__ASSET_V__'
import { choose, errorBox } from './kit.js?v=__ASSET_V__'

registerView('firstrun', {
  title: 'Set up gummi',
  css: 'views/firstrun.css',
  wide: false,
  mount (body, ctx) {
    const wiz = ctx.params.wizard
    const usable = wiz.agents.filter(a => a.status === 'usable')
    const v = {
      screen: wiz.askAgent ? 'agent' : 'models',
      agent: wiz.agent,
      model: null,
      err: null,
      busy: false,
      done: false
    }
    body.classList.add('frs')
    const cur = () => wiz.agents.find(a => a.name === v.agent)
    function pick () { v.model = cur()?.model || null }
    pick()

    const steps = wiz.askAgent ? 2 : 1
    const stepNo = () => ({ agent: 1, models: steps }[v.screen])

    async function send (req, onDone) {
      v.busy = true
      v.err = null
      draw()
      try {
        const r = await ctx.api.post('/api/firstrun', req)
        v.done = true
        ctx.toast?.(r.notice)
        ctx.refreshWorkspace?.()
        ctx.close()
        onDone?.()
      } catch (err) {
        v.err = err
        v.busy = false
        draw()
      }
    }
    const skip = () => send({ skip: true })
    const save = () => send({ agent: v.agent, model: v.model || undefined })

    let stepDone = null
    function goModels () {
      pick()
      v.screen = 'models'
      if (wiz.askAgent && !stepDone) {
        stepDone = pushLayer(() => { stepDone = null; v.screen = 'agent'; draw() })
      }
      draw()
    }
    function goAgent () {
      v.screen = 'agent'
      if (stepDone) { const d = stepDone; stepDone = null; d() }
      draw()
    }

    function agentScreen () {
      if (!usable.length) {
        return [
          h('p', { class: 'frs-lede' }, 'No agent is usable yet: sessions run on the one gummi finds on this host.'),
          agentList(),
          foot({ label: 'Continue', testid: 'firstrun-continue', onclick: skip })
        ]
      }
      return [
        h('p', { class: 'frs-lede' }, 'Which agent should gummi run?'),
        agentList(),
        foot({ label: 'Continue', testid: 'firstrun-continue', onclick: goModels })
      ]
    }

    function agentList () {
      return h('div', { class: 'frs-agents', role: 'radiogroup', 'aria-label': 'Agent' },
        wiz.agents.map(a => h('label', { class: ['frs-agent', a.status !== 'usable' && 'off'], testid: `firstrun-agent-${a.name}` },
          h('input', {
            type: 'radio', name: 'agent', value: a.name, checked: a.name === v.agent, disabled: a.status !== 'usable',
            onchange: () => { v.agent = a.name }
          }),
          h('b', null, a.name),
          h('span', { class: 'frs-status' }, a.status),
          a.hint ? h('small', { class: 'frs-hint' }, a.hint) : null)))
    }

    function modelsScreen () {
      const a = cur()
      return [
        h('p', { class: 'frs-lede' }, `Which model should ${a.name} run?`),
        h('label', { class: 'field' }, h('span', null, 'model'),
          choose(a.models, { value: v.model, testid: 'firstrun-model', label: 'model', onchange: (e) => { v.model = e.target.value } })),
        h('p', { class: 'frs-note' }, 'Written to agent in .gummi/config.yaml. A session can still pick its own.'),
        foot({ label: 'Save', testid: 'firstrun-save', onclick: save },
          wiz.askAgent ? goAgent : null)
      ]
    }

    // foot: Skip on the left, Back when there is one, the primary last.
    function foot (primary, back) {
      return h('div', { class: 'frs-foot' },
        h('button', { class: 'btn', type: 'button', testid: 'firstrun-skip', disabled: v.busy, onclick: skip }, 'Skip'),
        h('span', { class: 'grow' }),
        back ? h('button', { class: 'btn', type: 'button', testid: 'firstrun-back', disabled: v.busy, onclick: back }, 'Back') : null,
        h('button', { class: 'btn pri', type: 'button', testid: primary.testid, disabled: v.busy, onclick: primary.onclick }, primary.label))
    }

    function draw () {
      clear(body)
      body.append(
        h('div', { class: 'frs-step', testid: 'firstrun-step' }, `${stepNo()}/${steps}`),
        ...{ agent: agentScreen, models: modelsScreen }[v.screen](),
        ...(v.err ? [errorBox(v.err, 'firstrun-error')] : []))
      body.querySelector('.btn.pri')?.focus()
    }

    // Enter is the primary button, wherever focus is but on a button
    const onKey = (e) => {
      if (e.key !== 'Enter' || e.target.closest?.('button') || v.busy) return
      e.preventDefault()
      body.querySelector('.btn.pri')?.click()
    }
    body.addEventListener('keydown', onKey)
    draw()

    return () => {
      body.removeEventListener('keydown', onKey)
      if (stepDone) { const d = stepDone; stepDone = null; d() }
      // closed any other way: a skip, so the workspace stops offering it
      if (!v.done && !v.busy) ctx.api.post('/api/firstrun', { skip: true }).catch(() => {})
    }
  }
})
