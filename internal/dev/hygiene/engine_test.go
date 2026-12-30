package hygiene

import (
	"testing"
	"testing/fstest"

	"github.com/nao1215/kago/internal/spec"
)

func TestEngineDefaults(t *testing.T) { rule(t, "K017") }

func TestEngineDefaultsGuard(t *testing.T) {
	guard(t, "K017", "internal/engine/engine.go", "package engine\nimport clock \"time\"\nfunc f() clock.Duration { return 30 * clock.Second }")
	if len(checkBoundDefaults(spec.Vocabulary(), map[string]map[string]any{"Stability": {"timeout": 1}})) == 0 {
		t.Fatal("default of an unbound scope accepted")
	}
	if len(checkBoundDefaults(spec.Vocabulary(), map[string]map[string]any{"Wait": {"after": 1}})) == 0 {
		t.Fatal("default of an unbound key accepted")
	}
}

func TestAtomicOutput(t *testing.T) { rule(t, "K018") }

func TestAtomicOutputGuard(t *testing.T) {
	guard(t, "K018", "internal/engine/report.go", "package engine\nimport \"os\"\nfunc save(p string) error { return os.WriteFile(p, nil, 0600) }")
	guard(t, "K018", "internal/engine/launch.go", "package engine\nimport \"os\"\nfunc openRegular(p string) { _, _ = os.OpenFile(p, os.O_RDWR, 0) }")
	guard(t, "K018", "internal/engine/files.go", "package engine\nimport \"os\"\nfunc writeFile(p string) { _, _ = os.CreateTemp(p, \"\") }")
	guard(t, "K018", "internal/engine/files.go", "package engine\nimport \"os\"\nfunc openRegular(p string) { _, _ = os.OpenFile(p, os.O_RDONLY, 0) }")
	if got := check(t.TempDir(), "internal/fsutil/write.go", []byte("package fsutil\nimport \"os\"\nfunc WriteFile(p string) { _, _ = os.CreateTemp(p, \"\") }")); len(got["K018"]) != 0 {
		t.Fatal("K018 rejected the atomic writer in fsutil", got["K018"])
	}
}

func TestRegularOpen(t *testing.T) { rule(t, "K044") }

func TestRegularOpenGuard(t *testing.T) {
	guard(t, "K044", "internal/spec/spec.go", "package spec\nimport (\"os\"; \"syscall\")\nfunc open(p string) { _, _ = os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0) }")
	if got := check(t.TempDir(), regularOpenDir+"fsutil.go", []byte("package fsutil\nimport (\"os\"; \"syscall\")\nfunc open(p string) { _, _ = os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0) }")); len(got["K044"]) != 0 {
		t.Fatal("K044 rejected the open in fsutil", got["K044"])
	}
}

func TestValueRules(t *testing.T) { rule(t, "K020") }

func TestValueRulesGuard(t *testing.T) {
	for _, body := range []string{"s.Times > 2", "s.Repeat.Count >= 1001", "s.Window != \"active\"", "a.Size[0] < -1"} {
		guard(t, "K020", "internal/spec/validate.go", "package spec\nfunc validateStep(s Step, a App) bool { return "+body+" }")
	}
}

func TestWaitCondition(t *testing.T) { rule(t, "K028") }

func TestWaitConditionGuard(t *testing.T) {
	guard(t, "K028", "internal/engine/measurement.go", "package engine\nfunc (e *execution) measurementEnd(w spec.Wait) bool { if w.Screen != \"\" { return true }; return w.Condition() == spec.ConditionFile }")
	guard(t, "K028", "internal/engine/engine.go", "package engine\nfunc (e *execution) wait(w spec.Wait) error { return nil }")
	guard(t, "K028", "internal/engine/engine.go", "package engine\nfunc pick(w Wait) int { switch { case !w.Delay.IsZero(): return 1 }; return 0 }")
	guard(t, "K028", "internal/spec/spec.go", "package spec\nfunc validate(w Wait) bool { if w.File != \"\" { return true }; return false }")
	guard(t, "K028", "internal/engine/idle.go", "package engine\nfunc (e *execution) settle(w spec.Wait) bool { if w.Output != \"\" { return true }; return w.Condition() == spec.ConditionFile }")
}

func TestExpansionTable(t *testing.T) { rule(t, "K030") }

func TestExpansionTableGuard(t *testing.T) {
	words := []spec.Word{{Key: "type", Expands: true}, {Key: "name"}}
	for name, source := range map[string]string{
		"unexpanded":  "package engine\nfunc (e *execution) run() {}",
		"unmarked":    "package engine\nfunc (e *execution) run(s Step) { e.expandField(\"type\", *s.Type); e.expandField(\"name\", s.Name) }",
		"direct":      "package engine\nfunc (e *execution) run(s Step) { e.expandField(\"type\", *s.Type); e.vars.Expand(s.Name) }",
		"non-literal": "package engine\nfunc (e *execution) run(s Step, k string) { e.expandField(\"type\", *s.Type); e.expandField(k, s.Name) }",
	} {
		if len(checkExpansionTable(words, fstest.MapFS{"engine.go": {Data: []byte(source)}})) == 0 {
			t.Error("accepted", name)
		}
	}
}
func TestOutputQuote(t *testing.T) { rule(t, "K039") }
func TestOutputQuoteGuard(t *testing.T) {
	guard(t, "K039", "internal/driver/macos/window_darwin.go", "package macos\nfunc f(s *session) error { return fmt.Errorf(\"output: %s\", s.appLog.String()) }")
}
func TestStepWalk(t *testing.T) { rule(t, "K038") }
func TestStepWalkGuard(t *testing.T) {
	guard(t, "K038", "internal/dev/hygiene/shots.go", "package hygiene\nfunc walk(s spec.Step) []spec.Step { return s.Repeat.Steps }")
	guard(t, "K038", "internal/cli/console.go", "package cli\nfunc input(s spec.Step) bool { return s.Key != nil || s.Click != nil }")
}

func TestEngineCapture(t *testing.T) { rule(t, "K048") }
func TestEngineCaptureGuard(t *testing.T) {
	direct := "package engine\nfunc (e *execution) f(ctx context.Context) { e.device.Capture(ctx) }\n"
	guard(t, "K048", "internal/engine/shot.go", direct)
	guard(t, "K048", "internal/engine/wait.go", "package engine\nfunc (e *execution) f() any { return frameWatch{capture: e.device.Capture} }\n")
	for _, path := range []string{"internal/engine/frames.go", "internal/engine/shot_test.go", "internal/flight/flight.go"} {
		if got := check(t.TempDir(), path, []byte(direct)); len(got["K048"]) != 0 {
			t.Fatal("K048 rejected", path, got["K048"])
		}
	}
	through := "package engine\nfunc (e *execution) f(ctx context.Context) { e.capture(ctx) }\n"
	if got := check(t.TempDir(), "internal/engine/shot.go", []byte(through)); len(got["K048"]) != 0 {
		t.Fatal("K048 rejected a capture through execution.capture", got["K048"])
	}
}
