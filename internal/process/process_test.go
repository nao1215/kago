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
