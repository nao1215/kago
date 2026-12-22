// Package process owns child creation and reaping.
package process

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// outputDrain bounds how long Stop and Wait read output after the child
// exited: a descendant that left the process group can hold the pipe open.
const outputDrain = 500 * time.Millisecond

// Child owns one started process until it has been reaped.
type Child struct {
	stop  func(int, bool) error
	alive func(int) bool
	cmd   *exec.Cmd
	done  chan struct{}
	once  sync.Once
	err   error
	// output is the read end of the child's stdout and stderr; copied closes
	// when it reached end of file or was closed.
	output     *os.File
	copied     chan struct{}
	outputOnce sync.Once
	// outputErr records a failed copy or close of the output pipe.
	outputErr error
	// terminated and killed record what Stop had to send to the running child.
	terminated, killed bool
	// exitedFirst records that the child was reaped before Stop's first signal.
	exitedFirst bool
	// stopErr records the signals Stop failed to send.
	stopErr error
}

// Start launches a command and stops it when ctx is canceled.
func Start(ctx context.Context, name string, args, env []string, dir string, output io.Writer, options ...Options) (*Child, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// kago owns the pipe, so the child's exit is observed apart from the end
	// of its output: exec.Cmd's own pipes make Wait wait for that end.
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	path, err := lookPath(name, env, dir)
	if err != nil {
		return nil, errors.Join(err, reader.Close(), writer.Close())
	}
	cmd := exec.Command(path, args...) // #nosec G204 -- Specs explicitly select the application to execute.
	cmd.Args[0] = name
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, dir, writer, writer
	var owner Options
	if len(options) > 0 {
		owner = options[0]
	}
	cmd.SysProcAttr = owner.Attributes
	if owner.Verbatim {
		cmd.SysProcAttr = verbatimShell(owner.Attributes, path, args)
	}
	if owner.Stdin != nil {
		cmd.Stdin = owner.Stdin
	}
	err = cmd.Start()
	// The child holds its own copy of the write end.
	err = errors.Join(err, writer.Close())
	if err != nil {
		return nil, errors.Join(err, reader.Close())
	}
	if owner.Started != nil {
		if err := owner.Started(cmd.Process.Pid); err != nil {
			// The child never ran unowned: kill it and reap it before returning.
			return nil, errors.Join(err, cmd.Process.Kill(), ignoreExit(cmd.Wait()), reader.Close())
		}
	}
	stop, alive := owner.Stop, owner.Alive
	c := &Child{cmd: cmd, done: make(chan struct{}), stop: stop, alive: alive, output: reader, copied: make(chan struct{})}
	go func() {
		_, err := io.Copy(output, reader)
		// A read of the pipe closeOutput closed is the expected end of the copy.
		if !errors.Is(err, os.ErrClosed) {
			c.outputErr = err
		}
		close(c.copied)
	}()
	go func() { c.err = cmd.Wait(); close(c.done) }()
	go func() {
		select {
		case <-ctx.Done():
			// The outcome stays in c for the owner's own Stop call.
			c.once.Do(c.halt)
		case <-c.done:
		}
	}()
	return c, nil
}

// PID identifies the owned process.
func (c *Child) PID() int { return c.cmd.Process.Pid }

// Done closes after the child is reaped, whether or not a descendant still
// holds its output open.
func (c *Child) Done() <-chan struct{} { return c.done }

// Status reports how the reaped child ended: the signal that terminated it,
// or zero and its exit code. It waits until the child is reaped.
func (c *Child) Status() (code int, signal syscall.Signal) {
	<-c.done
	state := c.cmd.ProcessState
	if state == nil {
		return -1, 0
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 0, status.Signal()
	}
	return state.ExitCode(), 0
}

// OwnStatus reports how the child ended when it was reaped before Stop sent
// its first signal, whether or not Stop then signaled processes it left in
// its owned tree; exited is false while Stop has not run or when the child
// was still running when Stop signaled.
func (c *Child) OwnStatus() (code int, signal syscall.Signal, exited bool) {
	if !c.exitedFirst {
		return 0, 0, false
	}
	code, signal = c.Status()
	return code, signal, true
}

