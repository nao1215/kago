package hygiene

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/engine"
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
	defs, _ := doc["$defs"].(map[string]any)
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

// walkSchema records the properties of every object under node; nested property
// objects extend the scope path, while items and alternatives keep it.
func walkSchema(scope string, node any, add func(AtagoKey)) {
	switch v := node.(type) {
	case []any:
		for _, item := range v {
			walkSchema(scope, item, add)
		}
	case map[string]any:
		props, _ := v["properties"].(map[string]any)
		for key, prop := range props {
			p, _ := prop.(map[string]any)
			meaning, _ := p["description"].(string)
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
		items, _ := node[name].([]any)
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
	"env":        "run",
	"timeout":    "expectScreen",
	"assert":     "step",
	"repeat":     "pty.session",
	"count":      "pty.session.repeat",
	"key":        "pty.session.send",
	"times":      "pty.session.send",
	"button":     "pty.session.send.mouse",
	"mods":       "pty.session.send.mouse",
	"stable_for": "expectScreen",
	"delay":      "service.ready",
	"file":       "service.ready",
	"wait":       "signal",
}

// atagoExceptions lists kago keys that atago spells the same way with another
// kind or meaning, and why kago keeps its own.
var atagoExceptions = map[string]string{
	"command": "atago tokenizes command into a program and its arguments (or runs it through a shell); kago runs command as one executable path and takes arguments from args, so paths with spaces need no quoting",
	"cwd":     "atago resolves cwd against the scenario workdir; kago resolves it against the spec directory, because third-party specs launch scripts that sit beside the spec, and {{work}} names the work directory",
	"size":    "atago's size is a file length in bytes; kago's size is the window's client [width, height]",
	"signal":  "atago's signal sends a POSIX signal to a service; kago's signal is the readiness file the application writes (atago's service.ready.file)",
	"ready":   "atago's ready defines a service's readiness probe; kago's ready is the wait condition that checks app.signal again",
	"files":   "atago's files lists multipart uploads of an http step; kago's files seeds the work directory with text, which atago does with fixture steps",
	"value":   "atago's value matches or types a browser value; kago's value is the text the readiness file must hold",
	"window":  "atago's window is the observation period of an images assertion; kago's window selects the subject or the active client for one step",
	"measure": "atago's measure picks a geometry unit; kago's measure names a latency and memory metric",
	"type":    "atago's type selects a runner or generator kind; kago's type types literal text, which atago writes with send (send also carries keys, pastes and mouse events that kago keeps as separate actions)",
	"click":   "atago's click names a CSS selector in a browser; kago's click is a client coordinate [x, y], because GUI applications have no DOM",
	"screen":  "atago's screen asserts the rendered terminal text; kago's screen names an approved image to wait for",
	"after":   "atago's after places an image region; kago's after names the repeated measurement an rss_growth assertion reads",
}

// CheckAtagoAlignment requires every key spelled by both tools to have an atago
// counterpart of the same kind, or an exception with a reason, and rejects stale entries.
func CheckAtagoAlignment(words []engine.Word, kinds []engine.Kind, atago AtagoVocabulary, counterparts, exceptions map[string]string) []string {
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
		scope, paired := counterparts[w.Key]
		reason, excepted := exceptions[w.Key]
		switch {
		case paired && excepted:
			issues = append(issues, w.Key+": listed both as an atago counterpart and as an exception")
		case paired:
			issues = append(issues, checkCounterpart(w.Key, scope, jsonKind[w.Kind], declared[w.Key])...)
		case excepted:
			if strings.TrimSpace(reason) == "" {
				issues = append(issues, w.Key+": exception without a reason")
			}
			if len(declared[w.Key]) == 0 {
				issues = append(issues, w.Key+": exception for a key atago "+atago.Atago+" does not declare")
			}
		case len(declared[w.Key]) > 0:
			issues = append(issues, fmt.Sprintf("%s: atago %s also declares it; add an atago counterpart or an exception with a reason", w.Key, atago.Atago))
		}
	}
	for _, table := range []map[string]string{counterparts, exceptions} {
		for key := range table {
			if !kago[key] {
				issues = append(issues, key+": listed for atago but kago has no such key")
			}
		}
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

// LoadAtago reads the committed snapshot of atago's vocabulary.
func LoadAtago(root string) (AtagoVocabulary, error) {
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
	snapshot, err := LoadAtago(root)
	if err != nil {
		return []string{err.Error()}
	}
	issues := CheckAtagoAlignment(engine.Vocabulary(), engine.Kinds(), snapshot, atagoCounterparts, atagoExceptions)
	return append(issues, CheckAtagoKeys(snapshot, driver.ParseChord)...)
}

// backticked finds the key names atago's documentation quotes as code.
var backticked = regexp.MustCompile("`([^`]+)`")

// CheckAtagoKeys requires every key name atago documents for the counterpart of
// kago's key to parse as a kago chord, so a key written for atago's send means
// the same keys in kago.
func CheckAtagoKeys(atago AtagoVocabulary, parse func(string) ([]string, error)) []string {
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
