//go:build linux

package wayland

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdle(t *testing.T) {
	t0 := time.Unix(0, 0)
	at := func(ms int, cpuMS float64) cpuSample {
		return cpuSample{at: t0.Add(time.Duration(ms) * time.Millisecond), ns: uint64(cpuMS * 1e6)}
	}
	for _, test := range []struct {
		name    string
		samples []cpuSample
		want    bool
	}{
		{"shorter than the window", []cpuSample{at(0, 0), at(10, 0), at(40, 0)}, false},
		{"quiet for the window", []cpuSample{at(0, 0), at(10, 0), at(50, 0)}, true},
		{"at the limit", []cpuSample{at(0, 0), at(50, 5)}, true},
		{"above the limit", []cpuSample{at(0, 0), at(50, 5.1)}, false},
		// GTK 4 with software GL between two frames: one sample of 1 ms
		// in 11 ms within a busy window.
		{"a gap between frames", []cpuSample{at(0, 0), at(11, 11), at(22, 12), at(33, 23), at(44, 34), at(55, 45)}, false},
		{"busy, then quiet for the window", []cpuSample{at(0, 0), at(100, 100), at(110, 100), at(150, 100)}, true},
		{"busy within the window", []cpuSample{at(0, 0), at(100, 100), at(110, 100), at(140, 100), at(150, 110)}, false},
		// The window reaches back to the newest sample at least its
		// length before the last.
		{"window from the newest sample far enough back", []cpuSample{at(0, 0), at(15, 0), at(60, 20), at(70, 20)}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := idle(test.samples, 50*time.Millisecond, 0.1); got != test.want {
				t.Fatalf("idle = %v, want %v", got, test.want)
			}
		})
	}
}

func TestCPUGrowth(t *testing.T) {
	before := map[int]uint64{1: 100, 2: 200, 3: 300}
	// Thread 1 ran 50, 2 did not run, 3 exited and 4 started with 70.
	now := map[int]uint64{1: 150, 2: 200, 4: 70}
	if got := cpuGrowth(before, now); got != 120 {
		t.Fatalf("cpuGrowth = %d, want 120", got)
	}
	if got := cpuGrowth(now, now); got != 0 {
		t.Fatalf("cpuGrowth of equal times = %d, want 0", got)
	}
}

func TestCPUTimes(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("10/task/10/schedstat", "123456 789 12\n")
	write("10/task/11/schedstat", "1000 0 0\n")
	write("10/task/12/schedstat", "garbled\n")
	write("10/task/self/schedstat", "5 0 0\n")
	write("20/task/20/schedstat", "7 0 0\n")
	// Process 30 exited before the read.
	got := cpuTimes(root, []int{10, 20, 30})
	want := map[int]uint64{10: 123456, 11: 1000, 20: 7}
	if len(got) != len(want) {
		t.Fatalf("cpuTimes = %v, want %v", got, want)
	}
	for tid, ns := range want {
		if got[tid] != ns {
			t.Fatalf("cpuTimes = %v, want %v", got, want)
		}
	}
}

func TestCPUTimesOfThisProcess(t *testing.T) {
	times := cpuTimes("/proc", []int{os.Getpid()})
	if times[os.Getpid()] == 0 {
		t.Fatalf("cpuTimes of the test process = %v, want its main thread's time", times)
	}
}

func TestMarkBackground(t *testing.T) {
	s := &session{lastInput: lastInput{background: 0.5}}
	s.markBackground()
	if s.lastInput.background != 0.5 {
		t.Fatalf("background without a mark = %v, want it kept", s.lastInput.background)
	}
	s.lastInput.mark = &cpuMark{at: time.Now(), members: []int{os.Getpid()}, times: cpuTimes("/proc", []int{os.Getpid()})}
	s.markBackground()
	if s.lastInput.mark != nil || s.lastInput.background != 0 {
		t.Fatalf("mark %v, background %v after a fresh mark; want no mark and no share", s.lastInput.mark, s.lastInput.background)
	}
	s.lastInput.mark = &cpuMark{at: time.Now().Add(-time.Second), members: []int{os.Getpid()}, times: map[int]uint64{}}
	s.markBackground()
	if s.lastInput.background <= 0 {
		t.Fatalf("background = %v after a mark with no time; want the process's whole time over a second", s.lastInput.background)
	}
}
