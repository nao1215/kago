package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nao1215/kago/internal/process"
)

// duplAllowPath lists the pairs of files that may hold a copy of each other,
// as "a.go b.go | reason".
const duplAllowPath = ".dupl-allow"

// duplThreshold is the smallest copy, in tokens, the check reports. Across
// every system's files at once it finds the three copies two reviews of the
// code named; golangci-lint's dupl sees one system's build at a time, at 150.
const duplThreshold = "50"

// duplicates reports copies between the product sources of every system's
// build at once, unless duplAllowPath lists the pair of files, and listed
// pairs that no longer hold a copy.
func duplicates(ctx context.Context) (err error) {
	allow, err := readPairs(duplAllowPath)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "kagodev-dupl-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	tool := filepath.Join(dir, "dupl")
	host := slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GOOS=") })
	if out, err := process.Run(ctx, "", host, "go", "build", "-modfile=tools/go.mod", "-o", tool, "github.com/mibk/dupl"); err != nil {
		return fmt.Errorf("dupl build: %w\n%s", err, out)
	}
	files, err := productSources()
	if err != nil {
		return err
	}
	out, err := process.Run(ctx, "", host, tool, append([]string{"-plumbing", "-t", duplThreshold}, files...)...)
	if err != nil {
		return fmt.Errorf("dupl: %w\n%s", err, out)
	}
	found := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		a, b, ok := strings.Cut(line, ": duplicate of ")
		if !ok {
			return fmt.Errorf("dupl: unexpected line %q", line)
		}
		found[pairKey(location(a), location(b))] = line
	}
	var failures []string
	for key, line := range found {
		if !allow[key] {
			failures = append(failures, line)
		}
	}
	for key := range allow {
		if _, ok := found[key]; !ok {
			failures = append(failures, key+" no longer holds a copy; remove it from "+duplAllowPath)
		}
	}
	if len(failures) > 0 {
		slices.Sort(failures)
		return fmt.Errorf("copies across the product sources:\n%s", strings.Join(failures, "\n"))
	}
	return nil
}

// productSources lists the non-test Go files of kago itself, for every
// system: the development tools under internal/dev are left out.
func productSources() ([]string, error) {
	var files []string
	for _, root := range []string{"cmd/kago", "internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path == filepath.Join("internal", "dev") {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				files = append(files, filepath.ToSlash(path))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// location returns the file of a dupl position such as a.go:12-30.
func location(position string) string {
	file, _, _ := strings.Cut(position, ":")
	return filepath.ToSlash(file)
}

// pairKey names two files in a fixed order.
func pairKey(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return a + " " + b
}

// readPairs reads duplAllowPath: "a.go b.go | reason" lines.
func readPairs(path string) (map[string]bool, error) {
	// #nosec G304 -- The path is the repository's own exception list.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	allow := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pair, reason, ok := strings.Cut(line, "|")
		files := strings.Fields(pair)
		if !ok || strings.TrimSpace(reason) == "" || len(files) != 2 {
			return nil, fmt.Errorf("%s: want \"a.go b.go | reason\": %s", path, line)
		}
		allow[pairKey(files[0], files[1])] = true
	}
	return allow, nil
}
