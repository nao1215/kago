//go:build !windows

package process

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// TestLogKeepsTheEnd writes numbered lines past several compactions and
// checks after each write that String is the last LogLimit bytes written.
func TestLogKeepsTheEnd(t *testing.T) {
	log := NewLog()
	var all []byte
	for i := 0; len(all) < 5*LogLimit; i++ {
		line := []byte(strconv.Itoa(i) + strings.Repeat(".", i%997) + "\n")
		all = append(all, line...)
		if _, err := log.Write(line); err != nil {
			t.Fatal(err)
		}
		if i%500 != 0 {
			continue
		}
		if got, want := log.String(), string(all[max(0, len(all)-LogLimit):]); got != want {
			t.Fatalf("after line %d the log holds %d bytes ending %q, want %d ending %q", i, len(got), Tail(got, 40), len(want), Tail(want, 40))
		}
		if got, want := log.Tail(), Tail(log.String(), QuoteLimit); got != want {
			t.Fatalf("after line %d Log.Tail = %q, want %q", i, got, want)
		}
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

// detachedEnv makes the test binary, started as a descendant, leave its
// session and hold the output it inherited for 30 s. macOS ships no setsid
// command, so the test binary calls setsid(2) itself.
const detachedEnv = "KAGO_PROCESS_TEST_DETACHED"

func TestMain(m *testing.M) {
	if os.Getenv(detachedEnv) != "" {
		if _, err := syscall.Setsid(); err != nil {
			os.Exit(2)
		}
		<-time.After(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestStopReturnsWhileDetachedDescendantHoldsOutput proves Stop and Done
// follow the child's exit, not the end of its output: a descendant in a new
// session that keeps the output pipe open cannot hold teardown.
func TestStopReturnsWhileDetachedDescendantHoldsOutput(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := NewLog()
	env := append(os.Environ(), detachedEnv+"=1")
	child, err := Start(context.Background(), "sh", []string{"-c", `"$0" & echo $!`, executable}, env, "", log)
	if err != nil {
		t.Fatal(err)
	}
	for !strings.HasSuffix(log.String(), "\n") {
		<-log.Changed
	}
	pid, err := strconv.Atoi(strings.TrimSpace(log.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		descendant, err := os.FindProcess(pid)
		if err == nil {
			err = descendant.Kill()
		}
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
	})
	// The shell exits after echo; Done must not wait for the pipe sleep holds.
	select {
	case <-child.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done waits for the output a detached descendant holds open")
	}
	stopped := make(chan error, 1)
	go func() { _, _, err := child.Stop(); stopped <- err }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop waits for the output a detached descendant holds open")
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("exit status: %v", err)
	}
}

// TestStartFindsTheCommandOnTheChildPath proves a command without a slash is
// looked up on the PATH of the environment it starts with, as the spec's
// app.env sets it, before kago's own PATH, and is not found when that PATH
// lacks it.
func TestStartFindsTheCommandOnTheChildPath(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf fresh\n"
	// #nosec G306 -- The test command must be executable.
	if err := os.WriteFile(filepath.Join(bin, "kago-path-probe"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := Run(context.Background(), "", env, "kago-path-probe")
	if err != nil || string(out) != "fresh" {
		t.Fatalf("command on the child PATH: %q %v", out, err)
	}
	if _, err := Run(context.Background(), "", append(os.Environ(), "PATH="+t.TempDir()), "sh"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("a command missing from the child PATH started: %v", err)
	}
}

// TestStartedOwnsTheChildBeforeStartReturns proves Started sees the child's
// process ID before Start returns, and that a failed Started kills and reaps
// the child instead of leaving it unowned.
func TestStartedOwnsTheChildBeforeStartReturns(t *testing.T) {
	var seen int
	child, err := Start(context.Background(), "sh", []string{"-c", "exit 0"}, os.Environ(), "", io.Discard, Options{Started: func(pid int) error {
		seen = pid
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil || seen != child.PID() {
		t.Fatalf("Started saw %d, child %d: %v", seen, child.PID(), err)
	}
	refused := errors.New("no job")
	var pid int
	_, err = Start(context.Background(), "sh", []string{"-c", "sleep 60"}, os.Environ(), "", io.Discard, Options{Started: func(p int) error {
		pid = p
		return refused
	}})
	if !errors.Is(err, refused) {
		t.Fatalf("Start returned %v, want the Started error", err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the child Started refused still runs: %v", err)
	}
}

// TestExitDescribesCleanExit checks that Exit names a clean exit, which
// Wait reports as nil, so an error message never wraps nil.
func TestExitDescribesCleanExit(t *testing.T) {
	for script, want := range map[string]string{"exit 0": "exit status 0", "exit 3": "exit status 3"} {
		child, err := Start(context.Background(), "sh", []string{"-c", script}, os.Environ(), "", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if got := child.Exit(); got == nil || got.Error() != want {
			t.Errorf("%s: Exit() = %v, want %s", script, got, want)
		}
	}
}

// TestTailKeepsWholeCharacters checks that the quoted end of an output starts
// on a whole character, so %q never shows half of one as \x bytes.
func TestTailKeepsWholeCharacters(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"four", "four"},
		{"abcdef", "...cdef"},
		{"a日本語", "...語"}, // the last 4 bytes start with the end of the second character
		{"日本語", "...語"},  // the last 4 bytes start inside the second character
	} {
		if got := Tail(c.text, 4); got != c.want {
			t.Errorf("Tail(%q, 4) = %q, want %q", c.text, got, c.want)
		}
	}
}

// BenchmarkLogWrite measures an application writing one 80-byte line at a
// time once its Log holds LogLimit bytes, the steady state of a chatty
// application.
func BenchmarkLogWrite(b *testing.B) {
	l := NewLog()
	line := []byte(strings.Repeat("x", 79) + "\n")
	for range LogLimit / len(line) {
		if _, err := l.Write(line); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := l.Write(line); err != nil {
			b.Fatal(err)
		}
	}
}

// TestRunStopsTheOwnedTreeBeforeItReturns ends a command whose context
// expired together with the process it started, even one that ignores the
// first signal, before RunWith returns.
func TestRunStopsTheOwnedTreeBeforeItReturns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var group int
	owned := Options{
		Attributes: &syscall.SysProcAttr{Setpgid: true},
		Started:    func(pid int) error { group = pid; return nil },
		Stop: func(pid int, force bool) error {
			sig := syscall.SIGTERM
			if force {
				sig = syscall.SIGKILL
			}
			if err := syscall.Kill(-pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
				return err
			}
			return nil
		},
		Alive: func(pid int) bool { return syscall.Kill(-pid, 0) == nil },
	}
	_, err := RunWith(ctx, t.TempDir(), os.Environ(), owned, "sh", "-c", "(trap '' TERM; while :; do sleep 0.05; done) & wait")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := syscall.Kill(-group, 0); err == nil {
		t.Fatal("the process the command started outlived RunWith")
	}
}
