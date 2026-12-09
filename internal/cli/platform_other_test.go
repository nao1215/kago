//go:build !linux && !windows && !darwin

package cli

import (
	"bytes"
	"runtime"
	"testing"
)

func TestUnsupportedPlatform(t *testing.T) {
	_, err := platformDriver(platformOptions{})
	var out bytes.Buffer
	if code := emit(&output{w: &out}, err); code != 3 || out.String() != "KGO3003: kago run supports Linux, Windows and macOS so far; "+runtime.GOOS+" is not supported yet\n" {
		t.Fatalf("exit %d: %q", code, out.String())
	}
}
