//go:build linux

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestBlockInputIsWindowsOnly refuses --block-input on Linux, whose drivers
// run the application on a private display that no one else's input reaches.
func TestBlockInputIsWindowsOnly(t *testing.T) {
	var out bytes.Buffer
	code := Run(context.Background(), []string{"run", "--block-input", t.TempDir()}, &out, &out)
	if code != 3 || !strings.HasPrefix(out.String(), "KGO3001: --block-input applies to the Windows driver") {
		t.Fatalf("exit %d: %q", code, out.String())
	}
}
