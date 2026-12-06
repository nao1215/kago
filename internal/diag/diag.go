// Package diag registers actionable diagnostics and their exit classifications.
package diag

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Code identifies a registered diagnostic; its fields cannot be authored outside this package.
type Code struct{ number int }

// String returns the searchable diagnostic identifier.
func (c Code) String() string { return fmt.Sprintf("KGO%04d", c.number) }

// ExitCode returns the diagnostic's thousands digit.
func (c Code) ExitCode() int { return c.number / 1000 }

// Errorf attaches a registered diagnostic to a cause or message.
func (c Code) Errorf(format string, args ...any) error {
	if _, ok := registry[c.number]; !ok {
		panic("unregistered diagnostic")
	}
	return diagnostic{code: c, cause: fmt.Errorf(format, args...)}
}

type diagnostic struct {
	code  Code
	cause error
}

// Error renders the diagnostic identifier and its context.
func (d diagnostic) Error() string { return d.code.String() + ": " + d.cause.Error() }

// Unwrap preserves the underlying I/O or context error.
func (d diagnostic) Unwrap() error { return d.cause }

// Entry describes one problem and its repair.
type Entry struct {
	// Code identifies the documented diagnostic.
	Code Code
	// Summary states the problem in one line.
	Summary string
	// Detail explains the failed contract.
	Detail string
	// Fix gives a concrete next action.
	Fix string
}

var registry = map[int]Entry{}

func register(number int, summary, detail, fix string) Code {
	if number < 2000 || number > 6999 || summary == "" || detail == "" || fix == "" {
		panic("invalid diagnostic registration")
	}
	if _, ok := registry[number]; ok {
		panic("duplicate diagnostic registration")
	}
	code := Code{number: number}
	registry[number] = Entry{Code: code, Summary: summary, Detail: detail, Fix: fix}
	return code
}

// Syntax identifies malformed YAML or multiple documents.
var Syntax = register(2001, "Invalid YAML document", "A spec must be one well-formed YAML document.", "Correct the YAML at the reported file and line.")

// Spec identifies a value outside the spec vocabulary or its contracts.
var Spec = register(2002, "Invalid spec value", "A key, value, step or scenario violates the supported vocabulary.", "Correct the named field using the generated schema and reference.")

// Invocation identifies an unsupported command or option.
var Invocation = register(3001, "Invalid command invocation", "The command, option or argument is not supported in this form.", "Run kago help or the command with --help and correct its arguments.")

// Selection identifies unavailable inputs or an empty spec selection.
var Selection = register(3002, "No usable spec input", "The selected paths cannot be read or contain no kago specs.", "Check the paths, permissions and .kago.yaml filename suffix.")

// RuntimeDirectory identifies the lack of a private, short socket directory.
var RuntimeDirectory = register(4001, "Cannot allocate a socket runtime directory", "The driver needs a private directory whose Unix socket paths fit the platform limit.", "Provide a writable, short TMPDIR or XDG_RUNTIME_DIR, or make /tmp writable.")

// Execution identifies an application, display or wait operation that could not complete.
var Execution = register(4002, "GUI execution failed", "Launching, input, capture, a signal wait or cleanup could not complete.", "Inspect the scenario trace, application command, display dependencies and timeout settings.")

// Output identifies a report or generated-artifact write failure.
var Output = register(5001, "Cannot persist output", "A report or generated artifact could not be written.", "Check output directory permissions and available disk space, then rerun.")

// All returns the registered diagnostics in numeric order.
func All() []Entry {
	out := make([]Entry, 0, len(registry))
	for _, e := range registry {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code.number < out[j].Code.number })
	return out
}

// Lookup resolves only registered, four-digit diagnostic names.
func Lookup(name string) (Entry, bool) {
	for _, e := range registry {
		if strings.EqualFold(name, e.Code.String()) {
			return e, true
		}
	}
	return Entry{}, false
}

// Of extracts a registered diagnostic from an error chain.
func Of(err error) (Code, bool) {
	var d diagnostic
	if errors.As(err, &d) {
		return d.code, true
	}
	return Code{}, false
}

// Ensure assigns a fallback only when the cause has no diagnostic already.
func Ensure(err error, fallback Code) error {
	if err == nil {
		return nil
	}
	if _, ok := Of(err); ok {
		return err
	}
	return fallback.Errorf("%w", err)
}
