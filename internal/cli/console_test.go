package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/result"
	"github.com/nao1215/kago/internal/run"
	"github.com/nao1215/kago/internal/spec"
)

func TestProgressMarkers(t *testing.T) {
	results := []result.Result{{}, {Error: "changed"}, {Error: "crashed", Execution: true}}
	for _, tc := range []struct {
		color bool
		want  string
	}{
		{false, ".FE\n"},
		{true, cGreen + "." + cReset + cRed + "F" + cReset + cBold + cRed + "E" + cReset + "\n"},
	} {
		var out bytes.Buffer
		p := &progress{w: &output{w: &out}, color: tc.color}
		for _, r := range results {
			p.scenario(r)
		}
		p.done()
		if out.String() != tc.want {
			t.Fatalf("color %v: got %q want %q", tc.color, out.String(), tc.want)
		}
	}
	var none bytes.Buffer
	newProgress(&output{w: &none}).done()
	if none.Len() != 0 {
		t.Fatalf("no scenario printed %q", none.String())
	}
}

func TestProgressConcurrent(t *testing.T) {
	var out bytes.Buffer
	p := newProgress(&output{w: &out})
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { p.scenario(result.Result{}) })
	}
	wg.Wait()
	p.done()
	if out.String() != strings.Repeat(".", 50)+"\n" {
		t.Fatalf("got %q", out.String())
	}
}

func TestColorOff(t *testing.T) {
	if colorOn(&bytes.Buffer{}) {
		t.Fatal("a buffer is not a terminal")
	}
	t.Setenv("NO_COLOR", "1")
	if colorOn(nil) {
		t.Fatal("NO_COLOR must turn color off")
	}
}

func TestSummaryWording(t *testing.T) {
	ok, fail, crash := result.Result{}, result.Result{Error: "x"}, result.Result{Error: "x", Execution: true}
	for _, tc := range []struct {
		results []result.Result
		elapsed time.Duration
		want    string
	}{
		{[]result.Result{ok}, 753456 * time.Microsecond, "\nPASSED  1 scenario: 1 passed, 0 failed, 0 errored, 0 skipped (753ms)\n"},
		{[]result.Result{ok, ok}, 12345678 * time.Microsecond, "\nPASSED  2 scenarios: 2 passed, 0 failed, 0 errored, 0 skipped (12.346s)\n"},
		{[]result.Result{ok, fail, crash}, time.Second, "\nFAILED  3 scenarios: 1 passed, 1 failed, 1 errored, 0 skipped (1s)\n"},
		{[]result.Result{{SnapshotsUpdated: 1}}, 0, "\nPASSED  1 scenario: 1 passed, 0 failed, 0 errored, 0 skipped, 1 snapshot updated (0s)\n"},
		{[]result.Result{{SnapshotsUpdated: 2}, {SnapshotsUpdated: 1}}, 0, "\nPASSED  2 scenarios: 2 passed, 0 failed, 0 errored, 0 skipped, 3 snapshots updated (0s)\n"},
	} {
		var b strings.Builder
		writeSummary(&b, summary{elapsed: tc.elapsed}, tc.results)
		if b.String() != tc.want {
			t.Fatalf("got %q want %q", b.String(), tc.want)
		}
	}
	var b strings.Builder
	writeSummary(&b, summary{color: true}, []result.Result{fail})
	if !strings.HasPrefix(b.String(), "\n"+cRed+cBold+"FAILED"+cReset+"  1 scenario") {
		t.Fatalf("colored verdict %q", b.String())
	}
}

