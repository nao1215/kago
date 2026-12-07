package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadyTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := waitFile(ctx, probeOf(Ready{File: path, Equals: "idle", StableFor: dur("30ms"), Timeout: dur("500ms")}))
		result <- err
	}()
	if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(40*time.Millisecond, func() {
		resultErr := os.WriteFile(path, []byte("idle\n"), 0600)
		if resultErr != nil {
			cancel()
		}
	})
	defer timer.Stop()
	start := time.Now()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 60*time.Millisecond {
		t.Fatal("ready hold duration not honored")
	}
	if _, err := waitFile(ctx, probeOf(Ready{File: path, Equals: "busy", Timeout: dur("40ms"), StableFor: dur("10ms")})); err == nil {
		t.Fatal("wrong file content accepted")
	}
}

func TestReadyCreatesParentAndRenamesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "signal")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	writes := make(chan error, 1)
	timer := time.AfterFunc(30*time.Millisecond, func() {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			writes <- err
			return
		}
		if err := os.WriteFile(path+".tmp", []byte("idle"), 0600); err != nil {
			writes <- err
			return
		}
		writes <- os.Rename(path+".tmp", path)
	})
	defer timer.Stop()
	if _, err := waitFile(ctx, probeOf(Ready{File: path, Equals: "idle", StableFor: dur("20ms"), Timeout: dur("500ms")})); err != nil {
		t.Fatal(err)
	}
	if err := <-writes; err != nil {
		t.Fatal(err)
	}
}

func TestMaskedStableContinuousDamage(t *testing.T) {
	for _, visible := range []bool{false, true} {
		t.Run(fmt.Sprint(visible), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			changes := make(chan struct{}, 1)
			go func() {
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						select {
						case changes <- struct{}{}:
						default:
						}
					}
				}
			}()
			captures := 0
			capture := func(context.Context) (*image.RGBA, error) {
				captures++
				frame := image.NewRGBA(image.Rect(0, 0, 2, 1))
				offset := 0
				if visible {
					offset = 4
				}
				// #nosec G115 -- Modulo two is always zero or one.
				frame.Pix[offset] = byte(captures % 2)
				return frame, nil
			}
			err := WaitStable(ctx, changes, capture, [][]int{{0, 0, 1, 1}}, 40*time.Millisecond, 160*time.Millisecond)
			if visible != errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("visible=%v err=%v", visible, err)
			}
			if !visible && err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestMaskedStableErrors(t *testing.T) {
	boom := errors.New("capture failed")
	capture := func(context.Context) (*image.RGBA, error) { return nil, boom }
	if err := WaitStable(context.Background(), nil, capture, nil, time.Millisecond, time.Second); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	changes := make(chan struct{})
	close(changes)
	capture = func(context.Context) (*image.RGBA, error) { return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil }
	if err := WaitStable(context.Background(), changes, capture, nil, time.Second, time.Second); err == nil {
		t.Fatal("closed stream accepted")
	}
}

