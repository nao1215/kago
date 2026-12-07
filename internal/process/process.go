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
)

// outputDrain bounds how long Stop and Wait read output after the child
// exited: a descendant that left the process group can hold the pipe open.
const outputDrain = 500 * time.Millisecond

// Child owns one started process until it has been reaped.
type Child struct {
	stop func(int, bool) error
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
	err  error
	// output is the read end of the child's stdout and stderr; copied closes
	// when it reached end of file or was closed.
	output     *os.File
	copied     chan struct{}
	outputOnce sync.Once
	// outputErr records a failed copy or close of the output pipe.
	outputErr error
	// terminated and killed record what Stop had to send to the running child.
	terminated, killed bool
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
	cmd := exec.Command(name, args...) // #nosec G204 -- Specs explicitly select the application to execute.
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, dir, writer, writer
	var stop func(int, bool) error
	if len(options) > 0 {
		cmd.SysProcAttr = options[0].Attributes
		stop = options[0].Stop
	}
	err = cmd.Start()
	// The child holds its own copy of the write end.
	err = errors.Join(err, writer.Close())
	if err != nil {
		return nil, errors.Join(err, reader.Close())
	}
	c := &Child{cmd: cmd, done: make(chan struct{}), stop: stop, output: reader, copied: make(chan struct{})}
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

// Stop interrupts the child, escalates after a deadline, and reaps it. It
// reports whether the child was still running when Stop terminated it,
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

// halt is the body of Stop; it runs once.
func (c *Child) halt() {
	running := true
	select {
	case <-c.done:
		running = false
	default:
	}
	if c.stop != nil {
		c.record(c.stop(c.PID(), false))
	} else {
		if !running {
			return
		}
		c.record(c.cmd.Process.Signal(os.Interrupt))
	}
	c.terminated = running
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-c.done:
	case <-timer.C:
		c.killed = true
		if c.stop != nil {
			c.record(c.stop(c.PID(), true))
		} else {
			c.record(c.cmd.Process.Kill())
		}
		<-c.done
	}
	if c.stop != nil {
		c.record(c.stop(c.PID(), true))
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
	var out bytes.Buffer
	c, err := Start(ctx, name, args, env, dir, &out)
	if err != nil {
		return nil, err
	}
	err = c.Wait()
	return out.Bytes(), errors.Join(err, ctx.Err())
}

// Log stores bounded process output and coalesces change notifications.
type Log struct {
	mu   sync.Mutex
	text string
	// Changed announces appended output without blocking the child.
	Changed chan struct{}
}

// NewLog allocates a process output collector.
func NewLog() *Log { return &Log{Changed: make(chan struct{}, 1)} }

// Write appends output, retaining the last megabyte.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text += string(p)
	if len(l.text) > 1<<20 {
		l.text = l.text[len(l.text)-(1<<20):]
	}
	select {
	case l.Changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

// String returns the retained output without racing child writes.
func (l *Log) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.text }

// Options supplies platform-specific process ownership from a driver.
type Options struct {
	// Attributes configures the child's process group or platform job.
	Attributes *syscall.SysProcAttr
	// Stop terminates the owned process tree, escalating when force is true.
	Stop func(pid int, force bool) error
}

// Wait returns the exit error after the child has been reaped and its output
// read: to its end, or for at most outputDrain after the exit.
func (c *Child) Wait() error {
	<-c.done
	c.closeOutput()
	return errors.Join(c.err, c.outputErr)
}

// CheckExecutable verifies that a command can be resolved on the current PATH.
func CheckExecutable(name string) error {
	_, err := exec.LookPath(name)
	return err
}
