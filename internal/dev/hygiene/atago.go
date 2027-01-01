package hygiene

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/spec"
)

// AtagoSnapshotPath is the repository-relative snapshot of atago's vocabulary.
const AtagoSnapshotPath = "internal/dev/hygiene/testdata/atago-vocabulary.json"

// AtagoVocabulary is a snapshot of every key atago's JSON Schema declares.
type AtagoVocabulary struct {
	// Atago is the module version the snapshot was taken from.
	Atago string `json:"atago"`
	// Keys lists each declaration of a key, sorted by key and scope.
	Keys []AtagoKey `json:"keys"`
}

// AtagoKey is one declaration of a key in atago's schema.
type AtagoKey struct {
	// Key is the YAML spelling.
	Key string `json:"key"`
	// Scope is the schema definition and the property path that hold the key.
	Scope string `json:"scope"`
	// Kind is the JSON value class: string, integer, number, boolean, array or object.
	Kind string `json:"kind"`
	// Meaning is atago's description of the key.
	Meaning string `json:"meaning"`
}

// SnapshotAtago reads atago's JSON Schema into a sorted, duplicate-free vocabulary.
func SnapshotAtago(schema []byte, version string) (AtagoVocabulary, error) {
	var doc map[string]any
	if err := json.Unmarshal(schema, &doc); err != nil {
		return AtagoVocabulary{}, err
	}
	seen := map[AtagoKey]bool{}
	var keys []AtagoKey
	add := func(k AtagoKey) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	defs, err := object(doc, "$defs")
	if err != nil {
		return AtagoVocabulary{}, err
	}
	delete(doc, "$defs")
	walkSchema("root", doc, add)
	for name, def := range defs {
		walkSchema(name, def, add)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		return a.Kind+a.Meaning < b.Kind+b.Meaning
	})
	return AtagoVocabulary{Atago: version, Keys: keys}, nil
}

// object returns m[key] as an object: empty when the key is absent, an error
// when it holds another JSON value.
func object(m map[string]any, key string) (map[string]any, error) {
	raw, ok := m[key]
	if !ok {
		return map[string]any{}, nil
	}
	v, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("atago schema: %q is %T, want an object", key, raw)
	}
	return v, nil
}

// walkSchema records the properties of every object under node; nested property
// objects extend the scope path, while items and alternatives keep it.
func walkSchema(scope string, node any, add func(AtagoKey)) {
	switch v := node.(type) {
	case []any:
		for _, item := range v {
			walkSchema(scope, item, add)
		}
	case map[string]any:
		// A properties value that is not an object declares no keys.
		props, ok := v["properties"].(map[string]any)
		if !ok {
			props = nil
		}
		for key, prop := range props {
			// A boolean subschema (true) has no kind and no description.
			p, ok := prop.(map[string]any)
			if !ok {
				p = nil
			}
			meaning, ok := p["description"].(string)
			if !ok {
				meaning = ""
			}
			add(AtagoKey{Key: key, Scope: scope, Kind: schemaKind(p), Meaning: meaning})
			walkSchema(scope+"."+key, prop, add)
		}
		for name, child := range v {
			// "not" restates properties to exclude combinations; it declares no keys.
			if name != "properties" && name != "not" {
				walkSchema(scope, child, add)
			}
		}
	}
}

// schemaKind classifies a schema node by the JSON value it accepts; atago
// accepts numbers and booleans wherever it reads text, so those unions are strings.
func schemaKind(node map[string]any) string {
	if _, ok := node["$ref"]; ok {
		return "object"
	}
	if values, ok := node["enum"].([]any); ok && len(values) > 0 {
		return valueKind(values[0])
	}
	if value, ok := node["const"]; ok {
		return valueKind(value)
	}
	switch t := node["type"].(type) {
	case string:
		return t
	case []any:
		for _, item := range t {
			if item == "string" {
				return "string"
			}
		}
	}
	var alternatives []string
	for _, name := range []string{"oneOf", "anyOf"} {
		items, ok := node[name].([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				if k := schemaKind(m); k != "" && !in(alternatives, k) {
					alternatives = append(alternatives, k)
				}
			}
		}
	}
	sort.Strings(alternatives)
	return strings.Join(alternatives, "|")
}

