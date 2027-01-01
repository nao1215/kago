package spec

import (
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/gui"
)

// Defaults applied when a spec omits a value; the JSON Schema publishes the same constants.
const (
	defaultTimeout       = gui.DefaultOperationTimeout
	defaultSettleTimeout = 10 * time.Second
	defaultStableFor     = 100 * time.Millisecond
	defaultIdleTimeout   = 5 * time.Second
	defaultQuitTimeout   = 10 * time.Second
	defaultChannel       = 40
	defaultPercent       = 0.05
)

// defaults lists the schema default of each omitted key by scope.
var defaults = map[string]map[string]any{
	"App":       {"timeout": defaultTimeout, "shell": false},
	"Idle":      {"timeout": defaultIdleTimeout},
	"Quit":      {"timeout": defaultQuitTimeout},
	"Settling":  {"stable_for": defaultStableFor, "timeout": defaultSettleTimeout, "after_input": true},
	"Threshold": {"channel": defaultChannel, "percent": defaultPercent},
	"Step":      {"button": "left", "times": 1},
	"Shot":      {"allow_blank": false},
	"Remember":  {"allow_blank": false},
}

// Defaults returns the schema default of each omitted key, by scope and key.
func Defaults() map[string]map[string]any {
	out := map[string]map[string]any{}
	for scope, keys := range defaults {
		out[scope] = maps.Clone(keys)
	}
	return out
}

// PrivateHome lists the environment entries that point into the scenario
// workdir unless app.env sets them, and the directories kago creates for
// them, so the application neither reads nor changes the user's settings and
// parallel scenarios do not share state. The XDG directories take the places
// XDG gives them under HOME, so applications that ignore the variables agree.
var PrivateHome = privateHome(thisHost.goos)

// homeEntry is one environment entry of the private home.
type homeEntry struct {
	// Key is the environment entry.
	Key string
	// Dir is its directory, relative to the scenario workdir.
	Dir string
}

// privateHome is the private home on goos. Windows programs find the
// user's profile and settings through USERPROFILE, APPDATA and LOCALAPPDATA
// (Python's expanduser among them), so on Windows those point at the same
// home, where Windows keeps them under a profile. Elsewhere the AppData
// directories would only show up in the application's file dialogs.
func privateHome(goos string) []homeEntry {
	entries := []homeEntry{
		{"HOME", "home"},
		{"XDG_CONFIG_HOME", "home/.config"},
		{"XDG_DATA_HOME", "home/.local/share"},
		{"XDG_CACHE_HOME", "home/.cache"},
		{"XDG_STATE_HOME", "home/.local/state"},
	}
	if goos == "windows" {
		entries = append(entries,
			homeEntry{"USERPROFILE", "home"},
			homeEntry{"APPDATA", "home/AppData/Roaming"},
			homeEntry{"LOCALAPPDATA", "home/AppData/Local"},
		)
	}
	return entries
}

// PrivateHomeEnv is the environment of the private home under workdir,
// before app.env: the entries of PrivateHome and, on Windows, HOMEDRIVE and
// HOMEPATH, which split the home's path the way cmd.exe expects, as atago's
// sandbox_home does.
func PrivateHomeEnv(workdir string) map[string]string {
	return privateHomeEnv(thisHost.goos, workdir)
}

func privateHomeEnv(goos, workdir string) map[string]string {
	env := map[string]string{}
	for _, entry := range privateHome(goos) {
		env[entry.Key] = filepath.Join(workdir, entry.Dir)
	}
	if home := env["USERPROFILE"]; goos == "windows" && windowsAbsolute(home) {
		env["HOMEDRIVE"], env["HOMEPATH"] = home[:2], home[2:]
	}
	return env
}

// Settle is automatic settling with every default applied.
type Settle struct {
	// Quiet is the interval without unmasked pixel changes that ends settling.
	Quiet time.Duration
	// Timeout bounds settling.
	Timeout time.Duration
	// Masks excludes client rectangles from the comparison.
	Masks [][]int
	// AfterInput reports whether input is followed by settling.
	AfterInput bool
}

// Settle applies the settling defaults.
func (s Settling) Settle() Settle {
	return Settle{Quiet: s.StableFor.Or(defaultStableFor), Timeout: s.Timeout.Or(defaultSettleTimeout), Masks: s.Masks.Ints(), AfterInput: s.AfterInput == nil || *s.AfterInput}
}

// After reports whether the step's input is followed by automatic settling.
func (s Settle) After(step Step) bool {
	if step.AfterInput != nil {
		return *step.AfterInput
	}
	return s.AfterInput
}

// Of is the settling after the step's input: the step's stable_for replaces the quiet interval.
func (s Settle) Of(step Step) Settle {
	s.Quiet = step.StableFor.Or(s.Quiet)
	return s
}

