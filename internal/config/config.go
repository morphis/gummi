// Package config loads .gummi/config.yaml — the workspace's gummi
// settings: the default agent, instructions, hooks and the skill curator.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/morphis/gummi/internal/hooks"
	"github.com/morphis/gummi/internal/schedule"
)

// Config is the parsed .gummi/config.yaml.
type Config struct {
	// Name is what this gummi instance is called: shown in the TUI's status
	// bar and the web page's header and tab title, so several workspaces
	// running side by side can be told apart. Workspace-only — a name in
	// the user config would be every instance's name. Empty means unnamed.
	Name string `yaml:"name"`
	// Agent is the backend and model a session starts on when neither the
	// person nor the agent that started it picked one. The first-run setup
	// writes it; absent, the engine's default backend runs on its own
	// default model.
	Agent *AgentDefault `yaml:"agent"`
	// Triage is whether a session minted from a sentence is named by a
	// cheap read of its first request before its agent hears it: "on" (the
	// default, empty) or "off". The read runs on the session's own model
	// and is charged to the session.
	Triage string `yaml:"triage"`
	// Codex holds settings for the codex backend alone.
	Codex *Codex `yaml:"codex"`
	// Instructions is a list of extra instruction-file paths that are
	// appended to the workspace environment note, in user-then-workspace
	// order. Every entry must be an absolute path; Load rejects relative or
	// empty entries so a path cannot silently walk out of the workspace.
	Instructions []string `yaml:"instructions"`
	// RemovedSkills catches the retired `skills:` key (skills.forward) so
	// Load can refuse it by name. Left unparsed, a config that forwarded
	// skills would load and its skills would silently stop arriving.
	// Sessions now see what each backend discovers itself (DESIGN §4.1a).
	RemovedSkills any `yaml:"skills"`
	// Hooks are the scripts run on workspace events (the notification surface
	// beside GUMMI_NOTIFY's bell/desktop). Each entry runs on every event,
	// or on the events its filter names; see internal/hooks for the
	// vocabulary and the advisory contract. User-level and workspace
	// entries both run — a personal pager beside a workspace's own
	// pipeline — in that order.
	Hooks []hooks.Hook `yaml:"hooks"`
	// Curator turns on the skill curator (DESIGN §23.4): the background
	// job that distils what sessions recorded into the workspace's skill
	// pack. Absent, nothing curates and nothing spends. Workspace-only.
	Curator *Curator `yaml:"curator"`
	// Transcribe configures a speech-to-text endpoint (such as Puder) for
	// voice dictation in the web composer. Workspace overrides user config.
	Transcribe *Transcribe `yaml:"transcribe"`
	// Swarm configures the default agent and model for swarm and teamwork
	// roles (orchestrator and executor). Workspace overrides user config
	// per role.
	Swarm *Swarm `yaml:"swarm"`
}

// Codex is the codex backend's configuration.
type Codex struct {
	// Sandbox is the codex sandbox mode gummi asks for on every thread:
	// "workspace-write" (the default, empty) confines codex's shell and
	// file writes to the session's working directory with the network
	// off; "danger-full-access" turns codex's sandbox off, for a gummi
	// that already runs inside a container or VM of its own.
	Sandbox string `yaml:"sandbox"`
}

// Codex sandbox modes gummi accepts in codex.sandbox.
const (
	CodexSandboxWorkspaceWrite   = "workspace-write"
	CodexSandboxDangerFullAccess = "danger-full-access"
)

// CodexSandbox returns the codex sandbox mode to use: the configured one,
// or workspace-write when none is set.
func (c Config) CodexSandbox() string {
	if c.Codex == nil || c.Codex.Sandbox == "" {
		return CodexSandboxWorkspaceWrite
	}
	return c.Codex.Sandbox
}

// Curator is the skill curator's configuration. Its budget is its own:
// Budget credits per run, Monthly across every run in a calendar month.
type Curator struct {
	Backend  string  `yaml:"backend"`
	Model    string  `yaml:"model"`
	Schedule string  `yaml:"schedule"`
	Budget   float64 `yaml:"budget"`
	Monthly  float64 `yaml:"monthly"`
	// ReviewGap is the least time between the last run's start and a run a
	// staged change starts (§23.4), a duration such as "6h"; "off" leaves
	// staged changes to the schedule and empty means the default.
	ReviewGap string `yaml:"review_gap"`
}

