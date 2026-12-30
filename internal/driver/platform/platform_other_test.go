//go:build !linux && !windows && !darwin

package platform

import (
	"runtime"
	"testing"

	"github.com/nao1215/kago/internal/diag"
)

func TestUnsupportedPlatform(t *testing.T) {
	_, err := Select(Options{})
	if code, ok := diag.Of(err); !ok || code.ExitCode() != 3 || err.Error() != "KGO3003: kago run supports Linux, Windows and macOS so far; "+runtime.GOOS+" is not supported yet" {
		t.Fatalf("%v", err)
	}
}
