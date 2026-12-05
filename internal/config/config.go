// Package config loads .gummi/config.yaml — the workspace's gummi
// settings: the permission and sandbox modes, the default agent,
// environment probes, instructions, hooks, co-authors and the skill
// curator.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/morphis/gummi/internal/domain"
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
	// Permissions is "allow-all" (default) or "guarded" (DESIGN §4.4).
	Permissions string `yaml:"permissions"`
	// Agent is the backend and model a session starts on when neither the
	// person nor the agent that started it picked one. The first-run setup
	// writes it; absent, the engine's default backend runs on its own
	// default model.
	Agent *AgentDefault `yaml:"agent"`
	// Sandbox is the workspace-wide tool-coverage refusal: "enforce",
	// "warn", or "off". Empty means the built-in "warn". Only
	// "enforce" does anything; warn and off both let a run start. It does
	// NOT confine writes: what keeps a session's writes inside the
	// workspace is the backend's own file-tool policy (agent.WriteCage), and no
	// backend confines the shell at all. See DESIGN §4.4 for what each
	// layer actually guarantees.
	Sandbox string `yaml:"sandbox"`
	// Triage is whether a session minted from a sentence is named by a
	// cheap read of its first request before its agent hears it: "on" (the
	// default, empty) or "off". The read runs on the session's own model
	// and is charged to the session.
	Triage string `yaml:"triage"`
	// Env is the operator-configured environment prerequisite map. Each
	// entry names a prerequisite that may be referenced by [env: <name>]
	// tags in a verification plan; gummi probes each entry's Probe command
	// at Verify kickoff and in `gummi doctor`.
	Env map[string]EnvPrereq `yaml:"env"`
	// Instructions is a list of extra instruction-file paths that are
	// appended to the workspace environment session, in user-then-workspace
	// order. Every entry must be an absolute path; Load rejects relative or
	// empty entries so a path cannot silently walk out of the workspace.
	Instructions []string `yaml:"instructions"`
	// RemovedSkills catches the retired `skills:` key (skills.forward) so
	// Load can refuse it by name. Left unparsed, a config that forwarded
	// skills would load and its skills would silently stop arriving.
	// Sessions now see what each backend discovers itself (DESIGN §4.1a).
	RemovedSkills any `yaml:"skills"`
	// Checks supplied workspace-wide default checks to a workflow session's
	// check discovery. Nothing reads it since workflow sessions were retired;
	// it is still parsed so an existing config loads.
	Checks ChecksConfig `yaml:"checks"`
	// Hooks are the scripts run on workspace events (the notification surface
	// beside GUMMI_NOTIFY's bell/desktop). Each entry runs on every event,
	// or on the events its filter names; see internal/hooks for the
	// vocabulary and the advisory contract. User-level and workspace
	// entries both run — a personal pager beside a workspace's own
	// pipeline — in that order.
	Hooks []hooks.Hook `yaml:"hooks"`
	// CoAuthors are the people named in a Co-authored-by trailer on every
	// commit made in this workspace, each written "Name <email>": gummi
	// appends them to the commits it makes and tells a session's agent to end
	// its own with them. Empty means no trailer. A workspace list replaces
	// a user-level one.
	CoAuthors []string `yaml:"coauthors"`
	// Curator turns on the skill curator (DESIGN §23.4): the background
	// job that distils what sessions recorded into the workspace's skill
	// pack. Absent, nothing curates and nothing spends. Workspace-only.
	Curator *Curator `yaml:"curator"`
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

// ChecksConfig holds workspace-wide check settings.
type ChecksConfig struct {
	// Default is a list of checks used in place of scribe discovery.
	Default []domain.Check `yaml:"default"`
}

// EnvPrereq is one operator-configured environment prerequisite.
type EnvPrereq struct {
	// Probe is the shell command that decides whether the prerequisite is
	// present. It runs via `sh -c` in the session's worktree. A clean exit 0
	// means PRESENT; a clean non-zero exit (other than the shell's 126/127
	// "not executable"/"command not found" codes) means ABSENT.
	Probe string `yaml:"probe"`
	// Describe is a short human-readable description of the prerequisite,
	// included in kickoff reports and `gummi doctor` output.
	Describe string `yaml:"describe"`
}

// validateEnvName holds a name that may appear inside an [env: <name>] tag
// to what that tag can carry.
func validateEnvName(path, section, name string) error {
	if name == "" {
		return fmt.Errorf("%s: %s: entry has an empty name", path, section)
	}
	if strings.ContainsAny(name, "]") || strings.ContainsAny(name, " \t\n\r") {
		return fmt.Errorf("%s: %s: name %q contains a ']' or whitespace character", path, section, name)
	}
	return nil
}

// EnvProbes is every name a verification plan may cite with [env: <name>]
// and the command that probes it: the env prerequisites.
func (c Config) EnvProbes() map[string]EnvPrereq {
	out := make(map[string]EnvPrereq, len(c.Env))
	for k, v := range c.Env {
		out[k] = v
	}
	return out
}