func valueKind(value any) string {
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64:
		return "number"
	default:
		return ""
	}
}

func in(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// atagoCounterparts names, for each kago key atago also spells, the atago scope
// whose declaration has the same kind and the same meaning.
var atagoCounterparts = map[string]string{
	"version":    "root",
	"suite":      "root",
	"scenarios":  "root",
	"name":       "scenario",
	"steps":      "scenario",
	"command":    "service",
	"shell":      "service",
	"cwd":        "service",
	"env":        "service",
	"file":       "service.ready",
	"equals":     "streamMatchers",
	"path":       "fixture",
	"content":    "fixture",
	"from":       "fixture",
	"timeout":    "expectScreen",
	"repeat":     "pty.session",
	"count":      "pty.session.repeat",
	"key":        "pty.session.send",
	"times":      "pty.session.send",
	"button":     "pty.session.send.mouse",
	"mods":       "pty.session.send.mouse",
	"stable_for": "expectScreen",
	"delay":      "service.ready",
	"until":      "retry",
	"lte":        "jsonAssert",
}

// atagoExceptions lists kago keys that atago spells the same way with another
// kind or meaning, and why kago keeps its own.
var atagoExceptions = map[string]string{
	"resize": "atago changes terminal columns and rows with an object. kago sets the subject window's client size in logical pixels with the same pair as app.size",
	"size":   "atago's size is a file length in bytes; kago's size is the window's client [width, height]",
	"window": "atago's window is the observation period of an images assertion; kago's window selects the subject or the active client for one step",
	"text":   "atago's text is the content an assertion or a matcher reads; kago's text is what a clipboard step copies before the application pastes it",
	"image":  "atago's image is a picture an assertion inspects or the container a service runs; kago's image is a PNG file a clipboard step copies, as a browser's copied picture is",
	"files":  "atago's files are the parts of an HTTP form upload; kago's files are what a clipboard step copies as a file manager does, for the application to paste",
	"exec":   "atago's exec in a pty session and kago's exec step run one host command while the program keeps running, with command, shell and timeout and a 10s default; kago's runs in the scenario workdir with the application's environment, and its string form is the short form of the object, which kago's kind table classes as an object",
	"record": "atago's record is a string labelling the timing of one expect_screen wait, which its own condition completes; a GUI input has no output that completes it, so kago's record is also an object whose until names the completing condition, and the string form is its short form that measures through the input's automatic settling",
	"type":   "atago's type selects a runner or generator kind; kago's type types literal text, which atago writes with send (send also carries keys, pastes and mouse events that kago keeps as separate actions)",
	"click":  "atago's click names a CSS selector in a browser; kago's click is a client coordinate [x, y], because GUI applications have no DOM",
	"screen": "atago's screen asserts the rendered terminal text; kago's screen names an approved image to wait for",
	"wait":   "atago's signal.wait blocks until a signaled process exits; kago's wait is a step that waits for one condition (a fixed delay, unchanged pixels, an approved image or a file), which atago spreads over service.ready and expectScreen",
	"assert": "atago's step.assert checks the output of each step; kago's assert holds scenario-level, machine-independent checks such as rss_growth that are evaluated after all steps",
	"vars":   "atago's forall.vars names the generators of a property-based scenario's text inputs; kago's vars are integers for coordinates that differ between displays, because a window frame drawn by the compositor on one display and by the application on another moves the client content by its height",
}

// kagoOnly lists the kago keys atago does not declare, and why a GUI test needs them.
var kagoOnly = map[string]string{
	"app":          "atago starts a process per run step or service; a GUI scenario launches one application whose window every step addresses, so its command, environment, size and readiness form one object",
	"settling":     "atago reads text that is complete when a process exits or a matcher passes; a GUI repaints asynchronously after launch and every input, so kago waits until the pixels stop changing",
	"threshold":    "atago compares text exactly; rendered pixels differ by anti-aliasing and GPU rounding, so an image comparison needs a channel delta and a changed-pixel share",
	"window_title": "a terminal has one screen; a GUI application can map several top-level windows (splash, main, helper), so the window under test is chosen by its title",
	"quit":         "atago stops a service with a signal; a GUI application that saves state on close must be asked to quit, and rosier exits cleanly when kago creates a file",
	"fixtures":     "atago writes files with a fixture step before its run steps; kago launches the application before the first step, so files the application reads at startup are listed in app",
	"after_input":  "atago steps are synchronous; a GUI handles input asynchronously, so kago settles after every input by default and a step may turn that off",
	"masks":        "text has no regions; GUI frames contain clocks, carets and animations whose rectangles must be left out of waits and comparisons",
	"channel":      "the largest RGB channel difference still read as equal, for anti-aliasing and GPU rounding that exact text comparison never meets",
	"percent":      "the share of pixels that may differ beyond channel while a checkpoint still matches, for small rendering differences between runs",
	"output":       "atago matches the output of a command that ran to its end with stdout and stderr assertions; a GUI application keeps running, so kago waits for its output so far to match, as a file wait waits for a file",
	"clipboard":    "a terminal program receives a paste as input, which atago sends; a GUI application reads the clipboard itself, in one of several formats, so a scenario needs a step that puts text, a picture or files there",
	"restart":      "atago runs a command once per step and starts it again with the next run step; a GUI application keeps running through a scenario, so checking what it saves and restores needs a step that ends it and starts it again in the same workdir",
	"rss_growth":   "atago's max_rss bounds one process's absolute peak memory; a long-running GUI viewer can leak memory across repeated actions, which the ratio of the last to the first resident memory sample of one record shows on any machine",
	"idle":         "atago's service.ready gates only the start of the run steps; a GUI that reports being busy keeps working after input (rosier loads and decodes a picture off the event loop), so the probe also holds every input, which a busy application may drop or apply to the wrong state, and every shot, which must not capture a busy screen; it gates the whole run, so it is not named ready",
	"pixels":       "atago's expectScreen waits on terminal text; a GUI has no text to match after an input whose result is not approved yet, so a wait can select unchanged pixels, the same condition automatic settling observes",
	"move":         "atago sends terminal mouse events inside send; moving the GUI pointer changes hover state and is a step of its own, like click",
	"drag":         "a GUI drag presses a button at one point and releases it at another; terminal mouse events in atago's send have no press-move-release gesture",
	"wheel":        "GUI scrolling and zooming send wheel notches at a point; atago's terminal mouse events carry no notch count",
	"allow_blank":  "a uniform GUI capture usually means the window has not painted yet, so kago rejects it unless the checkpoint declares the blank frame intended; text output has no such state",
	"vars_from":    "terminal output has the same text on every system, so atago has no per-display values to share; GUI specs of one application share the coordinate offsets of each display, which one file beside the specs defines once for the whole suite",
	"remember":     "a GUI test can capture the current view as a reference even when its content varies between executions",
	"same_as":      "a GUI test can check that returning to a view restores its pixels by comparing two captures from one execution",
	"shot":         "atago snapshots text; a GUI checkpoint captures the window as a PNG and compares it with an approved image under masks and thresholds",
	"burst":        "atago's send writes its keys to a terminal in one go, and a terminal program reads them in order whenever it gets to them; kago settles after every GUI input, so input that reaches an application while it is still drawing, as a held key or fast typing does, needs a step that sends several inputs without settling between them",
}

// kagoBehaviors lists, for a key that keeps atago's kind and meaning, the
// behavior kago adds to it and why a GUI test needs that behavior.
var kagoBehaviors = map[string]string{
	"stable_for": "atago's expectScreen holds one wait; kago qualifies every wait condition but delay and the idle probe with it, and settles after every input, where one input can start a change that pauses longer than the suite's quiet interval (a debounced search, a hover menu), so an input step may set the quiet interval of its own settling instead of turning settling off and adding a separate wait",
	"until":      "atago's until ends a polling loop; kago's until ends the measurement of one input, and the condition must be observed after the input (a file written or read not holding, pixels changing, an approved image appearing), because a GUI can still show the state from before the input",
}

// atagoRelations records how each kago key relates to atago's vocabulary.
type atagoRelations struct {
	// Counterparts maps a key to the atago scope with the same kind and meaning.
	Counterparts map[string]string
	// Exceptions maps a key atago spells with another kind or meaning to the reason.
	Exceptions map[string]string
	// Only maps a key atago lacks to the reason a GUI test needs it.
	Only map[string]string
	// Behaviors maps a counterpart key to the behavior kago adds and its reason.
	Behaviors map[string]string
}

// atagoTables are the repository's tables.
var atagoTables = atagoRelations{Counterparts: atagoCounterparts, Exceptions: atagoExceptions, Only: kagoOnly, Behaviors: kagoBehaviors}

// vagueReasons are phrases that state a difference without its cause.
var vagueReasons = regexp.MustCompile(`(?i)kago[- ]specific|kago only|not in atago|specific to kago|gui only`)

// checkReason rejects an empty or vague reason for a difference from atago.
func checkReason(key, reason string) []string {
	switch {
	case strings.TrimSpace(reason) == "":
		return []string{key + ": difference from atago without a reason"}
	case len(reason) < 60 || vagueReasons.MatchString(reason):
		return []string{key + ": the reason must name what a GUI needs and why atago's key does not serve: " + reason}
	}
	return nil
}

// checkAtagoAlignment requires every key spelled by both tools to have an atago
// counterpart of the same kind or an exception with a reason, every other key
// a reason why atago's vocabulary does not cover it, every behavior kago adds
// to a counterpart a reason, and no meaning to name atago; it rejects stale entries.
func checkAtagoAlignment(words []spec.Word, kinds []spec.Kind, atago AtagoVocabulary, tables atagoRelations) []string {
	counterparts, exceptions, only := tables.Counterparts, tables.Exceptions, tables.Only
	jsonKind := map[string]string{}
	for _, k := range kinds {
		jsonKind[k.Name] = k.JSON
	}
	declared := map[string][]AtagoKey{}
	for _, k := range atago.Keys {
		declared[k.Key] = append(declared[k.Key], k)
	}
	var issues []string
	kago := map[string]bool{}
	for _, w := range words {
		kago[w.Key] = true
		if strings.Contains(strings.ToLower(w.Meaning), "atago") {
			issues = append(issues, w.Key+": the meaning names atago; keep the relation in atago.go")
		}
		scope, paired := counterparts[w.Key]
		reason, excepted := exceptions[w.Key]
		ownReason, own := only[w.Key]
		switch {
		case paired && excepted || paired && own || excepted && own:
			issues = append(issues, w.Key+": listed both as an atago counterpart and as an exception, or twice")
		case paired:
			issues = append(issues, checkCounterpart(w.Key, scope, jsonKind[w.Kind], declared[w.Key])...)
		case excepted:
			issues = append(issues, checkReason(w.Key, reason)...)
			if len(declared[w.Key]) == 0 {
				issues = append(issues, w.Key+": exception for a key atago "+atago.Atago+" does not declare")
			}
		case own:
			issues = append(issues, checkReason(w.Key, ownReason)...)
			if len(declared[w.Key]) > 0 {
				issues = append(issues, fmt.Sprintf("%s: atago %s declares it; record a counterpart or an exception instead", w.Key, atago.Atago))
			}
		case len(declared[w.Key]) > 0:
			issues = append(issues, fmt.Sprintf("%s: atago %s also declares it; add an atago counterpart or an exception with a reason", w.Key, atago.Atago))
		default:
			issues = append(issues, w.Key+": atago does not declare it; record in kagoOnly why a GUI test needs it")
		}
	}
	for _, table := range []map[string]string{counterparts, exceptions, only, tables.Behaviors} {
		for key := range table {
			if !kago[key] {
				issues = append(issues, key+": listed for atago but kago has no such key")
			}
		}
	}
	for key, reason := range tables.Behaviors {
		if _, paired := counterparts[key]; !paired && kago[key] {
			issues = append(issues, key+": a behavior is recorded only for an atago counterpart; write the difference into its exception or kago-only reason")
		}
		issues = append(issues, checkReason(key, reason)...)
	}
	sort.Strings(issues)
	return issues
}

func checkCounterpart(key, scope, kind string, declared []AtagoKey) []string {
	for _, k := range declared {
		if k.Scope != scope {
			continue
		}
		if k.Kind != kind {
			return []string{fmt.Sprintf("%s: kago kind %s differs from atago's %s in %s", key, kind, k.Kind, scope)}
		}
		return nil
	}
	return []string{fmt.Sprintf("%s: atago declares no %s in %s", key, key, scope)}
}

// loadAtago reads the committed snapshot of atago's vocabulary.
func loadAtago(root string) (AtagoVocabulary, error) {
	var snapshot AtagoVocabulary
	// #nosec G304 -- The snapshot path is fixed inside the repository being checked.
	data, err := os.ReadFile(filepath.Join(root, AtagoSnapshotPath))
	if err != nil {
		return snapshot, err
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshot, err
	}
	if snapshot.Atago == "" || len(snapshot.Keys) == 0 {
		return snapshot, fmt.Errorf("%s has no atago version or keys", AtagoSnapshotPath)
	}
	return snapshot, nil
}

func scanAtago(root string) []string {
	snapshot, err := loadAtago(root)
	if err != nil {
		return []string{err.Error()}
	}
	issues := checkAtagoAlignment(spec.Vocabulary(), spec.Kinds(), snapshot, atagoTables)
	issues = append(issues, checkAtagoKeys(snapshot, hostChord)...)
	// #nosec G304 -- The reviewed alignment is inside the repository being checked.
	got, err := os.ReadFile(filepath.Join(root, alignmentPath))
	var want []byte
	if err == nil {
		want, err = generated(root, alignmentPath)
	}
	if err == nil {
		err = checkGolden(want, got)
	}
	if err != nil {
		issues = append(issues, alignmentPath+": "+err.Error())
	}
	return issues
}

// alignmentPath is the reviewed listing of each kago key beside its atago counterpart or reason.
const alignmentPath = "schema/atago-alignment.txt"

// atagoAlignment lists every kago key with its meaning beside the atago
// counterpart's scope and meaning and any behavior kago adds, or the reason
// kago differs, so a change in either meaning shows up in review.
func atagoAlignment(words []spec.Word, atago AtagoVocabulary) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# kago key | kago meaning | atago %s counterpart, or why kago differs\n", atago.Atago)
	for _, w := range words {
		other := "kago only: " + kagoOnly[w.Key]
		if reason, ok := atagoExceptions[w.Key]; ok {
			other = "differs from atago: " + reason
		}
		if scope, ok := atagoCounterparts[w.Key]; ok {
			other = "atago " + scope + ": "
			for _, k := range atago.Keys {
				if k.Key == w.Key && k.Scope == scope {
					other += k.Meaning
					break
				}
			}
			if added, ok := kagoBehaviors[w.Key]; ok {
				other += " kago adds: " + added
			}
		}
		fmt.Fprintf(&b, "%s | %s | %s\n", w.Key, w.Meaning, other)
	}
	return []byte(b.String())
}

// backticked finds the key names atago's documentation quotes as code.
var backticked = regexp.MustCompile("`([^`]+)`")

// hostChord parses a key chord as kago does on this machine.
func hostChord(text string) ([]string, error) { return gui.ParseChord(text, runtime.GOOS) }

// checkAtagoKeys requires every key name atago documents for the counterpart of
// kago's key to parse as a kago chord, so a key written for atago's send means
// the same keys in kago.
func checkAtagoKeys(atago AtagoVocabulary, parse func(string) ([]string, error)) []string {
	scope := atagoCounterparts["key"]
	for _, k := range atago.Keys {
		if k.Key != "key" || k.Scope != scope {
			continue
		}
		var issues []string
		for _, match := range backticked.FindAllStringSubmatch(k.Meaning, -1) {
			// The meaning is Markdown, which doubles a literal backslash.
			name := strings.ReplaceAll(match[1], `\\`, `\`)
			if _, err := parse(name); err != nil {
				issues = append(issues, fmt.Sprintf("key: atago %s documents %q for send, which kago does not accept: %v", atago.Atago, name, err))
			}
		}
		return issues
	}
	return []string{fmt.Sprintf("key: atago %s documents no key in %s", atago.Atago, scope)}
}
