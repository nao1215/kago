package spec

import (
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/driver"
)

// Defaults applied when a spec omits a value; the JSON Schema publishes the same constants.
const (
	defaultTimeout       = driver.DefaultOperationTimeout
	defaultSettleTimeout = 10 * time.Second
	defaultStableFor     = 100 * time.Millisecond
	defaultReadyTimeout  = 5 * time.Second
	defaultQuitTimeout   = 10 * time.Second
	defaultChannel       = 40
	defaultPercent       = 0.05
)

// defaults lists the schema default of each omitted key by scope.
var defaults = map[string]map[string]any{
	"App":       {"timeout": defaultTimeout, "shell": false},
	"Ready":     {"timeout": defaultReadyTimeout},
	"Quit":      {"timeout": defaultQuitTimeout},
	"Settling":  {"stable_for": defaultStableFor, "timeout": defaultSettleTimeout, "after_input": true},
	"Threshold": {"channel": defaultChannel, "percent": defaultPercent},
	"Step":      {"button": "left", "times": 1},
	"Shot":      {"allow_blank": false},
}

// Defaults returns the schema default of each omitted key, by scope and key.
func Defaults() map[string]map[string]any {
	out := map[string]map[string]any{}
	for scope, keys := range defaults {
		out[scope] = maps.Clone(keys)
	}
	return out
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
	return Settle{Quiet: s.StableFor.Or(defaultStableFor), Timeout: s.Timeout.Or(defaultSettleTimeout), Masks: s.Masks, AfterInput: s.AfterInput == nil || *s.AfterInput}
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

// Settle is the visual condition of a stable wait.
func (w Wait) Settle() Settle {
	return Settle{Quiet: w.StableFor.Or(defaultStableFor), Timeout: w.Timeout.Or(defaultSettleTimeout), Masks: w.Masks}
}

// Probe is a file condition with every default applied: app.ready or a file
// wait. An omitted equals accepts any non-empty content.
type Probe struct {
	// Scope names the key that declared the probe, app.ready or wait, for messages.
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

// Probe is the file condition of app.ready.
func (r Ready) Probe() Probe {
	return Probe{Scope: "app.ready", Path: r.File, Equals: r.Equals, Hold: r.StableFor.Or(0), Timeout: r.Timeout.Or(defaultReadyTimeout)}
}

// Probe is the file condition of a file wait.
func (w Wait) Probe() Probe {
	return Probe{Scope: "wait", Path: w.File, Equals: w.Equals, Hold: w.StableFor.Or(0), Timeout: w.Timeout.Or(defaultReadyTimeout)}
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
	// Probe is app.ready, or nil without it.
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
	r.Timeout = r.App.Timeout.Or(defaultTimeout)
	if r.App.Ready != nil {
		p := r.App.Ready.Probe()
		r.Probe = &p
	}
	return r
}

// overlay returns base with every key the override wrote replaced; a written
// list, map or object replaces the suite's whole value. Every overridable
// scalar is a pointer or a Duration, which cannot be written as zero, so a
// written empty string replaces the suite's value too.
func overlay[object App | Settling](base object, override *object) object {
	if override == nil {
		return base
	}
	out := reflect.ValueOf(&base).Elem()
	over := reflect.ValueOf(override).Elem()
	for i := range over.NumField() {
		if !over.Field(i).IsZero() {
			out.Field(i).Set(over.Field(i))
		}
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
