// keys.js — the workspace's keyboard: j/k walk the rail, n opens the next session
// that needs you, g then t opens the terminal, g then w the swarm, g then s the Spend page, [ and ] fold the rail
// and the panel, / filters the rail, c writes, ? lists the keys, ⌘K/Ctrl-K jumps. The open
// session's actions are . (its menu). Digits pick
// an answer and enter gives it. Letter keys never fire while typing, and
// nothing uses alt (alt+d is the address bar on Windows and Linux).

import { state } from './store.js?v=__ASSET_V__'
import { overlayOpen } from './views.js?v=__ASSET_V__'
import { openDecision, highlight, answer } from './decision.js?v=__ASSET_V__'
import { openActions } from './head.js?v=__ASSET_V__'

export function initKeys (a) {
  let gAt = 0
  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === 'k') {
      e.preventDefault()
      if (!overlayOpen()) a.palette()
      return
    }
    if (overlayOpen() || e.metaKey || e.ctrlKey || e.altKey) return
    const t = e.target
    if (/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t.isContentEditable) return
    if (e.key === 'Enter' && /^(BUTTON|A|SUMMARY|LABEL)$/.test(t.tagName)) return
    if (t.getAttribute?.('role') === 'button' && (e.key === 'Enter' || e.key === ' ')) return
    if (gAt && Date.now() - gAt < 1200) {
      gAt = 0
      if (e.key === 't') { e.preventDefault(); a.setTab('terminal') }
      if (e.key === 's') { e.preventDefault(); a.openSpend() }
      if (e.key === 'w') { e.preventDefault(); a.setTab('swarm') }
      return
    }
    const d = openDecision()
    switch (e.key) {
      case 'g': gAt = Date.now(); break
      case 'j': e.preventDefault(); a.step(1); break
      case 'k': e.preventDefault(); a.step(-1); break
      case 'n': e.preventDefault(); a.nextNeeding(); break
      case 'N': e.preventDefault(); a.newSession(); break
      case '[': e.preventDefault(); a.toggleRail(); break
      case ']': e.preventDefault(); a.togglePanel(); break
      case '/': e.preventDefault(); a.focusFilter(); break
      case 'c': e.preventDefault(); a.focusComposer(); break
      case '?': e.preventDefault(); a.keysHelp(); break
      case '.': if (state.session) { e.preventDefault(); openActions() } break
      case 'Enter': if (d && state.conn === 'live') { e.preventDefault(); answer() } break
      default:
        if (d && /^[1-9]$/.test(e.key) && +e.key <= d.options.length) { e.preventDefault(); highlight(+e.key - 1) }
    }
  })
}
