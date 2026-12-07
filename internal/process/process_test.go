package process

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestChildExitAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := Run(ctx, "", os.Environ(), "sh", "-c", "printf output; exit 7")
	if err == nil || string(out) != "output" {
		t.Fatal(string(out), err)
	}
	child, err := Start(ctx, "sh", []string{"-c", "while :; do read line; done"}, os.Environ(), "", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	child.Stop()
	child.Stop()
	select {
	case <-child.Done():
	case <-ctx.Done():
		t.Fatal("child not reaped")
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := Start(canceled, "sh", nil, nil, "", io.Discard); err == nil {
		t.Fatal("started after cancellation")
	}
	if _, err := Start(ctx, "/missing-kago-executable", nil, nil, "", io.Discard); err == nil {
		t.Fatal("start failure ignored")
	}
}
func TestLogBoundAndNotification(t *testing.T) {
	log := NewLog()
	if _, err := log.Write([]byte(strings.Repeat("x", 2<<20))); err != nil {
		t.Fatal(err)
	}
	if len(log.String()) != 1<<20 {
		t.Fatal("unbounded log")
	}
	select {
	case <-log.Changed:
	default:
		t.Fatal("missing notification")
	}
}

// TestStopReportsSignals proves Stop tells an exited child, one the first
// signal ended, and one it had to kill apart, and repeats its first answer.
func TestStopReportsSignals(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		script             string
		exited             bool
		terminated, killed bool
	}{
		{script: "exit 0", exited: true},
		{script: "echo ready; while :; do read line; done", terminated: true},
		{script: "trap '' INT; echo ready; while :; do read line; done", terminated: true, killed: true},
	} {
		log := NewLog()
		child, err := Start(ctx, "sh", []string{"-c", test.script}, os.Environ(), "", log)
		if err != nil {
			t.Fatal(err)
		}
		if test.exited {
			<-child.Done()
		}
		// The script has installed its trap once it printed ready.
		for !test.exited && log.String() == "" {
			<-log.Changed
		}
		for range 2 {
			if terminated, killed := child.Stop(); terminated != test.terminated || killed != test.killed {
				t.Fatalf("%s: terminated=%t killed=%t", test.script, terminated, killed)
			}
		}
	}
}
