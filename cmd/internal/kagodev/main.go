// Command kagodev checks repository decisions.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nao1215/kago/internal/dev/hygiene"
	"github.com/nao1215/kago/internal/engine"
	"github.com/nao1215/kago/internal/process"
)

func main() {
	if err := run(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: go tool kagodev lint|deadcode|generate")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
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
			_, _ = fmt.Fprint(os.Stderr, hygiene.Format(d.ID, issues))
		}
	}
	out, err := process.Run(ctx, "", os.Environ(), "go", "test", "./internal/dev/hygiene", "-count=1", "-json")
	reportTests(out)
	if len(findings) > 0 {
		return fmt.Errorf("hygiene decisions failed")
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

func reportTests(data []byte) {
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
			_, _ = fmt.Fprintln(os.Stderr, err)
			return
		}
		if event.Action == "output" {
			_, _ = io.WriteString(os.Stdout, event.Output)
		}
		if event.Action != "fail" || event.Test == "" {
			continue
		}
		for _, decision := range hygiene.Decisions {
			for _, name := range strings.Split(decision.Tests, "/") {
				if event.Test == name {
					_, _ = io.WriteString(os.Stderr, hygiene.Format(decision.ID, []string{"test failed: " + name}))
				}
			}
		}
	}
}

func generate() error {
	schema, err := engine.JSONSchema()
	if err != nil {
		return err
	}
	if err := os.MkdirAll("schema", 0750); err != nil {
		return err
	}
	if err := os.WriteFile("schema/kago.schema.json", schema, 0600); err != nil {
		return err
	}
	return os.WriteFile("schema/vocabulary.txt", engine.VocabularyReference(), 0600)
}