// Load reads and parses config.yaml. A missing file yields the default
// (allow-all) config, not an error.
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
	if c.CoAuthors, err = ParseCoAuthors(c.CoAuthors); err != nil {
		return Config{}, fmt.Errorf("%s: coauthors: %w", path, err)
	}
	switch c.Permissions {
	case "", "allow-all", "guarded":
	default:
		return Config{}, fmt.Errorf("%s: permissions must be \"allow-all\" or \"guarded\", got %q", path, c.Permissions)
	}
	switch c.Sandbox {
	case "", "enforce", "warn", "off":
	default:
		return Config{}, fmt.Errorf("%s: sandbox must be \"enforce\", \"warn\", or \"off\", got %q", path, c.Sandbox)
	}
	switch c.Triage {
	case "", "on", "off":
	default:
		return Config{}, fmt.Errorf("%s: triage must be \"on\" or \"off\", got %q", path, c.Triage)
	}
	if err := CheckAgent(c.Agent); err != nil {
		return Config{}, fmt.Errorf("%s: agent: %w", path, err)
	}
	for name, p := range c.Env {
		if err := validateEnvName(path, "env", name); err != nil {
			return Config{}, err
		}
		if strings.TrimSpace(p.Probe) == "" {
			return Config{}, fmt.Errorf("%s: env: %q has an empty probe", path, name)
		}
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
	for i, ch := range c.Checks.Default {
		if strings.TrimSpace(ch.Cmd) == "" {
			return Config{}, fmt.Errorf("%s: checks.default: entry %d has an empty cmd", path, i)
		}
		if err := validateCheckTimeout(ch); err != nil {
			return Config{}, fmt.Errorf("%s: checks.default: entry %d: %w", path, i, err)
		}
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

// validateCheckTimeout mirrors the same validation in internal/spec so the
// config loader rejects per-check timeouts that would fail later parsing.
func validateCheckTimeout(c domain.Check) error {
	if c.Timeout == "" {
		return nil
	}
	d, err := time.ParseDuration(c.Timeout)
	if err != nil {
		return fmt.Errorf("check %q: invalid timeout %q: %w", c.Name, c.Timeout, err)
	}
	const maxCheckTimeout = 30 * time.Minute
	if d > maxCheckTimeout {
		return fmt.Errorf("check %q: timeout %s exceeds maximum %s", c.Name, d, maxCheckTimeout)
	}
	return nil
}

// Guarded reports whether the config selects guarded permission mode
// (agents' tool calls require approval). The default (empty or "allow-all")
// is not guarded.
func (c Config) Guarded() bool { return c.Permissions == "guarded" }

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
// one entry per top-level field: "permissions", "sandbox",
// "instructions", and "env.<name>" for each
// distinct env key. Scalar fields that are unset in both files use the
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

	if ws.Permissions != "" {
		merged.Permissions = ws.Permissions
		sources["permissions"] = workspacePath
	} else if user.Permissions != "" {
		merged.Permissions = user.Permissions
		sources["permissions"] = userPath
	} else {
		sources["permissions"] = "default"
	}

	if ws.Sandbox != "" {
		merged.Sandbox = ws.Sandbox
		sources["sandbox"] = workspacePath
	} else if user.Sandbox != "" {
		merged.Sandbox = user.Sandbox
		sources["sandbox"] = userPath
	} else {
		sources["sandbox"] = "default"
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

	if ws.Agent != nil {
		merged.Agent = ws.Agent
		sources["agent"] = workspacePath
	} else if user.Agent != nil {
		merged.Agent = user.Agent
		sources["agent"] = userPath
	} else {
		sources["agent"] = "default"
	}

	merged.Env = make(map[string]EnvPrereq, len(user.Env)+len(ws.Env))
	for k, v := range user.Env {
		merged.Env[k] = v
		sources["env."+k] = userPath
	}
	for k, v := range ws.Env {
		merged.Env[k] = v
		sources["env."+k] = workspacePath
	}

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

	// checks.default is layered like permissions/sandbox: a workspace list
	// takes precedence, and a user-level list is the fallback.
	if len(ws.Checks.Default) > 0 {
		merged.Checks.Default = ws.Checks.Default
		sources["checks.default"] = workspacePath
	} else if len(user.Checks.Default) > 0 {
		merged.Checks.Default = user.Checks.Default
		sources["checks.default"] = userPath
	} else {
		sources["checks.default"] = "default"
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

	// coauthors layer like permissions: a workspace list replaces a
	// user-level one, which is the fallback.
	if len(ws.CoAuthors) > 0 {
		merged.CoAuthors = ws.CoAuthors
		sources["coauthors"] = workspacePath
	} else if len(user.CoAuthors) > 0 {
		merged.CoAuthors = user.CoAuthors
		sources["coauthors"] = userPath
	} else {
		sources["coauthors"] = "default"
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

# permissions: allow-all (default) or guarded.
permissions: allow-all

# sandbox: enforce|warn|off — the tool-coverage guarantee a session is
# held to (default warn). enforce refuses to start a session on a backend
# without tool coverage; warn and off let it start anyway.
# sandbox: warn

# coauthors: — people named in a Co-authored-by trailer on every commit
# made in this workspace, each written "Name <email>". A commit-msg hook
# gummi names to git adds them to every commit made under the workspace. Unset means no trailer. The web page's settings write this key.
# coauthors:
#   - Ada Lovelace <ada@example.com>

# instructions: — a list of absolute paths to extra instruction files that
# are appended to the workspace environment session, in user-then-workspace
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
