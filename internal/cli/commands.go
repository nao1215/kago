package cli

import (
	"errors"
	"flag"
	"io"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/run"
	"github.com/nao1215/kago/internal/spec"
)

// explain lists the diagnostics, or describes one and its fix.
func explain(args []string, out, stderr *output) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		out.print(help)
		return 0
	}
	if len(args) == 0 {
		for _, entry := range diag.All() {
			out.printf("%s %s\n", entry.Code, entry.Summary)
		}
		return 0
	}
	if len(args) != 1 {
		return emit(stderr, diag.Invocation.Errorf("usage: kago explain CODE"))
	}
	entry, ok := diag.Lookup(args[0])
	if !ok {
		return emit(stderr, diag.Invocation.Errorf("unknown diagnostic %q", args[0]))
	}
	out.printf("%s: %s\n\n%s\n\nFix: %s\n", entry.Code, entry.Summary, entry.Detail, entry.Fix)
	return 0
}

// format prints the selected specs in canonical form.
func format(args []string, out, stderr *output) int {
	flags := flag.NewFlagSet("kago fmt", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	resolved := flags.Bool("resolved", false, "write each scenario's merged app and settling with the defaults")
	paths, err := parseAnywhere(flags, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			out.print(help)
			return 0
		}
		return emit(stderr, diag.Invocation.Errorf("%w", err))
	}
	print := spec.Format
	if *resolved {
		print = spec.FormatResolved
	}
	files, err := run.Files(paths)
	if err != nil {
		return emit(stderr, diag.Ensure(err, diag.Selection))
	}
	for _, path := range files {
		suite, err := spec.Load(path)
		if err != nil {
			return emit(stderr, diag.Ensure(err, diag.Selection))
		}
		data, err := print(suite)
		if err != nil {
			return emit(stderr, diag.Output.Errorf("%w", err))
		}
		if _, err := out.Write(data); err != nil {
			return emit(stderr, diag.Output.Errorf("%w", err))
		}
	}
	return 0
}

// parseAnywhere parses the options of flags wherever they stand among args,
// as in kago run specs --report json, and returns the other arguments in
// order. An argument after -- is never an option.
func parseAnywhere(flags *flag.FlagSet, args []string) ([]string, error) {
	var paths []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		rest := flags.Args()
		// Parse stops at the first non-option or after --; -- stays out of rest.
		if len(rest) == 0 {
			return paths, nil
		}
		if len(args) > len(rest) && args[len(args)-len(rest)-1] == "--" {
			return append(paths, rest...), nil
		}
		paths = append(paths, rest[0])
		args = rest[1:]
	}
}
