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

// Child owns one started process until it has been reaped.
type Child struct {
	stop func(int, bool) error
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
	err  error
	// terminated and killed record what Stop had to send to the running child.
	terminated, killed bool
}

// Start launches a command and stops it when ctx is canceled.
func Start(ctx context.Context, name string, args, env []string, dir string, output io.Writer, options ...Options) (*Child, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(name, args...) // #nosec G204 -- Specs explicitly select the application to execute.
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, dir, output, output
	var stop func(int, bool) error
	if len(options) > 0 {
		cmd.SysProcAttr = options[0].Attributes
		stop = options[0].Stop
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Child{cmd: cmd, done: make(chan struct{}), stop: stop}
	go func() { c.err = cmd.Wait(); close(c.done) }()
	go func() {
		select {
		case <-ctx.Done():
			c.Stop()
		case <-c.done:
		}
	}()
	return c, nil
}

// PID identifies the owned process.
func (c *Child) PID() int { return c.cmd.Process.Pid }

// Done closes after the child is reaped.
func (c *Child) Done() <-chan struct{} { return c.done }

// Stop interrupts the child, escalates after a deadline, and reaps it. It
// reports whether the child was still running when Stop terminated it, and
// whether it had to be killed; later calls report the first call's result.
func (c *Child) Stop() (terminated, killed bool) {
	c.once.Do(func() {
		running := true
		select {
		case <-c.done:
			running = false
		default:
		}
		if c.stop != nil {
			_ = c.stop(c.PID(), false)
		} else {
			if !running {
				return
			}
			_ = c.cmd.Process.Signal(os.Interrupt)
		}
		c.terminated = running
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-c.done:
		case <-timer.C:
			c.killed = true
			if c.stop != nil {
				_ = c.stop(c.PID(), true)
			} else {
				_ = c.cmd.Process.Kill()
			}
			<-c.done
		}
		if c.stop != nil {
			_ = c.stop(c.PID(), true)
		}
	})
	return c.terminated, c.killed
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

// Wait returns the exit error after the child and its output have been reaped.
func (c *Child) Wait() error { <-c.done; return c.err }

// CheckExecutable verifies that a command can be resolved on the current PATH.
func CheckExecutable(name string) error {
	_, err := exec.LookPath(name)
	return err
}
