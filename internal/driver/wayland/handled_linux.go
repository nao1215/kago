//go:build linux

package wayland

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
)

// Wayland has no request a client answers after it handled its input, as
// _NET_WM_PING under X11; sway alone may ping a client. The application
// handled its input once its processes stop running on a CPU: GTK 4 with
// software GL read typed text, ran on one CPU for 190 to 550 ms and
// committed its frame when it stopped.
const (
	// idleWindow is how long the application must stay below its idle
	// share. It spans the wait of a toolkit for the compositor's frame
	// callback between two frames, in which GTK ran 1 ms of 11.
	idleWindow = 50 * time.Millisecond
	// idleShare is the share of one CPU the application may use and count
	// as idle, beyond twice its background share.
	idleShare = 0.1
	// handleWait bounds the wait for an application that keeps a CPU busy.
	handleWait = 2 * time.Second
)

// cpuMark is the CPU time of the application's threads when it last
// counted as idle.
type cpuMark struct {
	at      time.Time
	members []int
	times   map[int]uint64
}

// cpuSample is the CPU time the application used from the start of a wait
// until at.
type cpuSample struct {
	at time.Time
	ns uint64
}

// awaitHandled returns once the application's processes used at most
// idleShare of one CPU, beyond twice their background share, for
// idleWindow, or after handleWait. The background share is the one the
// application used between its last idle mark and the input, so an
// application that always keeps a CPU busy waits handleWait once and not at
// every input.
func (s *session) awaitHandled(ctx context.Context) error {
	members, err := linuxhost.GroupMembers(ctx, "/proc", s.App.PID())
	if err != nil {
		return err
	}
	limit := idleShare + 2*s.lastInput.background
	before := cpuTimes("/proc", members)
	samples := []cpuSample{{at: time.Now()}}
	wait, cancel := context.WithTimeout(ctx, handleWait)
	defer cancel()
	err = kit.Poll(wait, linuxhost.PollInterval, func() (bool, error) {
		now := cpuTimes("/proc", members)
		last := samples[len(samples)-1]
		samples = append(samples, cpuSample{at: time.Now(), ns: last.ns + cpuGrowth(before, now)})
		before = now
		return idle(samples, idleWindow, limit), nil
	}, func(error) error {
		// The cap ends the wait as idle does; only the caller's end fails it.
		return ctx.Err()
	})
	s.lastInput.mark = &cpuMark{at: time.Now(), members: members, times: before}
	if errors.Is(err, context.DeadlineExceeded) {
		// The application read its input; a deadline met while it works
		// leaves the rest to settling.
		return nil
	}
	return err
}

// markBackground sets the application's background share from its idle
// mark, when the mark is at least idleWindow old, and drops the mark so
// later inputs before the next wait keep the share.
func (s *session) markBackground() {
	if s.lastInput.mark == nil {
		return
	}
	mark := s.lastInput.mark
	s.lastInput.mark = nil
	s.lastInput.background = 0
	if elapsed := time.Since(mark.at); elapsed >= idleWindow {
		s.lastInput.background = float64(cpuGrowth(mark.times, cpuTimes("/proc", mark.members))) / float64(elapsed)
	}
}

// idle reports whether the CPU time of the samples grew by at most limit of
// one CPU over the last window. Samples are in time order and their CPU
// time never falls.
func idle(samples []cpuSample, window time.Duration, limit float64) bool {
	last := samples[len(samples)-1]
	for i := len(samples) - 2; i >= 0; i-- {
		if span := last.at.Sub(samples[i].at); span >= window {
			return float64(last.ns-samples[i].ns) <= limit*float64(span)
		}
	}
	return false
}

// cpuTimes reads the time each thread of the processes has run on a CPU,
// in nanoseconds, by thread id under root (the proc filesystem). A process
// or thread that exits meanwhile is skipped.
func cpuTimes(root string, pids []int) map[int]uint64 {
	times := map[int]uint64{}
	for _, pid := range pids {
		dir := filepath.Join(root, strconv.Itoa(pid), "task")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			tid, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			// #nosec G304 -- The path is built from proc entries only.
			data, err := os.ReadFile(filepath.Join(dir, entry.Name(), "schedstat"))
			if err != nil {
				continue
			}
			field, _, _ := bytes.Cut(bytes.TrimSpace(data), []byte(" "))
			if ns, err := strconv.ParseUint(string(field), 10, 64); err == nil {
				times[tid] = ns
			}
		}
	}
	return times
}

// cpuGrowth is how long the threads of now ran since before. A thread
// absent from before ran all of its time since; a thread that exited
// meanwhile adds nothing.
func cpuGrowth(before, now map[int]uint64) uint64 {
	var total uint64
	for tid, ns := range now {
		if ns > before[tid] {
			total += ns - before[tid]
		}
	}
	return total
}