func TestFailureBlocks(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator), "trace")
	named := &spec.Spec{Suite: spec.Suite{Name: "demo"}}
	shot := spec.Step{Shot: &spec.Shot{Name: "state"}}
	key := "Return"
	for name, tc := range map[string]struct {
		suite  *spec.Spec
		result result.Result
		want   string
	}{
		"shot mismatch": {named, result.Result{Name: "pixels", Spec: "e2e/app.kago.yaml", Error: "state: 0.5% changed exceeds 0.1%", Steps: []result.Trace{
			{Step: spec.Step{Key: &key}},
			{Step: shot, Error: "state: 0.5% changed exceeds 0.1%", Approved: "pixels/state-approved.png", Actual: "pixels/state-actual.png", Diff: "pixels/state-diff.png"},
		}}, "\nFAILED: demo / pixels  (e2e/app.kago.yaml)\n  step 2 (shot): state: 0.5% changed exceeds 0.1%\n\nArtifacts:\n" +
			"  approved: " + filepath.Join(dir, "pixels/state-approved.png") + "\n" +
			"  actual: " + filepath.Join(dir, "pixels/state-actual.png") + "\n" +
			"  diff: " + filepath.Join(dir, "pixels/state-diff.png") + "\n"},
		"missing baseline": {named, result.Result{Name: "new", Spec: "a.kago.yaml", Error: "baseline state: missing", Steps: []result.Trace{
			{Step: shot, Error: "baseline state: missing", Actual: "new/state-actual.png"},
		}}, "\nFAILED: demo / new  (a.kago.yaml)\n  step 1 (shot): baseline state: missing\n\nArtifacts:\n  actual: " + filepath.Join(dir, "new/state-actual.png") + "\n"},
		"execution error with forced stop": {&spec.Spec{}, result.Result{Name: "launch", Spec: "a.kago.yaml", Execution: true, Error: "KGO5001: first\nsecond", Forced: "kago sent SIGTERM"},
			"\nERROR: launch  (a.kago.yaml)\n  KGO5001: first\n  second\n  forced stop: kago sent SIGTERM\n"},
		"step error": {named, result.Result{Name: "w", Spec: "a.kago.yaml", Execution: true, Error: "KGO5002: timed out", Steps: []result.Trace{
			{Step: spec.Step{Wait: &spec.Wait{}}, Error: "KGO5002: timed out"},
		}}, "\nERROR: demo / w  (a.kago.yaml)\n  step 1 (wait): KGO5002: timed out\n"},
		"passed with forced stop": {named, result.Result{Name: "ok", Spec: "a.kago.yaml", Forced: "kago sent SIGTERM"},
			"\nFORCED STOP: demo / ok  (a.kago.yaml)\n  kago sent SIGTERM\n"},
		"passed": {named, result.Result{Name: "ok", Spec: "a.kago.yaml"}, ""},
	} {
		var b strings.Builder
		writeDetail(&b, summary{dir: dir}, tc.suite, tc.result)
		if b.String() != tc.want {
			t.Fatalf("%s: got %q want %q", name, b.String(), tc.want)
		}
	}
}

func TestWriteReport(t *testing.T) {
	jobs := []run.Job{{Suite: &spec.Spec{Suite: spec.Suite{Name: "demo"}}}, {Suite: &spec.Spec{}}}
	results := []result.Result{{Name: "ok", Spec: "a.kago.yaml"}, {Name: "bad", Spec: "b.kago.yaml", Error: "changed"}}
	var out bytes.Buffer
	dir := filepath.Join(string(filepath.Separator), "trace")
	writeReport(&output{w: &out}, jobs, results, summary{dir: dir, elapsed: 2 * time.Second})
	want := "\nFAILED: bad  (b.kago.yaml)\n  changed\n\nFAILED  2 scenarios: 1 passed, 1 failed, 0 errored, 0 skipped (2s)\nTrace: " + filepath.Join(dir, "report.html") + "\n"
	if out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}
}

func TestStepKind(t *testing.T) {
	text := "hi"
	for want, step := range map[string]spec.Step{"resize": {Resize: []int{1, 1}}, "remember": {Remember: &spec.Remember{}}, "same_as": {SameAs: "first"}, "shot": {Shot: &spec.Shot{}}, "wait": {Wait: &spec.Wait{}}, "type": {Type: &text}, "exec": {Exec: &spec.Exec{}}, "restart": {Restart: &spec.Restart{}}, "burst": {Burst: []spec.Burst{{Type: &text}}}, "click": {Click: []spec.Coordinate{{Value: 1}, {Value: 2}}}, "step": {}} {
		if got := stepKind(step); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
}
