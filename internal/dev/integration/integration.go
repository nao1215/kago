//go:build e2e

// Package integration exercises the CLI against its headless X11 application.
package integration

import (
	"os"
	"path/filepath"
	"strings"
)

func fixture(dir, app, name string) (string, error) {
	// #nosec G304 -- The caller selects a repository integration fixture.
	data, err := os.ReadFile(filepath.Join("../../../e2e", name+".kago.yaml"))
	if err != nil {
		return "", err
	}
	source := strings.Replace(string(data), "command: kago-testapp", "command: "+app, 1)
	path := filepath.Join(dir, name+".kago.yaml")
	// #nosec G703 -- Paths are fixtures and artifacts inside the test-owned temporary directory.
	return path, os.WriteFile(path, []byte(source), 0600)
}