// Stop interrupts the child, escalates after a deadline, and reaps it. It
// reports whether the child or its owned tree was still running when Stop
// terminated it,
// whether it had to be killed, and the signals it failed to send or a failed
// read of its output; later calls report the first call's result.
func (c *Child) Stop() (terminated, killed bool, err error) {
	c.once.Do(c.halt)
	c.closeOutput()
	return c.terminated, c.killed, errors.Join(c.stopErr, c.outputErr)
}

// closeOutput reads the output still buffered or written within outputDrain,
// then closes the pipe, so a descendant that keeps it open cannot hold the
// caller. It runs once, after the child was reaped.
func (c *Child) closeOutput() {
	c.outputOnce.Do(func() {
		drain := time.NewTimer(outputDrain)
		defer drain.Stop()
		select {
		case <-c.copied:
		case <-drain.C:
		}
		// Closing interrupts the copy's pending read.
		err := c.output.Close()
		<-c.copied
		c.outputErr = errors.Join(c.outputErr, err)
	})
}

// stopGrace is how long Stop waits after its first signal before it kills.
const stopGrace = time.Second

// exitPoll spaces checks for processes the child left in its owned tree:
// nothing notifies kago when a process it is not the parent of exits.
const exitPoll = 10 * time.Millisecond

// Running reports whether the child or, with Options.Alive, any process of
// its owned tree is still running. A launcher that exited after starting the
// application in its tree is not the end of the application.
func (c *Child) Running() bool {
	select {
	case <-c.done:
	default:
		return true
	}
	return c.alive != nil && c.alive(c.PID())
}

// AwaitExit waits until Running reports false, and reports whether it did
// before ctx ended.
func (c *Child) AwaitExit(ctx context.Context) bool {
	select {
	case <-c.done:
	case <-ctx.Done():
		return false
	}
	ticker := time.NewTicker(exitPoll)
	defer ticker.Stop()
	for c.Running() {
		select {
		case <-ctx.Done():
			return !c.Running()
		case <-ticker.C:
		}
	}
	return true
}

// halt is the body of Stop; it runs once. It signals while Running reports
// the owned tree alive, so processes a launcher left behind get the same
// grace and are reported the same way as the launcher itself.
func (c *Child) halt() {
	select {
	case <-c.done:
		c.exitedFirst = true
	default:
	}
	if !c.Running() {
		// Sweep a process the tree started after the check; nothing is reported.
		if c.stop != nil {
			c.record(c.stop(c.PID(), true))
		}
		return
	}
	c.terminated = true
	c.record(c.signal(false))
	grace, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	if !c.AwaitExit(grace) {
		c.killed = true
		c.record(c.signal(true))
		<-c.done
		// Killed processes outside kago's children stay visible until
		// their parent reaps them; wait a bounded time for that.
		reaped, cancel := context.WithTimeout(context.Background(), stopGrace)
		defer cancel()
		c.AwaitExit(reaped)
	}
	if c.stop != nil {
		c.record(c.stop(c.PID(), true))
	}
}

// signal asks the owned tree to stop, or kills it when force is true.
func (c *Child) signal(force bool) error {
	switch {
	case c.stop != nil:
		return c.stop(c.PID(), force)
	case force:
		return c.cmd.Process.Kill()
	default:
		return c.cmd.Process.Signal(os.Interrupt)
	}
}

// record keeps a failed signal. A child that finished before the signal
// reached it (os.ErrProcessDone) is what Stop wants, not a failure.
func (c *Child) record(err error) {
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		c.stopErr = errors.Join(c.stopErr, err)
	}
}

// Run returns combined output after a bounded command completes.
func Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	return RunWith(ctx, dir, env, Options{}, name, args...)
}