// Settle is the visual condition of a pixels wait: without stable_for it
// holds for the quiet interval of the scenario's settling.
func (w Wait) Settle(settling Settle) Settle {
	return Settle{Quiet: w.StableFor.Or(settling.Quiet), Timeout: w.Timeout.Or(defaultSettleTimeout), Masks: w.Masks.Ints()}
}

// Hold is how long a file or screen wait's condition must hold.
func (w Wait) Hold() time.Duration { return w.StableFor.Or(0) }

// Probe is a file condition with every default applied: app.idle or a file
// wait. Only a regular file holds; an omitted equals accepts any non-empty
// content.
type Probe struct {
	// Scope names the key that declared the probe, app.idle or wait, for messages.
	Scope string
	// Path is the file the probe reads.
	Path string
	// Equals is the text the file must hold; nil accepts any non-empty content.
	Equals *string
	// Hold is how long the file must hold without interruption.
	Hold time.Duration
	// Timeout bounds the wait.
	Timeout time.Duration
}

// Probe is the file condition of app.idle.
func (i Idle) Probe() Probe {
	return Probe{Scope: "app.idle", Path: i.File, Equals: i.Equals, Hold: i.StableFor.Or(0), Timeout: i.Timeout.Or(defaultIdleTimeout)}
}

// Probe is the file condition of a file wait.
func (w Wait) Probe() Probe {
	return Probe{Scope: "wait", Path: w.File, Equals: w.Equals, Hold: w.Hold(), Timeout: w.Timeout.Or(defaultIdleTimeout)}
}

// Holds reports whether content satisfies the probe: equal to equals with
// CRLF read as LF and one trailing newline ignored, so an empty equals
// requires an empty file, or non-empty when equals was omitted.
func (p Probe) Holds(content string) bool {
	if p.Equals == nil {
		return content != ""
	}
	fold := func(s string) string { return strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	return fold(content) == fold(*p.Equals)
}

// Resolved is one scenario's effective launch, settling and readiness probe.
type Resolved struct {
	// App is the suite app with the scenario's keys written over it.
	App App
	// Timeout bounds each driver operation.
	Timeout time.Duration
	// Settling is the scenario's automatic settling.
	Settling Settle
	// Probe is app.idle, or nil without it.
	Probe *Probe
}

// ScreenDeadline bounds a screen wait.
func (w Wait) ScreenDeadline() time.Duration { return w.Timeout.Or(defaultSettleTimeout) }

// Deadline bounds the wait for the application's exit after kago created the quit file.
func (q Quit) Deadline() time.Duration { return q.Timeout.Or(defaultQuitTimeout) }

// Resolve applies scenario overrides and defaults; validation guarantees an
// app with a command and a size.
func (s *Spec) Resolve(scenario Scenario) Resolved {
	r := Resolved{App: overlay(s.App, scenario.App), Settling: overlay(s.Settling, scenario.Settling).Settle()}
	if r.App.Idle != nil && r.App.Idle.off {
		r.App.Idle = nil
	}
	if r.App.Quit != nil && r.App.Quit.off {
		r.App.Quit = nil
	}
	r.Timeout = r.App.Timeout.Or(defaultTimeout)
	if r.App.Idle != nil {
		p := r.App.Idle.Probe()
		r.Probe = &p
	}
	return r
}

// overlay returns base with every key the override wrote replaced: a written
// map merges over the suite's key by key, and a written list or object
// replaces the suite's whole value. Every overridable scalar is a pointer or
// a Duration, which cannot be written as zero, so a written empty string
// replaces the suite's value too.
func overlay[object App | Settling](base object, override *object) object {
	if override == nil {
		return base
	}
	out := reflect.ValueOf(&base).Elem()
	over := reflect.ValueOf(override).Elem()
	for i := range over.NumField() {
		field := over.Field(i)
		if field.IsZero() {
			continue
		}
		if field.Kind() == reflect.Map && !out.Field(i).IsNil() {
			merged := reflect.MakeMap(field.Type())
			for _, m := range []reflect.Value{out.Field(i), field} {
				for it := m.MapRange(); it.Next(); {
					merged.SetMapIndex(it.Key(), it.Value())
				}
			}
			field = merged
		}
		out.Field(i).Set(field)
	}
	return base
}

// Thresholds applies the suite and shot overrides to the default channel and percent.
func Thresholds(base, override Threshold) (int, float64) {
	channel, percent := defaultChannel, defaultPercent
	for _, t := range []Threshold{base, override} {
		if t.Channel != nil {
			channel = *t.Channel
		}
		if t.Percent != nil {
			percent = *t.Percent
		}
	}
	return channel, percent
}
