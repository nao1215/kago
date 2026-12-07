package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/mattn/go-shellwords"
)

// varRef matches atago's variable references: an optional escaping `$`
// (group 1) and a `${name}` or `${env:NAME}` reference (group 2). `$${name}`
// is the literal text `${name}`; a `$` not followed by `{name}` is left alone.
var varRef = regexp.MustCompile(`(\$?)\$\{((?:env:)?[a-zA-Z_][a-zA-Z0-9_]*(?:\.[a-zA-Z0-9_]+)*)\}`)

// envPrefix marks a reference resolved from kago's own environment.
const envPrefix = "env:"

// The built-in variables every scenario defines, spelled as atago spells them.
const (
	// builtinWorkdir is the scenario's isolated temporary directory.
	builtinWorkdir = "workdir"
	// builtinSpecdir is the absolute directory of the spec file.
	builtinSpecdir = "specdir"
	// builtinScenario is the scenario name.
	builtinScenario = "scenario"
)

// builtins lists every built-in variable name, sorted, for diagnostics.
var builtins = []string{builtinScenario, builtinSpecdir, builtinWorkdir}

// variables resolves ${name} references for one scenario. Expansion is a
// single pass, as in atago: a substituted value is never expanded again.
type variables map[string]string

// newVariables defines the built-in variables of one scenario.
func newVariables(workdir, specPath, scenario string) variables {
	specdir, err := filepath.Abs(filepath.Dir(specPath))
	if err != nil {
		specdir = filepath.Dir(specPath)
	}
	return variables{builtinWorkdir: workdir, builtinSpecdir: specdir, builtinScenario: scenario}
}

// resolve looks up one reference: an env: name reads the environment, set but
// empty expanding to "", and any other name reads the built-in variables.
func (v variables) resolve(name string) (string, bool) {
	if env, ok := strings.CutPrefix(name, envPrefix); ok {
		return os.LookupEnv(env)
	}
	value, ok := v[name]
	return value, ok
}

// expand replaces resolvable references and unescapes $${name}; unresolved
// references stay verbatim, as atago leaves them.
func (v variables) expand(in string) string {
	return varRef.ReplaceAllStringFunc(in, func(m string) string {
		sub := varRef.FindStringSubmatch(m)
		if sub[1] != "" {
			return "${" + sub[2] + "}"
		}
		if value, ok := v.resolve(sub[2]); ok {
			return value
		}
		return m
	})
}

// unresolved names the live references in in that nothing resolves.
func (v variables) unresolved(in string) []string {
	var names []string
	for _, m := range varRef.FindAllStringSubmatch(in, -1) {
		if m[1] != "" {
			continue
		}
		if _, ok := v.resolve(m[2]); !ok {
			names = append(names, m[2])
		}
	}
	return names
}

// leaked names the live references a substituted value carries into the
// expansion of in; single-pass expansion leaves them verbatim.
func (v variables) leaked(in string) []string {
	var names []string
	for _, m := range varRef.FindAllStringSubmatch(in, -1) {
		if m[1] != "" {
			continue
		}
		value, ok := v.resolve(m[2])
		if !ok {
			continue
		}
		for _, inner := range varRef.FindAllStringSubmatch(value, -1) {
			if inner[1] == "" {
				names = append(names, inner[2])
			}
		}
	}
	return names
}

// guard rejects a field whose references cannot all be expanded, as atago
// guards run.command, run.cwd and pty send text: the literal text would reach
// the application. With shell, a bare ${name} is left for the shell to expand.
func (v variables) guard(field, text string, shell bool) error {
	for _, name := range v.unresolved(text) {
		if env, ok := strings.CutPrefix(name, envPrefix); ok {
			return fmt.Errorf("%s references ${env:%s}, but the environment variable %s is not set; set it or write $${env:%s} for the literal text", field, env, env, env)
		}
		if !shell {
			return unknownVariable(field, name)
		}
	}
	if shell {
		return nil
	}
	if names := v.leaked(text); len(names) > 0 {
		return fmt.Errorf("%s expands to text that still contains ${%s}: a value used here contains a ${%s} reference, and expansion is single-pass; reference ${%s} directly instead", field, names[0], names[0], names[0])
	}
	return nil
}

// unknownVariable explains a reference to a variable kago never defines.
func unknownVariable(field, name string) error {
	return fmt.Errorf("%s references ${%s}, but no variable with that name is defined (%s, env:NAME); write $${%s} for the literal text", field, name, strings.Join(builtins, ", "), name)
}

