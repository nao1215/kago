package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/mattn/go-shellwords"
	"github.com/nao1215/kago/internal/diag"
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

// Variables resolves ${name} references for one scenario. Expansion is a
// single pass, as in atago: a substituted value is never expanded again.
type Variables map[string]string

// NewVariables defines the built-in variables of one scenario.
func NewVariables(workdir, specPath, scenario string) Variables {
	specdir, err := filepath.Abs(filepath.Dir(specPath))
	if err != nil {
		specdir = filepath.Dir(specPath)
	}
	return Variables{builtinWorkdir: workdir, builtinSpecdir: specdir, builtinScenario: scenario}
}

// resolve looks up one reference: an env: name reads the environment, set but
// empty expanding to "", and any other name reads the built-in variables.
func (v Variables) resolve(name string) (string, bool) {
	if env, ok := strings.CutPrefix(name, envPrefix); ok {
		return os.LookupEnv(env)
	}
	value, ok := v[name]
	return value, ok
}

// Expand replaces resolvable references and unescapes $${name}; unresolved
// references stay verbatim, as atago leaves them.
func (v Variables) Expand(in string) string {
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

// references names the live references in text: ${name} and ${env:NAME}, not
// the escaped $${name}.
func references(text string) []string {
	var names []string
	for _, m := range varRef.FindAllStringSubmatch(text, -1) {
		if m[1] == "" {
			names = append(names, m[2])
		}
	}
	return names
}

// unresolved names the live references in in that nothing resolves.
func (v Variables) unresolved(in string) []string {
	var names []string
	for _, name := range references(in) {
		if _, ok := v.resolve(name); !ok {
			names = append(names, name)
		}
	}
	return names
}

// leaked names the live references a substituted value carries into the
// expansion of in; single-pass expansion leaves them verbatim.
func (v Variables) leaked(in string) []string {
	var names []string
	for _, name := range references(in) {
		if value, ok := v.resolve(name); ok {
			names = append(names, references(value)...)
		}
	}
	return names
}

// Guard rejects, while running, a guarded field whose references cannot all
// be expanded, as atago guards run.command, run.cwd and pty send text: the
// literal text would reach the application. Loading already rejected a name
// nothing defines (checkReferences), and the run an unset ${env:NAME}
// (Spec.CheckEnvironment), in a shell command too, where a bare ${name} is
// left for the shell; what remains is a substituted value that carries a
// live reference, and the shell check repeated where the command runs.
func (v Variables) Guard(field, text string, shell bool) error {
	if shell {
		if err := requireEnvironment(field, text); err != nil {
			return diag.UnsetEnvironment.Errorf("%w", err)
		}
		return nil
	}
	if names := v.leaked(text); len(names) > 0 {
		return fmt.Errorf("%s expands to text that still contains ${%s}: a value used here contains a ${%s} reference, and expansion is single-pass; reference ${%s} directly instead", field, names[0], names[0], names[0])
	}
	return nil
}

// unsetEnvironment explains a guarded reference to an unset environment variable.
func unsetEnvironment(field, name string) error {
	return fmt.Errorf("%s references ${env:%s}, but the environment variable %s is not set; set it or write $${env:%s} for the literal text", field, name, name, name)
}

// requireEnvironment rejects a ${env:NAME} reference in text to a variable
// kago's environment lacks.
func requireEnvironment(field, text string) error {
	for _, name := range references(text) {
		if env, ok := strings.CutPrefix(name, envPrefix); ok {
			if _, set := os.LookupEnv(env); !set {
				return unsetEnvironment(field, env)
			}
		}
	}
	return nil
}

// unknownVariable explains a reference to a variable kago never defines;
// vars names the spec's vars, which hold integers for coordinates only.
func unknownVariable(field, name string, vars map[string]bool) error {
	if vars[name] {
		return fmt.Errorf("%s references ${%s}, a var: vars are integers for the coordinates of click, move, drag, wheel and masks and do not expand in text; write $${%s} for the literal text", field, name, name)
	}
	return fmt.Errorf("%s references ${%s}, but no variable with that name is defined (%s, env:NAME); write $${%s} for the literal text", field, name, strings.Join(builtins, ", "), name)
}

// checkReferences rejects, while parsing, a reference to a name that is
// neither built in nor an env: name; nothing could ever define it.
func checkReferences(field, text string, vars map[string]bool) error {
	for _, name := range references(text) {
		if strings.HasPrefix(name, envPrefix) {
			continue
		}
		if i := sort.SearchStrings(builtins, name); i == len(builtins) || builtins[i] != name {
			return unknownVariable(field, name, vars)
		}
	}
	return nil
}

// shellPath is the POSIX shell that runs a command with shell: true.
var shellPath = shellFor(runtime.GOOS)

// shellFor is the shell of shell: true on goos: /bin/sh, except on Windows,
// which has no /bin. There it is the sh on the application's PATH, such as
// the one Git for Windows installs, as GitHub's Windows runners have.
func shellFor(goos string) string {
	if goos == "windows" {
		return "sh"
	}
	return "/bin/sh"
}

// CommandLine resolves the program and arguments of an expanded command the
// way atago's run and service steps do: through the shell when shell is set,
// and otherwise tokenized by go-shellwords and executed directly. Its errors
// never quote the command, which can hold expanded secret values; callers
// name the command as written.
func CommandLine(command string, shell bool) (string, []string, error) {
	if shell {
		return shellPath, []string{"-c", command}, nil
	}
	fields, err := shellwords.Parse(command)
	if err != nil {
		return "", nil, fmt.Errorf("cannot parse command: %w", err)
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
	if shell {
		return nil
	}
	if op := shellMetachar(command); op != "" {
		return fmt.Errorf("app.command contains the shell metacharacter %q but shell is not enabled; set shell: true to run it through a shell", op)
	}
	if _, _, err := CommandLine(command, false); err != nil {
		return fmt.Errorf("app.command %q: %w", command, err)
	}
	return nil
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

// resolvers resolve the expanded value of each path kind against the
// directory pathBases names: workdir_file stays inside the scenario workdir,
// dir is absolute or inside it, and spec_file is absolute or beside the spec.
var resolvers = map[string]func(base, path string) (string, error){
	"workdir_file": confine,
	"dir": func(workdir, path string) (string, error) {
		if filepath.IsAbs(path) {
			return filepath.Clean(path), nil
		}
		return confine(workdir, path)
	},
	"spec_file": func(specdir, path string) (string, error) {
		if filepath.IsAbs(path) {
			return filepath.Clean(path), nil
		}
		return filepath.Join(specdir, path), nil
	},
}

// pathBases names, for each path kind, the built-in directory it resolves against.
var pathBases = map[string]string{"workdir_file": builtinWorkdir, "dir": builtinWorkdir, "spec_file": builtinSpecdir}

// Path resolves an expanded path of a path kind against the built-in directory the kind resolves against.
func (v Variables) Path(kind, path string) (string, error) {
	return resolvers[kind](v[pathBases[kind]], path)
}

// checkPath applies a path kind's resolver while parsing, with ${workdir}
// replaced by a placeholder directory, so parsing accepts exactly the paths
// running accepts.
func checkPath(kind string) func(reflect.Value) error {
	return func(v reflect.Value) error {
		_, err := resolvers[kind](placeholderWorkdir, parsingPath(v.String()))
		return err
	}
}

// placeholderReference stands for every other live reference while a spec is
// parsed. Its value is known only when running, which checks the expanded
// path; the reference's own text must not reach the resolver, since Windows
// rejects the colon of ${env:NAME} in a path.
const placeholderReference = "kago-reference"

// parsingPath is text as checkPath resolves it: ${workdir} replaced by the
// placeholder directory and every other live reference by
// placeholderReference.
func parsingPath(text string) string {
	return varRef.ReplaceAllStringFunc(text, func(m string) string {
		sub := varRef.FindStringSubmatch(m)
		switch {
		case sub[1] != "":
			return m
		case sub[2] == builtinWorkdir:
			return placeholderWorkdir
		default:
			return placeholderReference
		}
	})
}
