// Command kagodev checks repository decisions.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/spec"

	"github.com/nao1215/kago/internal/dev/hygiene"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/process"
)

func main() {
	err := run()
	if err == nil {
		return
	}
	if _, werr := fmt.Fprintln(os.Stderr, err); werr != nil {
		// stderr cannot carry the error; the distinct exit code does.
		os.Exit(2)
	}
	os.Exit(1)
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if len(os.Args) == 3 && os.Args[1] == "atago-vocabulary" {
		return atagoVocabulary(ctx, os.Args[2])
	}
	if len(os.Args) == 4 && os.Args[1] == "since" && os.Args[2] == "--stamp" {
		return stampSince(os.Args[3])
	}
	if len(os.Args) == 2 && os.Args[1] == "since" {
		return backfillSince(ctx)
	}
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: go tool kagodev lint|deadcode|generate|scan-shots|atago-vocabulary VERSION|since [--stamp VERSION]")
	}
	if os.Args[1] == "scan-shots" {
		return scanShots()
	}
	if os.Args[1] == "generate" {
		return generate()
	}
	if os.Args[1] == "deadcode" {
		return deadcode(ctx)
	}
	if os.Args[1] != "lint" {
		return fmt.Errorf("unknown command %s", os.Args[1])
	}
	findings, err := hygiene.Scan(".")
	if err != nil {
		return err
	}
	for _, d := range hygiene.Decisions {
		if issues := findings[d.ID]; len(issues) > 0 {
			if _, err := io.WriteString(os.Stderr, hygiene.Format(d.ID, issues)); err != nil {
				return err
			}
		}
	}
	out, err := process.Run(ctx, "", os.Environ(), "go", "test", "./internal/dev/hygiene", "-count=1", "-json")
	err = errors.Join(err, reportTests(out))
	if len(findings) > 0 {
		return errors.Join(errors.New("hygiene decisions failed"), err)
	}
	return err
}

// deadcodeRoot is the program whose reachable functions count as live: the
// kago binary. kagodev and the test application are left out, so a function
// only they reach is reported unless .deadcode-allow names it.
const deadcodeRoot = "./cmd/kago"

// deadcodeSystems are the systems kago has drivers for. A function is dead
// when every one of them whose build compiles its file leaves it
// unreachable, so a Windows driver function counts as well as one shared by
// both systems that only one of them calls.
var deadcodeSystems = []string{"linux", "windows", "darwin"}

// deadcode reports functions the kago binary never reaches, tests not
// counted, unless .deadcode-allow lists them as package.Function with a reason.
func deadcode(ctx context.Context) error {
	data, err := os.ReadFile(".deadcode-allow")
	if err != nil {
		return err
	}
	allow := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, reason, ok := strings.Cut(line, "|")
		if !ok || strings.TrimSpace(reason) == "" {
			return fmt.Errorf("deadcode exception lacks reason: %s", line)
		}
		allow[strings.TrimSpace(name)] = true
	}
	reports, err := unreachable(ctx)
	if err != nil {
		return err
	}
	var failures []string
	for key, line := range reports.lines {
		file, name, _ := strings.Cut(key, "\x00")
		if allow[filepath.Dir(file)+"."+name] || !deadEverywhere(reports.dead, key, file) {
			continue
		}
		failures = append(failures, line)
	}
	if len(failures) > 0 {
		slices.Sort(failures)
		return fmt.Errorf("unreachable functions:\n%s", strings.Join(failures, "\n"))
	}
	return nil
}

// deadReports holds, by system, the functions deadcode found unreachable,
// keyed by file and name, and one report line for each.
type deadReports struct {
	dead  map[string]map[string]bool
	lines map[string]string
}

