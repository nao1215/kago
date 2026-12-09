//go:build windows

package process

import "testing"

func TestExitStatus(t *testing.T) {
	for _, tc := range []struct {
		code  int
		want  int
		crash string
	}{{0, 0, ""}, {3, 3, ""}, {0xC0000005, 0, "STATUS_ACCESS_VIOLATION (0xC0000005)"}, {0xC0001234, 0, "NTSTATUS (0xC0001234)"}} {
		if code, crash := exitStatus(tc.code); code != tc.want || crash != tc.crash {
			t.Errorf("exitStatus(%#x) = %d, %q", tc.code, code, crash)
		}
	}
}