// DefaultCuratorSchedule is when a curator with no schedule runs.
const DefaultCuratorSchedule = "@daily"

// DefaultCuratorReviewGap is a curator's ReviewGap when it names none, and
// MinCuratorReviewGap the shortest it may name: a change the curator left
// undecided would otherwise start a run at nearly every tick.
const (
	DefaultCuratorReviewGap = 6 * time.Hour
	MinCuratorReviewGap     = 30 * time.Minute
)

// CuratorReviewGap is how long c waits between runs a staged change
// starts, or off when it starts none, or why its review_gap does not read.
func CuratorReviewGap(c *Curator) (gap time.Duration, off bool, err error) {
	v := strings.TrimSpace(c.ReviewGap)
	switch v {
	case "":
		return DefaultCuratorReviewGap, false, nil
	case "off":
		return 0, true, nil
	}
	gap, err = time.ParseDuration(v)
	if err != nil {
		return 0, false, fmt.Errorf("review_gap %q is not a duration such as 6h, or off", v)
	}
	if gap < MinCuratorReviewGap {
		return 0, false, fmt.Errorf("review_gap must be at least %s, or off", MinCuratorReviewGap)
	}
	return gap, false, nil
}

func validateCurator(path string, c *Curator) error {
	if err := CheckCurator(c); err != nil {
		return fmt.Errorf("%s: curator: %w", path, err)
	}
	return nil
}

// CheckCurator is why Load would refuse the curator block c, or nil; a nil
// c (no curator) is fine.
func CheckCurator(c *Curator) error {
	if c == nil {
		return nil
	}
	if strings.TrimSpace(c.Backend) == "" {
		return errors.New("backend is required (the agent the curator runs on)")
	}
	if c.Budget <= 0 {
		return errors.New("budget must be a positive number of credits per run")
	}
	if c.Monthly < 0 || (c.Monthly > 0 && c.Monthly < c.Budget) {
		return errors.New("monthly must be at least one run's budget, or 0 for no monthly cap")
	}
	if _, err := CuratorCron(c); err != nil {
		return fmt.Errorf("schedule does not compile: %w", err)
	}
	if _, _, err := CuratorReviewGap(c); err != nil {
		return err
	}
	return nil
}

// CuratorCron is the cron expression c's schedule compiles to (the default
// when it names none), or why it does not compile.
func CuratorCron(c *Curator) (string, error) {
	expr := strings.TrimSpace(c.Schedule)
	if expr == "" {
		expr = DefaultCuratorSchedule
	}
	if strings.HasPrefix(expr, "@") || !strings.Contains(expr, " ") {
		return schedule.Compile(expr)
	}
	if err := schedule.Check(expr, ""); err != nil {
		return "", err
	}
	return expr, nil
}

