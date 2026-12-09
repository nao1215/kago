package process

import (
	"runtime"
	"slices"
	"testing"
)

func TestEnvironmentReplacesOverriddenVariables(t *testing.T) {
	env := Environment([]string{"A=1", "B=2"}, map[string]string{"B": "3"})
	if len(env) != 2 || env[0] != "A=1" || env[1] != "B=3" {
		t.Fatalf("environment %v", env)
	}
	env = Environment([]string{"Path=old", "KEEP=1"}, map[string]string{"PATH": "new"})
	replaced := !slices.Contains(env, "Path=old")
	if replaced != (runtime.GOOS == "windows") || !slices.Contains(env, "PATH=new") || !slices.Contains(env, "KEEP=1") {
		t.Fatalf("environment %v on %s", env, runtime.GOOS)
	}
}
