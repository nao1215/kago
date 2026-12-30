//go:build unix

package process

import (
	"io"
	"os/exec"
	"syscall"
	"testing"
)

// TestSignalGroup ends every process of a group, the leader and a child it
// started, and takes a group that is gone as ended. Both hold the write end
// of the output pipe, so its end shows that both exited.
func TestSignalGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30 & exec sleep 30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := SignalGroup(cmd.Process.Pid, false); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(out); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("the leader exited normally after SIGTERM")
	}
	if err := SignalGroup(cmd.Process.Pid, true); err != nil {
		t.Fatal("a gone group:", err)
	}
}
