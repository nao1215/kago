//go:build windows

package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// defaultExtensions are the executable extensions Windows tries when the
// environment has no PATHEXT.
const defaultExtensions = ".COM;.EXE;.BAT;.CMD"

// lookPath resolves a command name without a directory on the PATH of env,
// the environment the command starts with, instead of on kago's own PATH: a
// spec that puts a fresh build first on app.env's PATH must start that
// build. Variable names match without regard to case, as Windows names Path,
// and a name without an extension is tried with each extension of PATHEXT.
// A relative PATH entry is taken relative to dir. Without PATH in env, or
// for a name with a directory or a drive, the name is returned as it is.
func lookPath(name string, env []string, dir string) (string, error) {
	if strings.ContainsAny(name, `/\:`) {
		return name, nil
	}
	list, ok := variable(env, "PATH")
	if !ok {
		return name, nil
	}
	extensions := []string{""}
	if filepath.Ext(name) == "" {
		value, found := variable(env, "PATHEXT")
		if !found || value == "" {
			value = defaultExtensions
		}
		extensions = strings.Split(value, ";")
	}
	for _, entry := range filepath.SplitList(list) {
		if entry == "" {
			continue
		}
		for _, extension := range extensions {
			path := filepath.Join(entry, name+extension)
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			// #nosec G703 -- The spec's own PATH names the directories to search.
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path, nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// variable returns the last value of the variable key in env, whose names
// match without regard to case on Windows.
func variable(env []string, key string) (string, bool) {
	value, ok := "", false
	for _, entry := range env {
		if name, v, found := strings.Cut(entry, "="); found && strings.EqualFold(name, key) {
			value, ok = v, true
		}
	}
	return value, ok
}