// checkReferences rejects, while parsing, a reference in a guarded field to a
// name that is neither built in nor an env: name; nothing could ever define it.
func checkReferences(field, text string, shell bool) error {
	if shell {
		return nil
	}
	for _, m := range varRef.FindAllStringSubmatch(text, -1) {
		if m[1] != "" || strings.HasPrefix(m[2], envPrefix) {
			continue
		}
		if i := sort.SearchStrings(builtins, m[2]); i == len(builtins) || builtins[i] != m[2] {
			return unknownVariable(field, m[2])
		}
	}
	return nil
}

// shellPath is the POSIX shell that runs a command with shell: true.
const shellPath = "/bin/sh"

// commandLine resolves the program and arguments of an expanded command the
// way atago's run and service steps do: through the shell when shell is set,
// and otherwise tokenized by go-shellwords and executed directly.
func commandLine(command string, shell bool) (string, []string, error) {
	if shell {
		return shellPath, []string{"-c", command}, nil
	}
	fields, err := shellwords.Parse(command)
	if err != nil {
		return "", nil, fmt.Errorf("cannot parse command %q: %w", command, err)
	}
	if len(fields) == 0 {
		return "", nil, fmt.Errorf("empty command")
	}
	return fields[0], fields[1:], nil
}

// checkCommand rejects, while parsing, a command atago would refuse or that
// could never tokenize: without shell a shell operator would reach the
// application as a literal argument.
func checkCommand(command string, shell bool) error {
	if err := checkReferences("app.command", command, shell); err != nil {
		return err
	}
	if shell {
		return nil
	}
	if op := shellMetachar(command); op != "" {
		return fmt.Errorf("app.command contains the shell metacharacter %q but shell is not enabled; set shell: true to run it through a shell", op)
	}
	_, _, err := commandLine(command, false)
	return err
}

// shellMetachar returns the first shell operator outside quotes in command, or
// "". It follows atago's rule: quoted regions are skipped, a backslash outside
// single quotes escapes the next character, and a lone & is not an operator.
func shellMetachar(command string) string {
	var quote rune
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\':
			i++
		case quote == '"':
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		default:
			if op := metacharAt(runes, i); op != "" {
				return op
			}
		}
	}
	return ""
}

// metacharAt reports the shell operator starting at runes[i], or "".
func metacharAt(runes []rune, i int) string {
	next := func(r rune) bool { return i+1 < len(runes) && runes[i+1] == r }
	pairs := map[rune]rune{'|': '|', '&': '&', '>': '>', '$': '('}
	switch c := runes[i]; c {
	case '`', ';', '<':
		return string(c)
	case '|', '>':
		if next(pairs[c]) {
			return string(c) + string(pairs[c])
		}
		return string(c)
	case '&', '$':
		if next(pairs[c]) {
			return string(c) + string(pairs[c])
		}
	}
	return ""
}

// confine resolves an expanded path against the scenario workdir and rejects
// a result outside it. It is the only workdir confinement: parsing applies it
// with ${workdir} standing for a placeholder directory, and running applies it
// to the expanded path.
func confine(workdir, path string) (string, error) {
	dest := path
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(workdir, dest)
	}
	dest = filepath.Clean(dest)
	if rel, err := filepath.Rel(workdir, dest); err != nil || !filepath.IsLocal(rel) && rel != "." {
		return "", fmt.Errorf("%q escapes the scenario workdir", path)
	}
	return dest, nil
}

// placeholderWorkdir stands for ${workdir} while a spec is parsed.
const placeholderWorkdir = "/kago-workdir"

// resolvers resolve the expanded value of each path kind against the scenario
// workdir: workdir_file stays inside it, dir is absolute or inside it.
var resolvers = map[string]func(workdir, path string) (string, error){
	"workdir_file": confine,
	"dir": func(workdir, path string) (string, error) {
		if filepath.IsAbs(path) {
			return filepath.Clean(path), nil
		}
		return confine(workdir, path)
	},
}

// checkPath applies a path kind's resolver while parsing, with ${workdir}
// replaced by a placeholder directory, so parsing accepts exactly the paths
// running accepts.
func checkPath(kind string) func(reflect.Value) error {
	return func(v reflect.Value) error {
		text := varRef.ReplaceAllStringFunc(v.String(), func(m string) string {
			if sub := varRef.FindStringSubmatch(m); sub[1] == "" && sub[2] == builtinWorkdir {
				return placeholderWorkdir
			}
			return m
		})
		_, err := resolvers[kind](placeholderWorkdir, text)
		return err
	}
}

// specPath resolves a fixture source relative to the spec directory.
func specPath(specdir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(specdir, path)
}
