package process

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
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
	for range 2 {
		if _, _, err := child.Stop(); err != nil {
			t.Fatal(err)
		}
	}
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
			if terminated, killed, err := child.Stop(); terminated != test.terminated || killed != test.killed || err != nil {
				t.Fatalf("%s: terminated=%t killed=%t err=%v", test.script, terminated, killed, err)
			}
		}
	}
}

// TestStopReportsFailedSignals proves Stop returns a signal the owner's stop
// function failed to send, and that a child already gone is no failure.
func TestStopReportsFailedSignals(t *testing.T) {
	refused := errors.New("operation not permitted")
	for _, test := range []struct {
		name string
		err  error
		want error
	}{
		{"refused", refused, refused},
		{"already gone", os.ErrProcessDone, nil},
	} {
		child, err := Start(context.Background(), "sh", []string{"-c", "exit 0"}, os.Environ(), "", io.Discard, Options{Stop: func(int, bool) error { return test.err }})
		if err != nil {
			t.Fatal(err)
		}
		<-child.Done()
		for range 2 {
			if _, _, err := child.Stop(); !errors.Is(err, test.want) || (test.want == nil) != (err == nil) {
				t.Fatalf("%s: Stop error %v, want %v", test.name, err, test.want)
			}
		}
	}
}

// TestStatusReportsExitCodeAndSignal proves Status tells a clean exit, an
// exit with a status, and a child a signal ended apart.
func TestStatusReportsExitCodeAndSignal(t *testing.T) {
	for _, test := range []struct {
		script string
		code   int
		signal syscall.Signal
	}{
		{"exit 0", 0, 0},
		{"exit 3", 3, 0},
		{"kill -SEGV $$", 0, syscall.SIGSEGV},
	} {
		child, err := Start(context.Background(), "sh", []string{"-c", test.script}, os.Environ(), "", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		<-child.Done()
		if code, signal := child.Status(); code != test.code || signal != test.signal {
			t.Fatalf("%s: status %d signal %v, want %d %v", test.script, code, signal, test.code, test.signal)
		}
	}
}
