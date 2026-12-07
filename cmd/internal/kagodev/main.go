// Command kagodev checks repository decisions.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: go tool kagodev lint|deadcode|generate|scan-shots|atago-vocabulary VERSION")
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
	out, err := process.Run(ctx, "", os.Environ(), "go", "tool", "-modfile=tools/go.mod", "deadcode", "-test=false", "./...")
	if err != nil {
		return fmt.Errorf("deadcode: %w\n%s", err, out)
	}
	var failures []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		// go tool may print module download progress before the report.
		if strings.HasPrefix(line, "go: downloading ") {
			continue
		}
		_, name, ok := strings.Cut(line, "unreachable func: ")
		if !ok || !allow[name] {
			failures = append(failures, line)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("unreachable functions:\n%s", strings.Join(failures, "\n"))
	}
	return nil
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
	return os.WriteFile(hygiene.AlignmentPath, hygiene.AtagoAlignment(spec.Vocabulary(), snapshot), 0600)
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

func scanShots() error {
	count, offenders := 0, 0
	for _, root := range []string{"e2e", "examples"} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if os.IsNotExist(err) && path == root {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.Contains(filepath.ToSlash(path), "/__screens__/") || filepath.Ext(path) != ".png" {
				return nil
			}
			// #nosec G304 -- The scanner opens baseline paths beneath its fixed repository roots.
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
			if engine.BlankFrame(frame) {
				offenders++
				_, err = fmt.Fprintln(os.Stdout, path)
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	if offenders > 0 {
		return fmt.Errorf("%d suspicious images among %d approved PNGs", offenders, count)
	}
	_, err := fmt.Fprintf(os.Stdout, "No suspicious images among %d approved PNGs\n", count)
	return err
}
