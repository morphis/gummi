// Package sandbox resolves the effective sandbox mode for a run from the
// workspace config, the selected profile, and the backends that profile
// actually routes its roles through. It is the single canonical place
// that turns "sandbox: enforce|warn|off" plus backend capabilities into
// (mode, coverage gaps), so the engine's session-start refusal and the
// doctor's per-profile report cannot drift apart.
//
// The mode governs TOOL COVERAGE, not containment: enforce refuses a
// backend that cannot reach gummi's tools; warn and off let the run
// start. No mode confines a write. What keeps a role's file writes inside
// its worktree is the backend's own policy (agent.WriteCage), which
// doctor reports per role; nothing at all confines shell commands.
// DESIGN §4.4 carries the full shape.
//
// The resolver is a pure function of its inputs: it reads no filesystem,
// constructs no adapter, and mutates nothing. Callers (the engine from
// live adapters, doctor from the static agent.CapabilitiesFor helper)
// pass the backend capabilities they already have; an empty role backend
// is expected to have been resolved to the concrete default backend's
// name before Resolve is called.
package sandbox

import (
	"fmt"
	"sort"

	"github.com/morphis/gummi/internal/agent"
)

// Mode is one of the three coverage levels. The zero value ("") means
// "unset" — the resolver treats it as no declaration for that layer, so
// precedence can fall through to the next one and finally to the built-in
// default.
type Mode string

const (
	// ModeEnforce refuses to start any run whose profile names a backend
	// without tool coverage.
	ModeEnforce Mode = "enforce"
	// ModeWarn reports coverage gaps without refusing on them.
	ModeWarn Mode = "warn"
	// ModeOff is ModeWarn's silent twin: it refuses nothing either. Both
	// survive as config values that predate the removal of the
	// main-checkout tripwire, which was the only thing they used to
	// differ on.
	ModeOff Mode = "off"
)

// Normalize validates a raw sandbox value. An empty string yields the
// built-in default (warn); any other value must be one of the three modes.
func Normalize(s string) (Mode, error) {
	if s == "" {
		return ModeWarn, nil
	}
	switch Mode(s) {
	case ModeEnforce, ModeWarn, ModeOff:
		return Mode(s), nil
	}
	return "", fmt.Errorf("sandbox must be \"enforce\", \"warn\", or \"off\", got %q", s)
}

// Gap names one coverage failure: a backend a session runs on does not
// advertise any path to gummi's tools.
type Gap struct {
	Backend string
}

// Resolution is the outcome of resolving the workspace's sandbox mode.
type Resolution struct {
	Mode Mode
	Gaps []Gap // sorted by Backend; empty when coverage is complete
}

// Resolve computes the effective sandbox mode and the coverage gaps for
// the backends sessions run on. The workspace mode wins when set,
// otherwise the built-in default (warn); the zero value "" means the
// workspace declared nothing.
//
// A gap exists for every backend that advertises neither ClientTools nor
// MCPTools — the same tool-availability predicate the engine uses when
// deciding how a session reaches gummi's tools.
func Resolve(workspaceMode Mode, backends []string, caps map[string]agent.Capabilities) Resolution {
	effective := workspaceMode
	if effective == "" {
		effective = ModeWarn
	}
	seen := map[string]bool{}
	var gaps []Gap
	for _, backend := range backends {
		if seen[backend] {
			continue
		}
		seen[backend] = true
		c, ok := caps[backend]
		if !ok || (!c.ClientTools && !c.MCPTools) {
			gaps = append(gaps, Gap{Backend: backend})
		}
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Backend < gaps[j].Backend })
	return Resolution{Mode: effective, Gaps: gaps}
}