// unreachable runs deadcode for each of deadcodeSystems. The tool is built
// for this machine once and loads the packages of each system.
func unreachable(ctx context.Context) (reports deadReports, err error) {
	dir, err := os.MkdirTemp("", "kagodev-deadcode-")
	if err != nil {
		return deadReports{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	tool := filepath.Join(dir, "deadcode")
	host := slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GOOS=") })
	if out, err := process.Run(ctx, "", host, "go", "build", "-modfile=tools/go.mod", "-o", tool, "golang.org/x/tools/cmd/deadcode"); err != nil {
		return deadReports{}, fmt.Errorf("deadcode build: %w\n%s", err, out)
	}
	reports = deadReports{dead: map[string]map[string]bool{}, lines: map[string]string{}}
	for _, goos := range deadcodeSystems {
		out, err := process.Run(ctx, "", append(slices.Clone(host), "GOOS="+goos), tool, "-test=false", deadcodeRoot)
		if err != nil {
			return reports, fmt.Errorf("deadcode %s: %w\n%s", goos, err, out)
		}
		reports.dead[goos] = map[string]bool{}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			// go may print module download progress before the report.
			if line == "" || strings.HasPrefix(line, "go: downloading ") {
				continue
			}
			position, name, ok := strings.Cut(line, "unreachable func: ")
			if !ok {
				return reports, fmt.Errorf("deadcode %s: unexpected line %q", goos, line)
			}
			file, _, _ := strings.Cut(position, ":")
			key := file + "\x00" + name
			reports.dead[goos][key] = true
			if _, seen := reports.lines[key]; !seen {
				reports.lines[key] = line
			}
		}
	}
	return reports, err
}

// deadEverywhere reports whether every system whose build compiles file
// found the function key unreachable.
func deadEverywhere(dead map[string]map[string]bool, key, file string) bool {
	for _, goos := range deadcodeSystems {
		ctxt := build.Default
		ctxt.GOOS = goos
		if compiled, err := ctxt.MatchFile(filepath.Dir(file), filepath.Base(file)); err == nil && compiled && !dead[goos][key] {
			return false
		}
	}
	return true
}

// reportTests copies the test output to stdout and names the decision of
// every failed test on stderr.
func reportTests(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var event struct {
			// Action is the Go test event kind.
			Action string
			// Test is the emitting test name.
			Test string
			// Output is the test protocol text.
			Output string
		}
		if err := decoder.Decode(&event); err != nil {
			return fmt.Errorf("read go test -json output: %w", err)
		}
		if event.Action == "output" {
			if _, err := io.WriteString(os.Stdout, event.Output); err != nil {
				return err
			}
		}
		if event.Action != "fail" || event.Test == "" {
			continue
		}
		for _, decision := range hygiene.Decisions {
			for _, name := range strings.Split(decision.Tests, "/") {
				if event.Test == name {
					if _, err := io.WriteString(os.Stderr, hygiene.Format(decision.ID, []string{"test failed: " + name})); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func generate() error {
	schema, err := spec.JSONSchema()
	if err != nil {
		return err
	}
	if err := os.MkdirAll("schema", 0750); err != nil {
		return err
	}
	if err := os.WriteFile("schema/kago.schema.json", schema, 0600); err != nil {
		return err
	}
	if err := os.WriteFile("schema/vocabulary.txt", spec.VocabularyReference(), 0600); err != nil {
		return err
	}
	catalog, err := hygiene.DiagnosticCatalog()
	if err != nil {
		return err
	}
	if err := os.WriteFile(hygiene.DiagnosticsPath, catalog, 0600); err != nil {
		return err
	}
	snapshot, err := hygiene.LoadAtago(".")
	if err != nil {
		return err
	}
	if err := os.WriteFile(hygiene.AlignmentPath, hygiene.AtagoAlignment(spec.Vocabulary(), snapshot), 0600); err != nil {
		return err
	}
	return syncSince(hygiene.Since{})
}

// syncSince rewrites schema/since.json to hold the current keys and
// diagnostics: released stamps stay, a new entry takes its release from
// released or is unreleased, and a removed entry is dropped.
func syncSince(released hygiene.Since) error {
	old, err := readSince()
	if err != nil {
		return err
	}
	vocabulary, catalog, err := hygiene.CurrentSinceSources()
	if err != nil {
		return err
	}
	synced, err := hygiene.SyncSince(old, released, vocabulary, catalog)
	if err != nil {
		return err
	}
	return writeSince(synced)
}

// backfillSince is syncSince with the release of each entry taken from the
// schema files of the repository's release tags.
func backfillSince(ctx context.Context) error {
	out, err := process.Run(ctx, "", os.Environ(), "git", "tag", "--list", "v*")
	if err != nil {
		return fmt.Errorf("git tag: %w\n%s", err, out)
	}
	read := func(tag, file string) ([]byte, error) {
		return process.Run(ctx, "", os.Environ(), "git", "show", tag+":"+file)
	}
	return syncSince(hygiene.ReleasedSince(strings.Fields(string(out)), read))
}

// stampSince replaces every unreleased entry of schema/since.json with
// version; the release pull request runs it.
func stampSince(version string) error {
	s, err := readSince()
	if err != nil {
		return err
	}
	if err := hygiene.StampSince(s, version); err != nil {
		return err
	}
	return writeSince(s)
}

// readSince reads schema/since.json; a missing file is an empty record.
func readSince() (hygiene.Since, error) {
	data, err := os.ReadFile(hygiene.SincePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return hygiene.Since{}, err
	}
	return hygiene.ParseSince(data)
}

func writeSince(s hygiene.Since) error {
	data, err := hygiene.MarshalSince(s)
	if err != nil {
		return err
	}
	return os.WriteFile(hygiene.SincePath, data, 0600)
}

// atagoVocabulary downloads the atago module at version and snapshots its schema keys.
func atagoVocabulary(ctx context.Context, version string) error {
	out, err := process.Run(ctx, "", os.Environ(), "go", "mod", "download", "-json", "github.com/nao1215/atago@"+version)
	if err != nil {
		return fmt.Errorf("download atago %s: %w\n%s", version, err, out)
	}
	var module struct {
		// Version is the resolved module version.
		Version string
		// Dir is the extracted module source.
		Dir string
	}
	// go may print a toolchain switch notice before the JSON document.
	if err := json.Unmarshal(out[bytes.IndexByte(out, '{'):], &module); err != nil {
		return err
	}
	schema, err := os.ReadFile(filepath.Join(module.Dir, "schema", "atago.schema.json"))
	if err != nil {
		return err
	}
	snapshot, err := hygiene.SnapshotAtago(schema, module.Version)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	// #nosec G703 -- The snapshot path is a fixed repository constant.
	return os.WriteFile(hygiene.AtagoSnapshotPath, append(data, '\n'), 0600)
}

// scanShots reports uniform approved images under e2e, which usually mean an
// image approved before the window painted, unless the shot declares
// allow_blank: true in a spec beside the __screens__ directory. It warns,
// without failing, about the shots hygiene.IdenticalShots finds.
func scanShots() error {
	count, offenders := 0, 0
	allowed := map[string]map[string]bool{}
	specDirs := map[string]bool{}
	err := filepath.WalkDir("e2e", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		specDir, shot, ok := strings.Cut(filepath.ToSlash(path), "/__screens__/")
		if entry.IsDir() || !ok || filepath.Ext(path) != ".png" {
			return nil
		}
		specDirs[specDir] = true
		// #nosec G304 -- The scanner opens baseline paths beneath its fixed repository root.
		file, err := os.OpenInRoot(".", path)
		if err != nil {
			return err
		}
		frame, decodeErr := engine.DecodePNG(file)
		closeErr := file.Close()
		if decodeErr != nil {
			return fmt.Errorf("%s: %w", path, decodeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		count++
		if !engine.BlankFrame(frame) {
			return nil
		}
		if allowed[specDir] == nil {
			if allowed[specDir], err = blankApproved(specDir); err != nil {
				return err
			}
		}
		// shot is <platform>/<scenario>/<name>.png.
		parts := strings.Split(strings.TrimSuffix(shot, ".png"), "/")
		if len(parts) == 3 && allowed[specDir][parts[1]+"/"+parts[2]] {
			return nil
		}
		offenders++
		_, err = fmt.Fprintln(os.Stdout, path)
		return err
	})
	if err != nil {
		return err
	}
	if err := warnIdenticalShots(specDirs); err != nil {
		return err
	}
	if offenders > 0 {
		return fmt.Errorf("%d suspicious images among %d approved PNGs", offenders, count)
	}
	_, err = fmt.Fprintf(os.Stdout, "No suspicious images among %d approved PNGs\n", count)
	return err
}

// warnIdenticalShots prints a K035 warning for each pair of approved images
// hygiene.IdenticalShots finds in the spec directories.
func warnIdenticalShots(specDirs map[string]bool) error {
	for _, dir := range slices.Sorted(maps.Keys(specDirs)) {
		found, err := hygiene.IdenticalShots(dir)
		if err != nil {
			return err
		}
		for _, line := range found {
			if _, err := fmt.Fprintln(os.Stdout, "warning: K035 identical-shots: "+line); err != nil {
				return err
			}
		}
	}
	return nil
}

// blankApproved collects hygiene.BlankApproved over the specs of dir.
func blankApproved(dir string) (map[string]bool, error) {
	allowed := map[string]bool{}
	paths, err := filepath.Glob(filepath.Join(dir, "*.kago.yaml"))
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		// #nosec G304 -- The glob enumerates repository specs.
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		suite, err := spec.Parse(path, data)
		if err != nil {
			return nil, err
		}
		maps.Copy(allowed, hygiene.BlankApproved(suite))
	}
	return allowed, nil
}
