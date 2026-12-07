package hygiene

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
)

func TestAtagoSnapshot(t *testing.T) {
	snapshot, err := LoadAtago(repository(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range snapshot.Keys {
		if k.Key == "" || k.Scope == "" {
			t.Fatal("incomplete snapshot entry", k)
		}
	}
}

func TestAtagoAlignment(t *testing.T) {
	if issues := scanAtago(repository(t)); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
}

func TestAtagoKeysGuard(t *testing.T) {
	atago := AtagoVocabulary{Atago: "v0.0.0", Keys: []AtagoKey{{Key: "key", Scope: atagoCounterparts["key"], Meaning: "Named key: `enter`, `ctrl-a`, `ctrl-\\\\`."}}}
	plus := func(text string) ([]string, error) {
		if strings.Contains(text, "-") {
			return nil, fmt.Errorf("unknown key %q", text)
		}
		return strings.Split(text, "+"), nil
	}
	if issues := strings.Join(CheckAtagoKeys(atago, plus), "\n"); !strings.Contains(issues, `"ctrl-a"`) || strings.Contains(issues, `"enter"`) {
		t.Fatalf("'+'-joined chords not reported: %q", issues)
	}
	if issues := CheckAtagoKeys(atago, driver.ParseChord); len(issues) > 0 {
		t.Fatal("atago chords rejected", issues)
	}
	if issues := CheckAtagoKeys(AtagoVocabulary{Atago: "v0.0.0"}, driver.ParseChord); len(issues) != 1 {
		t.Fatal("missing atago key documentation accepted", issues)
	}
}

func TestAtagoAlignmentGuard(t *testing.T) {
	words := []engine.Word{
		{Key: "times", Kind: "clicks", Bindings: map[string]string{"Step": "Times"}},
		{Key: "size", Kind: "size", Bindings: map[string]string{"App": "Size"}},
	}
	atago := AtagoVocabulary{Atago: "v0.0.0", Keys: []AtagoKey{
		{Key: "times", Scope: "pty.session.send", Kind: "integer"},
		{Key: "size", Scope: "file", Kind: "integer"},
	}}
	kinds := engine.Kinds()
	for name, c := range map[string]struct {
		atago                                AtagoVocabulary
		counterparts, exceptions, behaviours map[string]string
		want                                 string
	}{
		"unlisted shared key":       {atago, map[string]string{"times": "pty.session.send"}, nil, nil, "size: atago v0.0.0 also declares it"},
		"different kind":            {AtagoVocabulary{Atago: "v0.0.0", Keys: []AtagoKey{{Key: "times", Scope: "pty.session.send", Kind: "string"}}}, map[string]string{"times": "pty.session.send"}, nil, nil, "kind integer differs"},
		"missing scope":             {atago, map[string]string{"times": "retry"}, map[string]string{"size": sizeReason}, nil, "declares no times in retry"},
		"empty reason":              {atago, map[string]string{"times": "pty.session.send"}, map[string]string{"size": " "}, nil, "without a reason"},
		"vague reason":              {atago, map[string]string{"times": "pty.session.send"}, map[string]string{"size": "kago-specific"}, nil, "must name what a GUI needs"},
		"stale exception":           {AtagoVocabulary{Atago: "v0.0.0", Keys: atago.Keys[:1]}, map[string]string{"times": "pty.session.send"}, map[string]string{"size": sizeReason}, nil, "does not declare"},
		"unknown kago key":          {atago, map[string]string{"times": "pty.session.send", "gone": "root"}, map[string]string{"size": sizeReason}, nil, "gone: listed for atago"},
		"listed twice":              {atago, map[string]string{"times": "pty.session.send", "size": "file"}, map[string]string{"size": sizeReason}, nil, "both as an atago counterpart"},
		"kago-only key":             {AtagoVocabulary{Atago: "v0.0.0", Keys: atago.Keys[:1]}, map[string]string{"times": "pty.session.send"}, nil, nil, "size: atago does not declare it; record in kagoOnly"},
		"vague behaviour":           {atago, map[string]string{"times": "pty.session.send"}, map[string]string{"size": sizeReason}, map[string]string{"times": "gui only"}, "times: the reason must name"},
		"behaviour of an exception": {atago, map[string]string{"times": "pty.session.send"}, map[string]string{"size": sizeReason}, map[string]string{"size": timesBehaviour}, "size: a behaviour is recorded only for an atago counterpart"},
		"stale behaviour":           {atago, map[string]string{"times": "pty.session.send"}, map[string]string{"size": sizeReason}, map[string]string{"gone": timesBehaviour}, "gone: listed for atago"},
	} {
		issues := strings.Join(CheckAtagoAlignment(words, kinds, c.atago, AtagoTables{Counterparts: c.counterparts, Exceptions: c.exceptions, Behaviours: c.behaviours}), "\n")
		if !strings.Contains(issues, c.want) {
			t.Errorf("%s: %q not reported in %q", name, c.want, issues)
		}
	}
	if issues := CheckAtagoAlignment(words, kinds, atago, AtagoTables{Counterparts: map[string]string{"times": "pty.session.send"}, Exceptions: map[string]string{"size": sizeReason}, Behaviours: map[string]string{"times": timesBehaviour}}); len(issues) > 0 {
		t.Fatal("aligned fixture rejected", issues)
	}
	short := AtagoVocabulary{Atago: "v0.0.0", Keys: atago.Keys[:1]}
	if issues := CheckAtagoAlignment(words, kinds, short, AtagoTables{Counterparts: map[string]string{"times": "pty.session.send"}, Only: map[string]string{"size": sizeReason}}); len(issues) > 0 {
		t.Fatal("kago-only key with a reason rejected", issues)
	}
	words[0].Meaning = "Clicks, as atago's send does."
	if issues := strings.Join(CheckAtagoAlignment(words, kinds, atago, AtagoTables{Counterparts: map[string]string{"times": "pty.session.send"}, Exceptions: map[string]string{"size": sizeReason}, Behaviours: map[string]string{"times": timesBehaviour}}), "\n"); !strings.Contains(issues, "the meaning names atago") {
		t.Fatal("meaning naming atago accepted", issues)
	}
	if CheckGolden(AtagoAlignment(engine.Vocabulary(), atago), []byte("changed")) == nil {
		t.Fatal("alignment drift accepted")
	}
}

// timesBehaviour is a specific reason for a behaviour kago adds to times in the fixtures.
const timesBehaviour = "a GUI double click must arrive within the toolkit's double-click interval, so kago sends both presses as one sequence"

// sizeReason is a specific reason for the size exception in the fixtures.
const sizeReason = "atago's size is a file length in bytes; kago's size is the window's client width and height"