// Load reads and parses config.yaml. A missing file yields the default
// config, not an error.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	if c.Name != "" {
		name, err := ValidateName(c.Name)
		if err != nil {
			return Config{}, fmt.Errorf("%s: name: %w", path, err)
		}
		c.Name = name
	}
	switch c.Triage {
	case "", "on", "off":
	default:
		return Config{}, fmt.Errorf("%s: triage must be \"on\" or \"off\", got %q", path, c.Triage)
	}
	if c.Codex != nil {
		switch c.Codex.Sandbox {
		case "", CodexSandboxWorkspaceWrite, CodexSandboxDangerFullAccess:
		default:
			return Config{}, fmt.Errorf("%s: codex.sandbox must be %q or %q, got %q",
				path, CodexSandboxWorkspaceWrite, CodexSandboxDangerFullAccess, c.Codex.Sandbox)
		}
	}
	if err := CheckAgent(c.Agent); err != nil {
		return Config{}, fmt.Errorf("%s: agent: %w", path, err)
	}
	if err := CheckTranscribe(c.Transcribe); err != nil {
		return Config{}, fmt.Errorf("%s: transcribe: %w", path, err)
	}
	if err := CheckSwarm(c.Swarm); err != nil {
		return Config{}, fmt.Errorf("%s: swarm: %w", path, err)
	}
	for i, inst := range c.Instructions {
		if inst == "" {
			return Config{}, fmt.Errorf("%s: instructions: entry %d is empty", path, i)
		}
		if !filepath.IsAbs(inst) {
			return Config{}, fmt.Errorf("%s: instructions: entry %q is not an absolute path", path, inst)
		}
	}
	if err := validateCurator(path, c.Curator); err != nil {
		return Config{}, err
	}
	if c.RemovedSkills != nil {
		return Config{}, fmt.Errorf("%s: skills: this key was removed — gummi no longer forwards skills; "+
			"each backend loads the skills it discovers itself, so move them into the repository's or your "+
			"own skill directory for that agent and delete the key", path)
	}
	for i, h := range c.Hooks {
		if strings.TrimSpace(h.Run) == "" {
			return Config{}, fmt.Errorf("%s: hooks: entry %d has an empty run", path, i)
		}
		for _, ev := range h.Events {
			if !hooks.ValidEvent(ev) {
				return Config{}, fmt.Errorf("%s: hooks: entry %d names unknown event %q (known: %s)",
					path, i, ev, strings.Join(hooks.AllEvents, ", "))
			}
		}
	}
	return c, nil
}

// TriageOn reports whether a session's first request is triaged: unless
// the config says "off".
func (c Config) TriageOn() bool { return c.Triage != "off" }

// UserConfigPath returns the path to the user-level gummi config file:
// $XDG_CONFIG_HOME/gummi/config.yaml when XDG_CONFIG_HOME is set and
// non-empty, otherwise ~/.config/gummi/config.yaml. It returns an error only
// when neither XDG_CONFIG_HOME nor os.UserHomeDir() can produce a path.
func UserConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gummi", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving user config path: %w", err)
	}
	return filepath.Join(home, ".config", "gummi", "config.yaml"), nil
}

// LoadLayered loads the user-level and workspace config files and returns a
// merged Config plus a source map describing which file supplied each value.
// A missing user config is treated as an empty Config. The returned map has
// one entry per top-level field ("triage", "instructions", etc.).
// Scalar fields that are unset in both files use the
// literal "default". Instructions list both contributing paths when both
// files supply entries.
func LoadLayered(userPath, workspacePath string) (Config, map[string]string, error) {
	user, err := Load(userPath)
	if err != nil {
		return Config{}, nil, err
	}
	ws, err := Load(workspacePath)
	if err != nil {
		return Config{}, nil, err
	}
	merged, sources, err := merge(user, ws, userPath, workspacePath)
	if err != nil {
		return Config{}, nil, err
	}
	return merged, sources, nil
}

