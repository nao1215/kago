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

// Error renders the diagnostic identifier and its context; execution, output and
// internal diagnostics end with the command that explains them.
func (d diagnostic) Error() string {
	text := d.code.String() + ": " + d.cause.Error()
	if d.code.ExitCode() >= 4 {
		text += " (kago explain " + d.code.String() + ")"
	}
	return text
}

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
	if number < 1000 || number > 5999 || summary == "" || detail == "" || fix == "" {
		panic("invalid diagnostic registration")
	}
	if _, ok := registry[number]; ok {
		panic("duplicate diagnostic registration")
	}
	code := Code{number: number}
	registry[number] = Entry{Code: code, Summary: summary, Detail: detail, Fix: fix}
	return code
}

// StaleFrame identifies a shot mismatch with no observed change after input.
var StaleFrame = register(1001, "Possible stale frame after input", "The shot differs from its approved image. Kago sent input and observed no visible change since launch or the previous shot. Lost input, a delayed frame and an application that ignores input can look the same.", "Inspect the actual image and the flight recording. Use --retry-failed stale-frame for one fresh attempt.")

// Syntax identifies malformed YAML or multiple documents.
var Syntax = register(2001, "Invalid YAML document", "A spec must be one well-formed YAML document.", "Correct the YAML at the reported file and line.")

// Spec identifies a value outside the spec vocabulary or its contracts.
var Spec = register(2002, "Invalid spec value", "A key, value, step or scenario violates the supported vocabulary.", "Correct the named field using the generated schema and reference.")

// Invocation identifies an unsupported command or option.
var Invocation = register(3001, "Invalid command invocation", "The command, option or argument is not supported in this form.", "Run kago help or the command with --help and correct its arguments.")

// Selection identifies unavailable inputs or an empty spec selection.
var Selection = register(3002, "No usable spec input", "The selected paths cannot be read or contain no kago specs.", "Check the paths, permissions and .kago.yaml filename suffix.")

// Platform identifies an operating system kago has no driver for yet.
var Platform = register(3003, "Unsupported operating system", "kago drives applications through a private headless display that one of its Linux drivers starts, or on Windows and macOS through the desktop of the logged-in user, and has no driver for other systems yet. On other systems kago run and kago snapshot update stop before loading specs; fmt, explain, help and version work everywhere.", "Run the scenarios on Linux, for example in a CI runner or container, or on Windows or macOS; on Linux kago run names the display programs it misses for the --display it uses.")

// UnsetEnvironment identifies a guarded ${env:NAME} reference to a variable kago's environment lacks.
var UnsetEnvironment = register(3004, "Unset environment variable", "app.command, app.cwd, a type step or an exec command references ${env:NAME}, and NAME is not set in kago's environment. kago refuses to pass the literal text on, and checks this before any scenario starts.", "Set the variable before running kago, or write $${env:NAME} for the literal text.")

// RuntimeDirectory identifies the lack of a private, short socket directory.
var RuntimeDirectory = register(4001, "Cannot allocate a socket runtime directory", "The driver needs a private directory whose Unix socket paths fit the platform limit.", "Provide a writable, short TMPDIR or XDG_RUNTIME_DIR, or make /tmp writable.")

// Execution identifies an application, display or wait operation that could not complete.
var Execution = register(4002, "GUI execution failed", "Launching, input, capture, waiting for app.idle or a wait, asking the application to quit through app.quit, or cleanup could not complete.", "Inspect the scenario trace, application command, display dependencies and timeout settings.")

// BlankCapture identifies suspicious pixels that require an explicit expectation.
var BlankCapture = register(4003, "Suspicious blank screenshot", "A captured image is uniform, or an approved image is uniform or entirely transparent. Launch waits up to the settling timeout for a first non-blank frame, so the application usually has not presented a frame yet (GTK's GL renderer can take seconds with a cold shader cache) or draws nothing at that checkpoint.", "Inspect the actual image and driver state; wait for app.idle or a file wait, raise settling.timeout, or use a longer stable interval. Use shot.allow_blank: true only when a blank image is the intended checkpoint, then approve it explicitly.")

// Dependencies identifies missing programs or rendering support before starting a display.
var Dependencies = register(4004, "Missing Linux display dependencies", "The Linux driver that --display selects requires its compositor, display programs and rendering support. Startup checks all of them before launching any process, and the error names each one missing and the packages that provide it.", "Install the packages the error names, for example with the Debian/Ubuntu command it prints, and ensure the executables are on PATH.")

// WindowSize identifies a client that cannot reach the requested dimensions.
var WindowSize = register(4005, "Application window size refused", "The actual client dimensions differ from app.size. When the driver reads a minimum size the client publishes and it is larger than the request, the launch fails as soon as the client publishes it, before or after the requested size was first confirmed; without such a minimum the driver waits up to app.timeout. A subject shot whose window resized itself away from app.size also fails, so no baseline of another size is approved under the app.size directory.", "Raise app.size to at least the reported minimum and observed client size, then approve baselines for the new size. Without a published minimum, check the application's sizing constraints; increase app.timeout only if resizing is still in progress.")

// HumanInput identifies keyboard or mouse input that kago did not send, which stopped a run on a shared desktop.
var HumanInput = register(4006, "Input that kago did not send interrupted the run", "On a desktop that people or other programs can use, kago sends real keyboard and mouse input and watches every input event. An event that a device or person made, not kago, reached the desktop during the scenario, so kago stopped it: the application may have received that input, and the result would not show what the spec asked for. kago released the keys and buttons it held before stopping. The error names the device and the event.", "Leave the keyboard and mouse alone while kago runs, or run it where nobody uses the desktop: a CI runner or a virtual machine, or Windows Sandbox. On Windows, an elevated kago with --block-input keeps the keyboard and mouse away from every application during the run.")

// Permissions is a desktop permission the system withholds from kago.
var Permissions = register(4007, "Missing desktop permission", "On macOS kago reads windows through the accessibility API, copies them as screen recording and activates applications through System Events. The system grants each permission to the program that started kago, such as the terminal, the IDE or the CI agent, and kago checks all three before it launches the application.", "Open System Settings, Privacy & Security, and allow the program that runs kago under each permission the error names: Accessibility, Screen & System Audio Recording, and Automation for System Events. Then start that program again, as the system applies the change to new processes.")

// Output identifies a report or generated-artifact write failure.
var Output = register(5001, "Cannot persist output", "A report or generated artifact could not be written.", "Check output directory permissions and available disk space, then rerun.")

// Internal identifies an error that reached the command boundary without a diagnostic.
var Internal = register(5002, "Internal error", "kago returned an error that no diagnostic describes, which is a defect in kago.", "Report the command, the spec and the complete output to the kago issue tracker.")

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
