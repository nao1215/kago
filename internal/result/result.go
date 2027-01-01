// Package result holds the outcome of a run as report.json shows it: a
// scenario's result, the trace of its steps and the measurement of a
// recorded input. The engine fills them, the run folds the attempts of a
// scenario and the command line prints them.
package result

import (
	"time"

	"github.com/nao1215/kago/internal/spec"
)

// Result records one scenario's execution and classification.
type Result struct {
	// RSSEnd records process-tree resident bytes before cleanup.
	RSSEnd *uint64 `json:"rss_end_bytes,omitempty"`
	// Name identifies the scenario.
	Name string `json:"name"`
	// Spec identifies its source.
	Spec string `json:"spec"`
	// Steps contains the ordered trace.
	Steps []Trace `json:"steps"`
	// Error is empty on success.
	Error string `json:"error,omitempty"`
	// Code identifies the diagnostic of the scenario's primary failure.
	Code string `json:"code,omitempty"`
	// EarlierCodes maps earlier attempt numbers to their reported diagnostics.
	EarlierCodes map[int]string `json:"earlier_codes,omitempty"`
	// Execution distinguishes infrastructure errors from assertion failures.
	Execution bool `json:"execution_error,omitempty"`
	// Output marks an execution error of kago writing a screenshot or other
	// artifact, KGO5001, rather than of the application or display.
	Output bool `json:"output_error,omitempty"`
	// Duration measures the complete scenario in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Forced says how kago had to signal an application that did not exit when asked.
	Forced string `json:"forced_stop,omitempty"`
	// Attempts counts the runs of the scenario: more than 1 after
	// --retry-failed ran it again or with --repeat.
	Attempts int `json:"attempts,omitempty"`
	// Passes counts the runs that passed.
	Passes int `json:"passes,omitempty"`
	// Flaky reports a scenario that failed in some runs and passed in others.
	Flaky bool `json:"flaky,omitempty"`
	// EarlierRuns locates the trace directories of the runs before the
	// reported one, the last, relative to the artifacts directory.
	EarlierRuns []string `json:"earlier_runs,omitempty"`
	// SnapshotsUpdated counts the approved images kago snapshot update wrote.
	SnapshotsUpdated int `json:"snapshots_updated,omitempty"`
}

// Trace captures input, waiting and visual evidence for one step.
type Trace struct {
	// Measurement records a successful measured input before trace rendering.
	Measurement *Measurement `json:"measurement,omitempty"`
	// InputDuration measures driver input delivery separately from waiting.
	InputDuration time.Duration `json:"input_duration_ns,omitempty"`
	// WaitDuration measures the wait after an input operation.
	WaitDuration time.Duration `json:"wait_duration_ns,omitempty"`
	// CaptureDuration measures frame capture and trace image generation.
	CaptureDuration time.Duration `json:"capture_duration_ns,omitempty"`
	// DebugBefore locates the full frame preceding the action.
	DebugBefore string `json:"debug_before,omitempty"`
	// DebugAfter locates the full frame following the action.
	DebugAfter string `json:"debug_after,omitempty"`
	// BeforeState records optional driver state preceding the action.
	BeforeState map[string]any `json:"before_state,omitempty"`
	// AfterState records optional driver state following the action.
	AfterState map[string]any `json:"after_state,omitempty"`
	// Step is the authored action.
	Step spec.Step `json:"step"`
	// Reason identifies the wait contract.
	Reason string `json:"wait_reason,omitempty"`
	// Duration measures execution in nanoseconds.
	Duration time.Duration `json:"duration_ns"`
	// Before locates the preceding thumbnail.
	Before string `json:"before,omitempty"`
	// After locates the resulting thumbnail.
	After string `json:"after,omitempty"`
	// Actual locates a retained captured PNG.
	Actual string `json:"actual,omitempty"`
	// Reference locates the actual image a same_as compared against.
	Reference string `json:"reference,omitempty"`
	// Approved locates a copy of the approved PNG on failure.
	Approved string `json:"approved,omitempty"`
	// Diff locates a magenta difference PNG.
	Diff string `json:"diff,omitempty"`
	// ChangedPercent is the changed share of unmasked pixels in a failed comparison.
	ChangedPercent *float64 `json:"changed_percent,omitempty"`
	// ThresholdPercent is the share that comparison allowed.
	ThresholdPercent *float64 `json:"threshold_percent,omitempty"`
	// Error describes a failed step.
	Error string `json:"error,omitempty"`
	// Flight locates the flight recording of a failed step: the driver
	// calls, change notifications and changed frames since the step before.
	Flight string `json:"flight,omitempty"`
}

// Measurement is one successful input's latency and process-tree RSS sample.
type Measurement struct {
	// Sample is the one-based occurrence of this metric within its scenario.
	Sample int `json:"sample"`
	// Name is the fully qualified metric name.
	Name string `json:"name"`
	// Duration ends at observed completion, excluding quiet and ready hold intervals.
	Duration time.Duration `json:"duration_ns"`
	// RSS is the sum of resident bytes over the launched process tree, not PSS.
	RSS uint64 `json:"rss_bytes"`
}
