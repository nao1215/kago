//go:build !windows

package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// lookPath resolves a command name without a slash on the PATH of env, the
// environment the command starts with, as the shell the child would run
// does, instead of on kago's own PATH: a spec that puts a fresh build first
// on app.env's PATH must start that build. A relative PATH entry is taken
// relative to dir. Without PATH in env, or for a name with a slash, the name
// is returned as it is.
func lookPath(name string, env []string, dir string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	list, ok := "", false
	for _, entry := range env {
		if value, found := strings.CutPrefix(entry, "PATH="); found {
			list, ok = value, true
		}
	}
	if !ok {
		return name, nil
	}
	for _, entry := range filepath.SplitList(list) {
		if entry == "" {
			entry = "."
		}
		path := filepath.Join(entry, name)
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		// #nosec G703 -- The spec's own PATH names the directories to search.
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}