// merge applies the per-field layering rules and returns the merged Config
// alongside a source map for doctor to render. The workspace-only keys
// (name, curator) are an error in the user file.
func merge(user, ws Config, userPath, workspacePath string) (Config, map[string]string, error) {
	if user.Name != "" {
		return Config{}, nil, fmt.Errorf("%s: name is workspace-only and cannot be set in the user config", userPath)
	}
	if user.Curator != nil {
		return Config{}, nil, fmt.Errorf("%s: curator is workspace-only and cannot be set in the user config", userPath)
	}

	sources := map[string]string{}
	var merged Config
	merged.Curator = ws.Curator

	merged.Name = ws.Name
	if ws.Name != "" {
		sources["name"] = workspacePath
	} else {
		sources["name"] = "default"
	}

	if ws.Triage != "" {
		merged.Triage = ws.Triage
		sources["triage"] = workspacePath
	} else if user.Triage != "" {
		merged.Triage = user.Triage
		sources["triage"] = userPath
	} else {
		sources["triage"] = "default"
	}

	if ws.Codex != nil && ws.Codex.Sandbox != "" {
		merged.Codex = ws.Codex
		sources["codex.sandbox"] = workspacePath
	} else if user.Codex != nil && user.Codex.Sandbox != "" {
		merged.Codex = user.Codex
		sources["codex.sandbox"] = userPath
	} else {
		sources["codex.sandbox"] = "default"
	}

	if ws.Agent != nil {
		merged.Agent = ws.Agent
		sources["agent"] = workspacePath
	} else if user.Agent != nil {
		merged.Agent = user.Agent
		sources["agent"] = userPath
	} else {
		sources["agent"] = "default"
	}

	if ws.Transcribe != nil {
		merged.Transcribe = ws.Transcribe
		sources["transcribe"] = workspacePath
	} else if user.Transcribe != nil {
		merged.Transcribe = user.Transcribe
		sources["transcribe"] = userPath
	} else {
		sources["transcribe"] = "default"
	}

	merged.Swarm, sources["swarm"] = mergeSwarm(user.Swarm, ws.Swarm, userPath, workspacePath)

	merged.Instructions = make([]string, 0, len(user.Instructions)+len(ws.Instructions))
	merged.Instructions = append(merged.Instructions, user.Instructions...)
	merged.Instructions = append(merged.Instructions, ws.Instructions...)
	switch {
	case len(user.Instructions) > 0 && len(ws.Instructions) > 0:
		sources["instructions"] = userPath + "," + workspacePath
	case len(user.Instructions) > 0:
		sources["instructions"] = userPath
	case len(ws.Instructions) > 0:
		sources["instructions"] = workspacePath
	default:
		sources["instructions"] = "default"
	}

	// hooks layer like instructions: user entries then workspace entries,
	// both running — a personal notification script beside the workspace's
	// own pipeline is not a conflict to resolve but two hooks to run.
	merged.Hooks = make([]hooks.Hook, 0, len(user.Hooks)+len(ws.Hooks))
	merged.Hooks = append(merged.Hooks, user.Hooks...)
	merged.Hooks = append(merged.Hooks, ws.Hooks...)
	switch {
	case len(user.Hooks) > 0 && len(ws.Hooks) > 0:
		sources["hooks"] = userPath + "," + workspacePath
	case len(user.Hooks) > 0:
		sources["hooks"] = userPath
	case len(ws.Hooks) > 0:
		sources["hooks"] = workspacePath
	default:
		sources["hooks"] = "default"
	}

	return merged, sources, nil
}

// Template is the starter config.yaml written into a new workspace.
const Template = `# gummi configuration. See docs/CONFIGURATION.md.

# agent: — the backend and model a session starts on unless it picks
# another. The first-run setup writes it; GUMMI_AGENT and GUMMI_MODEL win
# over it. Absent, copilot runs on its own default model.
# agent:
#   backend: claude
#   model: claude-sonnet-5-5

# codex: — settings for the codex backend. sandbox is the codex sandbox mode
# gummi asks for: workspace-write (the default) keeps codex's shell and file
# writes inside the session's working directory with the network off;
# danger-full-access turns codex's sandbox off, for a gummi that already
# runs inside a container or VM. The workspace wins over the user config.
# codex:
#   sandbox: workspace-write

# instructions: — a list of absolute paths to extra instruction files that
# are appended to the workspace environment note, in user-then-workspace
# order. User-level instructions live at $XDG_CONFIG_HOME/gummi/config.yaml
# (falling back to ~/.config/gummi/config.yaml); workspace instructions live
# here. Every path must be absolute.
# instructions:
#   - /home/you/.config/gummi/instructions.md

# hooks: — scripts run when the workspace changes (the notification surface
# beside GUMMI_NOTIFY's bell/desktop). Each entry is a shell command line
# run via "sh -c" in the workspace root, with a JSON payload on stdin and
# GUMMI_EVENT/GUMMI_SESSION/GUMMI_WORKSPACE in the environment. The event is
# the shell's "$1": forward it (as below) if the script wants it as an
# argument — a line naming a script and nothing else passes it none.
# An entry without "events:" fires on every event; with it, only on the
# events named. Hooks are advisory: exit codes are the script's business,
# stdout goes nowhere, a slow script is killed after 15s, and none of it
# can fail a run — but failures and undelivered events are counted and
# reported in one line when the process exits. Event vocabulary:
# session.created, session.parked, question.waiting, budget.exhausted,
# session.failed.
# hooks:
#   - run: ~/bin/gummi-hook "$1"       # every event
#   - run: page-oncall.sh "$1"
#     events: [question.waiting, budget.exhausted]
`