// RunWith is Run with the options Start takes, such as Verbatim. When ctx
// ends the command, RunWith returns once the owned tree has been stopped.
func RunWith(ctx context.Context, dir string, env []string, options Options, name string, args ...string) ([]byte, error) {
	var out bytes.Buffer
	c, err := Start(ctx, name, args, env, dir, &out, options)
	if err != nil {
		return nil, err
	}
	err = c.Wait()
	if ctx.Err() != nil {
		// The command can end before the processes it started: Stop returns
		// once those got their grace and were killed.
		_, _, stopErr := c.Stop()
		err = errors.Join(err, ctx.Err(), stopErr)
	}
	return out.Bytes(), err
}

// Log stores bounded process output and coalesces change notifications.
type Log struct {
	mu sync.Mutex
	// buf holds the output; its last LogLimit bytes are retained. It grows
	// to twice LogLimit before the retained end moves to its start, so a
	// write copies its own bytes, not the whole retained output.
	buf []byte
	// Changed announces appended output without blocking the child.
	Changed chan struct{}
}

// NewLog allocates a process output collector.
func NewLog() *Log { return &Log{Changed: make(chan struct{}, 1)} }

// LogLimit is how much of a process's output a Log retains, from its end.
const LogLimit = 1 << 20

// Write appends output, retaining the last LogLimit bytes.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) > 2*LogLimit {
		l.buf = append(l.buf[:0], l.buf[len(l.buf)-LogLimit:]...)
	}
	select {
	case l.Changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

// String returns the retained output without racing child writes.
func (l *Log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf[max(0, len(l.buf)-LogLimit):])
}

// Tail returns the end of the retained output an error message quotes, as
// Tail(l.String(), QuoteLimit).
func (l *Log) Tail() string { return Tail(l.String(), QuoteLimit) }

// QuoteLimit bounds the end of an application's output a message quotes: the
// whole retained output can be LogLimit bytes.
const QuoteLimit = 500

// Tail returns the last n bytes of text, or fewer so that it starts on a
// whole character, behind "..." when text was longer.
func Tail(text string, n int) string {
	if len(text) <= n {
		return text
	}
	start := len(text) - n
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return "..." + text[start:]
}

// Options supplies platform-specific process ownership from a driver.
type Options struct {
	// Attributes configures the child's process group or platform job.
	Attributes *syscall.SysProcAttr
	// Stop terminates the owned process tree, escalating when force is true.
	Stop func(pid int, force bool) error
	// Alive reports whether any process of the owned tree is left; nil
	// means the tree is the child alone.
	Alive func(pid int) bool
	// Stdin is the child's standard input; nil reads from the null device.
	// The child holds its own copy, so the caller may close it once Start
	// returned.
	Stdin *os.File
	// Started runs once the child started, before Start returns, such as to
	// put a child started suspended into the driver's job and resume it.
	// When it fails, Start kills and reaps the child and returns the error.
	Started func(pid int) error
	// Verbatim starts cmd.exe's "/S /C command" with the command as typed,
	// as spec.Command.Verbatim asks: Go writes the command line with the
	// escaping of the C runtime, which cmd.exe does not undo, so an
	// embedded double quote would reach the command as \". It changes
	// nothing outside Windows.
	Verbatim bool
}

// ignoreExit drops the exit status of a child kago killed itself, keeping
// any other failure to reap it.
func ignoreExit(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil
	}
	return err
}

// Wait returns the exit error after the child has been reaped and its output
// read: to its end, or for at most outputDrain after the exit.
func (c *Child) Wait() error {
	<-c.done
	c.closeOutput()
	return errors.Join(c.err, c.outputErr)
}

// Exit waits like Wait and describes how the process ended for an error
// message: its error, or exit status 0 when it ended cleanly.
func (c *Child) Exit() error {
	if err := c.Wait(); err != nil {
		return err
	}
	return errExitedCleanly
}

// errExitedCleanly describes a process that ended without an error.
var errExitedCleanly = errors.New("exit status 0")

// CheckExecutable verifies that a command can be resolved on the current PATH.
func CheckExecutable(name string) error {
	_, err := exec.LookPath(name)
	return err
}

// NotFound reports whether err says the program to start was not found.
func NotFound(err error) bool { return errors.Is(err, exec.ErrNotFound) }
