package hygiene

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/nao1215/kago/internal/spec"
)

// pairs is an ordered YAML flow mapping of keys to literal values.
type pairs [][2]string

func (p pairs) set(key, value string) pairs {
	out := pairs{}
	for _, kv := range p {
		if kv[0] != key {
			out = append(out, kv)
		}
	}
	return append(out, [2]string{key, value})
}

func (p pairs) String() string {
	items := make([]string, len(p))
	for i, kv := range p {
		items[i] = kv[0] + ": " + kv[1]
	}
	return "{" + strings.Join(items, ", ") + "}"
}

// has reports whether the pairs set key.
func (p pairs) has(key string) bool {
	for _, kv := range p {
		if kv[0] == key {
			return true
		}
	}
	return false
}

// bindingTemplate is a minimal spec whose fields satisfy every cross-field rule.
type bindingTemplate struct {
	top, app, scenario pairs
	step               string
}

// locator returns the decoded value of the scope a binding sample was written in.
type locator func(*spec.Spec) reflect.Value

// firstStep is the first step of the template's only scenario.
func firstStep(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Scenarios[0].Steps[0]).Elem() }

// bindingScopes writes key: value into one scope of the template and returns where that scope decodes to.
var bindingScopes = map[string]func(t *bindingTemplate, key, value string) locator{
	"Spec": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s).Elem() }
	},
	"Suite": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("suite", pairs{{"name", "s"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Suite).Elem() }
	},
	"App": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.App).Elem() }
	},
	"Idle": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("idle", pairs{{"file", "idle"}, {"timeout", "1h"}, {"stable_for", "1ns"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.App.Idle).Elem() }
	},
	"Quit": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("quit", pairs{{"file", "quit"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.App.Quit).Elem() }
	},
	"Fixture": func(t *bindingTemplate, key, value string) locator {
		t.app = t.app.set("fixtures", "["+pairs{{"path", "a"}}.set(key, value).String()+"]")
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.App.Fixtures[0]).Elem() }
	},
	"Settling": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.set(key, value).String())
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Settling).Elem() }
	},
	"Scenario": func(t *bindingTemplate, key, value string) locator {
		t.scenario = t.scenario.set(key, value)
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(&s.Scenarios[0]).Elem() }
	},
	"Step": func(t *bindingTemplate, key, value string) locator {
		// The settling deadline bounds a step's stable_for, as the other scopes' templates bound theirs.
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.String())
		t.step = pairs{{"click", "[1, 1]"}}.set(key, value).String()
		return firstStep
	},
	"RSSGrowth": func(t *bindingTemplate, key, value string) locator {
		t.scenario = t.scenario.set("assert", pairs{{"rss_growth", pairs{{"lte", "1.5"}, {"record", "r"}}.set(key, value).String()}}.String())
		record := "r"
		if key == "record" {
			record = value
		}
		t.step = pairs{{"repeat", pairs{{"count", "2"}, {"steps", "[" + pairs{{"key", "x"}, {"record", record}}.String() + "]"}}.String()}}.String()
		return func(s *spec.Spec) reflect.Value { return reflect.ValueOf(s.Scenarios[0].Assert.RSSGrowth).Elem() }
	},
	"Record": func(t *bindingTemplate, key, value string) locator {
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.String())
		t.step = pairs{{"click", "[1, 1]"}, {"record", pairs{{"name", "r"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Record").Elem() }
	},
	"Burst": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"burst", "[" + pairs{{"click", "[1, 1]"}}.set(key, value).String() + "]"}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Burst").Index(0) }
	},
	"Repeat": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"repeat", pairs{{"count", "1"}, {"steps", "[{key: x}]"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Repeat").Elem() }
	},
	"Wait": func(t *bindingTemplate, key, value string) locator {
		wait := pairs{{"pixels", "unchanged"}, {"stable_for", "1ns"}, {"timeout", "1h"}}
		if key == "equals" || key == "file" {
			wait = pairs{{"file", "ready"}, {"stable_for", "1ns"}, {"timeout", "1h"}}
		}
		t.step = pairs{{"wait", wait.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Wait").Elem() }
	},
	"Until": func(t *bindingTemplate, key, value string) locator {
		until := pairs{{"pixels", "unchanged"}, {"stable_for", "1ns"}, {"timeout", "1h"}}
		if key == "equals" || key == "file" {
			until = pairs{{"file", "ready"}, {"stable_for", "1ns"}, {"timeout", "1h"}}
		}
		t.top = t.top.set("settling", pairs{{"timeout", "1h"}, {"stable_for", "1ns"}}.String())
		t.step = pairs{{"click", "[1, 1]"}, {"record", pairs{{"name", "r"}, {"until", until.set(key, value).String()}}.String()}}.String()
		return func(s *spec.Spec) reflect.Value {
			return firstStep(s).FieldByName("Record").Elem().FieldByName("Until").Elem()
		}
	},
	"Exec": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"exec", pairs{{"command", "touch a"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Exec").Elem() }
	},
	"Clipboard": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"clipboard", pairs{}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Clipboard").Elem() }
	},
	"Remember": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"remember", pairs{{"name", "initial"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Remember").Elem() }
	},
	"Shot": func(t *bindingTemplate, key, value string) locator {
		t.step = pairs{{"shot", pairs{{"name", "initial"}}.set(key, value).String()}}.String()
		return func(s *spec.Spec) reflect.Value { return firstStep(s).FieldByName("Shot").Elem() }
	},
}

// bindingSpec writes key: value in one scope of a minimal spec whose other
// fields satisfy every cross-field rule, and returns where the scope decodes to.
func bindingSpec(scope, key, value string) (string, func(*spec.Spec) reflect.Value, bool) {
	write, ok := bindingScopes[scope]
	if !ok {
		return "", nil, false
	}
	t := bindingTemplate{top: pairs{{"version", "'1'"}}, app: pairs{{"command", "app"}, {"size", "[320, 240]"}}, scenario: pairs{{"name", "s"}}, step: pairs{{"key", "x"}}.String()}
	locate := write(&t, key, value)
	if !t.scenario.has("steps") {
		t.scenario = t.scenario.set("steps", "["+t.step+"]")
	}
	if !t.top.has("app") {
		t.top = t.top.set("app", t.app.String())
	}
	if !t.top.has("scenarios") {
		t.top = t.top.set("scenarios", "["+t.scenario.String()+"]")
	}
	return t.top.String(), locate, true
}

// checkBindingEquivalence parses every boundary sample of a reused key's kind in
// each scope binding it; acceptance and the decoded value must agree across scopes.
func checkBindingEquivalence(words []spec.Word, kinds []spec.Kind, parse func(string, []byte) (*spec.Spec, error)) []string {
	samples := map[string][]string{}
	for _, k := range kinds {
		samples[k.Name] = k.Samples
	}
	var issues []string
	for _, w := range words {
		if len(w.Bindings) < 2 {
			continue
		}
		if len(samples[w.Kind]) == 0 {
			issues = append(issues, fmt.Sprintf("%s: kind %s has no boundary samples", w.Key, w.Kind))
			continue
		}
		scopes := make([]string, 0, len(w.Bindings))
		for scope := range w.Bindings {
			scopes = append(scopes, scope)
		}
		sort.Strings(scopes)
		for _, sample := range samples[w.Kind] {
			if issue := compareBindings(w, scopes, sample, parse); issue != "" {
				issues = append(issues, issue)
			}
		}
	}
	return issues
}

// sampleWorkdir stands for the scenario workdir when path samples are resolved.
const sampleWorkdir = "/kago-sample-workdir"

// checkResolve requires every path sample a scope accepts while parsing to
// resolve at run time with its kind's resolver, so parsing never accepts a
// path that running must refuse.
func checkResolve(words []spec.Word, kinds []spec.Kind, parse func(string, []byte) (*spec.Spec, error)) []string {
	table := map[string]spec.Kind{}
	for _, k := range kinds {
		table[k.Name] = k
	}
	var issues []string
	for _, w := range words {
		k := table[w.Kind]
		if k.Resolve == nil {
			continue
		}
		for scope, field := range w.Bindings {
			for _, sample := range k.Samples {
				source, locate, ok := bindingSpec(scope, w.Key, sample)
				if !ok {
					issues = append(issues, fmt.Sprintf("%s: no binding template for scope %s", w.Key, scope))
					continue
				}
				suite, err := parse("binding.kago.yaml", []byte(source))
				if err != nil {
					continue
				}
				value := strings.ReplaceAll(locate(suite).FieldByName(field).String(), "${workdir}", sampleWorkdir)
				if _, err := k.Resolve(sampleWorkdir, value); err != nil {
					issues = append(issues, fmt.Sprintf("%s.%s accepts %s while parsing, but running refuses it: %v", scope, w.Key, sample, err))
				}
			}
		}
	}
	sort.Strings(issues)
	return issues
}

func compareBindings(w spec.Word, scopes []string, sample string, parse func(string, []byte) (*spec.Spec, error)) string {
	type outcome struct {
		accepted bool
		value    any
	}
	var first outcome
	for i, scope := range scopes {
		source, locate, ok := bindingSpec(scope, w.Key, sample)
		if !ok {
			return fmt.Sprintf("%s: no binding template for scope %s", w.Key, scope)
		}
		var got outcome
		if suite, err := parse("binding.kago.yaml", []byte(source)); err == nil {
			field := locate(suite).FieldByName(w.Bindings[scope])
			if field.Kind() == reflect.Pointer && !field.IsNil() {
				field = field.Elem()
			}
			got = outcome{true, field.Interface()}
		}
		if i == 0 {
			first = got
			continue
		}
		if got.accepted != first.accepted || !reflect.DeepEqual(got.value, first.value) {
			return fmt.Sprintf("%s: value %s is accepted=%t in %s but accepted=%t in %s", w.Key, sample, first.accepted, scopes[0], got.accepted, scope)
		}
	}
	return ""
}
