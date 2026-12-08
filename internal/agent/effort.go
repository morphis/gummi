package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// DefaultEffortLevels is the fallback reasoning effort vocabulary offered when
// a backend supports effort (Capabilities.Effort) but has not published a
// per-model list for the selected model.
var DefaultEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// knownEffortLevels is the canonical vocabulary of reasoning effort levels
// understood across gummi's backends (ordered low to high). Backends may
// advertise a subset of these (or additional model-specific tokens) via
// ModelEffortCataloger.
var knownEffortLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// ErrEffortNeedsRestart is returned by EffortSetter.SetEffort when a live
// session cannot apply the requested effort change in-place (for example,
// resetting an effort override back to the model default on a backend whose
// RPC only accepts non-empty levels). The engine handles it by stopping the
// idle backend while keeping its ResumeID so the next turn resumes with the
// updated effort.
var ErrEffortNeedsRestart = errors.New("effort change requires restarting the backend session")

// EffortSetter is implemented by live sessions whose backend can change the
// model's reasoning effort mid-conversation without restarting the process.
type EffortSetter interface {
	SetEffort(ctx context.Context, effort string) error
}

// ModelEffortCataloger is implemented by agents that can report both the
// models they offer and the reasoning effort levels each model supports.
// A map entry whose slice is empty (and present in the map) indicates the
// model explicitly does not support configurable effort.
type ModelEffortCataloger interface {
	ModelEffortCatalog(ctx context.Context) (ids []string, efforts map[string][]string, err error)
}

// NormalizeEffort parses a user-supplied effort word (e.g. from /effort).
// Empty string and the reset aliases ("default", "auto", "clear", "reset")
// normalize to "" with isReset=true, meaning "use the model's default effort".
// Known canonical effort tokens normalize to lower-case. Any other value is
// accepted only if it appears in extra (such as a backend-advertised level for
// the selected model).
func NormalizeEffort(raw string, extra ...string) (effort string, isReset bool, err error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "default", "auto", "clear", "reset":
		return "", true, nil
	}
	if slices.Contains(knownEffortLevels, v) || slices.Contains(extra, v) {
		return v, false, nil
	}
	allowed := DefaultEffortLevels
	if len(extra) > 0 {
		allowed = extra
	}
	return "", false, fmt.Errorf("unknown effort %q (try %s, or default)", strings.TrimSpace(raw), strings.Join(allowed, ", "))
}

// CheckEffort validates a normalized effort value against a model's known
// supported effort levels. Empty effort (model default) is always valid.
// When known is false (catalog did not specify effort levels for this model),
// any normalized effort passes.
func CheckEffort(effort string, supported []string, known bool) error {
	if effort == "" || !known {
		return nil
	}
	if len(supported) == 0 {
		return errors.New("this model does not support configurable reasoning effort")
	}
	if !slices.Contains(supported, effort) {
		return fmt.Errorf("effort %q is not supported by this model (supported: %s, or default)", effort, strings.Join(supported, ", "))
	}
	return nil
}

// EffortLabel formats an effort value for human display: "default" when empty.
func EffortLabel(effort string) string {
	if strings.TrimSpace(effort) == "" {
		return "default"
	}
	return strings.TrimSpace(effort)
}

// ProbeModelCatalog runs the no-adapter catalog probe for backend, returning
// both its model ids and per-model supported effort levels where available.
// If a test rebound one of the legacy *ModelCatalog hooks without rebinding
// *ModelEffortCatalog, that rebound hook is honored.
func ProbeModelCatalog(ctx context.Context, backend, bin string) ([]string, map[string][]string, bool) {
	run := func(
		legacy, legacyDefault func(context.Context, string) ([]string, error),
		effort, effortDefault func(context.Context, string) ([]string, map[string][]string, error),
	) ([]string, map[string][]string, bool) {
		if reflect.ValueOf(effort).Pointer() == reflect.ValueOf(effortDefault).Pointer() &&
			reflect.ValueOf(legacy).Pointer() != reflect.ValueOf(legacyDefault).Pointer() {
			ids, err := legacy(ctx, bin)
			if err != nil || len(ids) == 0 {
				return nil, nil, false
			}
			return ids, nil, true
		}
		ids, efforts, err := effort(ctx, bin)
		if err != nil || len(ids) == 0 {
			return nil, nil, false
		}
		return ids, efforts, true
	}
	switch backend {
	case "opencode":
		return run(OpencodeModelCatalog, opencodeModelCatalog, OpencodeModelEffortCatalog, opencodeModelEffortCatalog)
	case "claude":
		return run(ClaudeModelCatalog, claudeModelCatalog, ClaudeModelEffortCatalog, claudeModelEffortCatalog)
	case "antigravity":
		return run(AntigravityModelCatalog, antigravityModelCatalog, AntigravityModelEffortCatalog, antigravityModelEffortCatalog)
	case "codex":
		return run(CodexModelCatalog, codexModelCatalog, CodexModelEffortCatalog, codexModelEffortCatalog)
	default:
		return nil, nil, false
	}
}
