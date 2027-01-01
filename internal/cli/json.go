package cli

import (
	"path/filepath"

	"github.com/nao1215/kago/internal/result"
)

// jsonSchemaVersion is atago's schema_version for the same document shape.
const jsonSchemaVersion = "1"

// jsonDocument is atago's --report json document.
type jsonDocument struct {
	// SchemaVersion is atago's document version.
	SchemaVersion string `json:"schema_version"`
	// Suites holds one entry per spec file.
	Suites []jsonSuite `json:"suites"`
	// SnapshotsUpdated counts the approved images kago snapshot update wrote.
	SnapshotsUpdated int `json:"snapshots_updated,omitempty"`
	// ArtifactsDir is the absolute directory the artifact paths are relative to.
	ArtifactsDir string `json:"artifacts_dir"`
}

// jsonSuite is one spec file's results.
type jsonSuite struct {
	// Suite is suite.name, empty when the spec has none.
	Suite string `json:"suite"`
	// SpecPath is the spec file with forward slashes.
	SpecPath string `json:"spec_path"`
	// Status is the worst scenario status.
	Status string `json:"status"`
	// DurationMS sums the scenario durations.
	DurationMS int64 `json:"duration_ms"`
	// Scenarios lists the scenarios in spec order.
	Scenarios []jsonScenario `json:"scenarios"`
	// Failures lists one entry per failed or errored scenario; never null.
	Failures []jsonFailure `json:"failures"`
}

// jsonScenario is one scenario's verdict and step timings.
type jsonScenario struct {
	// Steps lists the executed steps.
	Steps []jsonStep `json:"steps,omitempty"`
	// Name is the scenario name.
	Name string `json:"name"`
	// Status is passed, failed or error.
	Status string `json:"status"`
	// DurationMS is the scenario duration.
	DurationMS int64 `json:"duration_ms"`
	// ForcedStop says how kago had to signal the application.
	ForcedStop string `json:"forced_stop,omitempty"`
}

// jsonStep is one executed step's timing.
type jsonStep struct {
	// Index is the step's position in execution order, from 0.
	Index int `json:"index"`
	// Kind is the step's action key.
	Kind string `json:"kind"`
	// DurationMS is the step duration.
	DurationMS float64 `json:"duration_ms"`
}

// jsonFailure describes why a scenario failed or errored.
type jsonFailure struct {
	// Scenario is the scenario name.
	Scenario string `json:"scenario"`
	// Step is the failing step's kind, or scenario for a scenario-level assertion.
	Step string `json:"step"`
	// Index is the failing step's index in steps.
	Index *int `json:"index,omitempty"`
	// Error is the failure message.
	Error string `json:"error,omitempty"`
	// Code identifies a failure with a registered diagnostic.
	Code string `json:"code,omitempty"`
	// Artifacts lists the comparison evidence of the failing step.
	Artifacts []jsonArtifact `json:"artifacts,omitempty"`
	// ChangedPercent is the changed share of a failed shot.
	ChangedPercent *float64 `json:"changed_percent,omitempty"`
	// ThresholdPercent is the share that shot allowed.
	ThresholdPercent *float64 `json:"threshold_percent,omitempty"`
}

// jsonArtifact is one evidence file.
type jsonArtifact struct {
	// Role is approved, actual or diff.
	Role string `json:"role"`
	// Path is relative to artifacts_dir.
	Path string `json:"path"`
}

func buildJSON(suites []suiteResult, dir string, allowFlaky bool) jsonDocument {
	doc := jsonDocument{SchemaVersion: jsonSchemaVersion, Suites: make([]jsonSuite, 0, len(suites)), ArtifactsDir: filepath.ToSlash(dir)}
	for _, s := range suites {
		out := jsonSuite{Suite: s.label, SpecPath: s.path, Status: statusName(s.status()), DurationMS: s.duration().Milliseconds(), Scenarios: make([]jsonScenario, 0, len(s.results)), Failures: []jsonFailure{}}
		for _, r := range s.results {
			doc.SnapshotsUpdated += r.SnapshotsUpdated
			out.Scenarios = append(out.Scenarios, jsonScenario{Steps: stepTimings(r), Name: r.Name, Status: statusName(statusOf(r)), DurationMS: r.Duration.Milliseconds(), ForcedStop: r.Forced})
			// A flaky scenario is a failure unless --allow-flaky, so failures
			// agrees with the exit code.
			if st := statusOf(r); st != passed && (st != flaky || !allowFlaky) {
				out.Failures = append(out.Failures, failureOf(r))
			}
		}
		doc.Suites = append(doc.Suites, out)
	}
	return doc
}

func stepTimings(r result.Result) []jsonStep {
	var steps []jsonStep
	for i, t := range r.Steps {
		steps = append(steps, jsonStep{Index: i, Kind: stepKind(t.Step), DurationMS: float64(t.Duration) / 1e6})
	}
	return steps
}

// failureOf describes a failed or errored scenario by its failing step; a
// scenario-level assertion such as assert.rss_growth has none and is named "scenario".
func failureOf(r result.Result) jsonFailure {
	f := jsonFailure{Scenario: r.Name, Step: "scenario", Error: r.Error, Code: r.Code}
	if statusOf(r) == flaky && r.Error == "" {
		f.Error = "flaky: " + flakyMessage(r, false)
	}
	if f.Code == "" && statusOf(r) == errored {
		f.Code = diagCode.FindString(r.Error)
	}
	step, index := failingStep(r)
	if step == nil {
		return f
	}
	f.Step, f.Index = stepKind(step.Step), &index
	for _, e := range evidence(step) {
		f.Artifacts = append(f.Artifacts, jsonArtifact{Role: e.role, Path: filepath.ToSlash(e.path)})
	}
	f.ChangedPercent, f.ThresholdPercent = step.ChangedPercent, step.ThresholdPercent
	return f
}