func TestStableIgnoresIdenticalDamage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := make(chan struct{}, 1)
	go func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				select {
				case changes <- struct{}{}:
				default:
				}
			}
		}
	}()
	var calls atomic.Int32
	capture := func(context.Context) (*image.RGBA, error) {
		calls.Add(1)
		return image.NewRGBA(image.Rect(0, 0, 2, 2)), nil
	}
	if err := WaitStable(ctx, changes, capture, nil, 30*time.Millisecond, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if calls.Load() < 2 {
		t.Fatal("quiet deadline did not verify the frame")
	}
}
func TestStableResetsForVisibleChange(t *testing.T) {
	changes := make(chan struct{}, 1)
	var value atomic.Uint32
	timer := time.AfterFunc(20*time.Millisecond, func() { value.Store(255); changes <- struct{}{} })
	defer timer.Stop()
	capture := func(context.Context) (*image.RGBA, error) {
		frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
		frame.Pix[0] = byte(value.Load() & 255)
		return frame, nil
	}
	start := time.Now()
	if err := WaitStable(context.Background(), changes, capture, nil, 50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 70*time.Millisecond {
		t.Fatal("quiet interval did not restart")
	}
}

func TestStableObservesShortLivedFrames(t *testing.T) {
	changes := make(chan struct{}, 2)
	var value atomic.Uint32
	var observed atomic.Bool
	restored := make(chan time.Time, 1)
	started := false
	capture := func(context.Context) (*image.RGBA, error) {
		if !started {
			started = true
			time.AfterFunc(20*time.Millisecond, func() {
				value.Store(255)
				changes <- struct{}{}
				time.AfterFunc(20*time.Millisecond, func() {
					value.Store(0)
					restored <- time.Now()
					changes <- struct{}{}
				})
			})
		}
		frame := image.NewRGBA(image.Rect(0, 0, 1, 1))
		frame.Pix[0] = byte(value.Load() & 255)
		if frame.Pix[0] != 0 {
			observed.Store(true)
		}
		return frame, nil
	}
	quiet := 150 * time.Millisecond
	if err := WaitStable(context.Background(), changes, capture, nil, quiet, time.Second); err != nil {
		t.Fatal(err)
	}
	if !observed.Load() {
		t.Fatal("damage sampling skipped the animation frame")
	}
	if time.Since(<-restored) < quiet {
		t.Fatal("quiet interval included animation")
	}
}

func TestReadyTimeoutReportsObservedValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(path, []byte("busy: thumbnails"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := waitFile(context.Background(), probeOf(Ready{File: path, Equals: "idle", StableFor: dur("1ms"), Timeout: dur("10ms")}))
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "busy: thumbnails") {
		t.Fatalf("missing timeout evidence: %v", err)
	}
}

func TestReadyEndpointUsesSuccessfulHoldStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signal")
	if err := os.WriteFile(path, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	// One goroutine writes the values in order. Separate timers could fire out
	// of order on a loaded machine and leave "busy" as the final value.
	// The last write is bracketed by the times taken before and after it:
	// under -race on CI the writer was descheduled for 66 ms after its write,
	// so a time taken after the write alone is no lower bound.
	written := make(chan [2]time.Time, 1)
	failures := make(chan error, 1)
	go func() {
		var started time.Time
		for _, value := range []string{"idle", "busy", "idle"} {
			<-time.After(30 * time.Millisecond)
			started = time.Now()
			if err := os.WriteFile(path, []byte(value), 0600); err != nil {
				failures <- err
				return
			}
		}
		written <- [2]time.Time{started, time.Now()}
		failures <- nil
	}()
	endpoint, err := waitFile(context.Background(), probeOf(Ready{File: path, Equals: "idle", StableFor: dur("200ms"), Timeout: dur("1s")}))
	if err != nil {
		t.Fatal(err)
	}
	lastWrite := <-written
	// An endpoint taken when the 200 ms hold was confirmed lies past this bound.
	if endpoint.Before(lastWrite[0]) || endpoint.Sub(lastWrite[1]) > 150*time.Millisecond {
		t.Fatal("endpoint is not the successful hold's first observation", endpoint.Sub(lastWrite[0]), endpoint.Sub(lastWrite[1]))
	}
	if time.Since(endpoint) < 200*time.Millisecond {
		t.Fatal("hold was not confirmed")
	}
	if err := <-failures; err != nil {
		t.Fatal(err)
	}
}

func TestStableTreatsResizeAsChange(t *testing.T) {
	changes := make(chan struct{}, 1)
	changes <- struct{}{}
	calls := 0
	capture := func(context.Context) (*image.RGBA, error) {
		calls++
		n := 1
		if calls == 1 {
			n = 2
		}
		return image.NewRGBA(image.Rect(0, 0, n, n)), nil
	}
	if err := WaitStable(context.Background(), changes, capture, nil, 20*time.Millisecond, time.Minute); err != nil {
		t.Fatal(err)
	}
	// Initial frame, the resized frame after the notification, and the quiet confirmation.
	if calls < 3 {
		t.Fatalf("settled after %d captures", calls)
	}
}

// TestReadyHolds pins atago's rules: without equals the file must be
// non-empty, and equals folds CRLF and ignores one trailing newline per side.
func TestReadyHolds(t *testing.T) {
	for _, test := range []struct {
		equals, content string
		holds           bool
	}{
		{"", "", false}, {"", " ", true}, {"", "127.0.0.1:80", true},
		{"idle", "idle", true}, {"idle", "idle\n", true}, {"idle", "idle\r\n", true}, {"idle\n", "idle", true},
		{"idle", "idle\n\n", false}, {"idle", " idle", false}, {"idle", "busy: decode", false}, {"a\nb", "a\r\nb\r\n", true},
	} {
		if got := (probe{equals: test.equals}).holds(test.content); got != test.holds {
			t.Errorf("equals %q content %q: holds=%t", test.equals, test.content, got)
		}
	}
}

func TestReadyWithoutEqualsAcceptsAnyContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "address")
	if err := os.WriteFile(path, []byte("127.0.0.1:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), probeOf(Ready{File: path, Timeout: dur("1s")})); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), probeOf(Ready{File: path, Timeout: dur("30ms")})); err == nil {
		t.Fatal("empty ready file accepted")
	}
}

// TestFileWaitAfterInputRequiresChange pins the measured file wait: a file
// that already holds is accepted only after a write or a non-holding read
// that follows the watch start, while a standalone wait accepts it at once.
func TestFileWaitAfterInputRequiresChange(t *testing.T) {
	for _, test := range []struct {
		name   string
		writes []string
		accept bool
	}{
		{"untouched", nil, false},
		{"rewritten with the same value", []string{"idle"}, true},
		{"busy then idle", []string{"busy", "idle"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "busy")
			if err := os.WriteFile(path, []byte("idle"), 0600); err != nil {
				t.Fatal(err)
			}
			w, err := newFileWait(Wait{File: path, Equals: "idle", StableFor: dur("40ms"), Timeout: dur("400ms")}.probe(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			start := time.Now()
			for _, value := range test.writes {
				if err := os.WriteFile(path, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			endpoint, err := w.wait(context.Background())
			if (err == nil) != test.accept {
				t.Fatal(err)
			}
			if err != nil && !strings.Contains(err.Error(), "wait.file "+path+": the file already held the value") {
				t.Fatal(err)
			}
			if err == nil && endpoint.Before(start) {
				t.Fatal("endpoint precedes the input", endpoint.Sub(start))
			}
		})
	}
	path := filepath.Join(t.TempDir(), "busy")
	if err := os.WriteFile(path, []byte("idle"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitFile(context.Background(), Wait{File: path, Equals: "idle", StableFor: dur("1ms"), Timeout: dur("400ms")}.probe()); err != nil {
		t.Fatal("standalone wait rejected a holding file", err)
	}
}

// TestProbeHeld accepts a file only when it holds and its last write is at
// least stable_for old.
func TestProbeHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready")
	p := probe{scope: "app.ready", file: path, equals: "idle", stableFor: time.Hour}
	check := func(want bool) {
		t.Helper()
		if held, err := p.held(); err != nil || held != want {
			t.Fatalf("held = %t, %v; want %t", held, err, want)
		}
	}
	check(false)
	if err := os.WriteFile(path, []byte("idle\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.WriteFile(path, []byte("busy: decode"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	check(false)
}
