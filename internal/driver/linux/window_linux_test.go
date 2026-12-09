//go:build linux

package linux

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

func noRequest() error { return nil }

func TestSubjectIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		top     xproto.Window
		clients []clientWindow
		want    xproto.Window
	}{
		{"initial", 0, []clientWindow{{id: 10}, {id: 40}}, 10},
		{"subject still a top-level", 10, nil, 10},
		{"subject destroyed", 0, []clientWindow{{id: 40}}, 40},
		{"no replacement", 0, nil, 0},
		{"popup only", 0, []clientWindow{{id: 30, override: true}}, 0},
		{"popup before main", 0, []clientWindow{{id: 30, override: true}, {id: 40}}, 40},
		// The subject 10 was reparented into wrapper 50, which is not mapped
		// yet, while an unrelated client 20 is: the subject follows 50.
		{"subject wrapped into an unmapped wrapper", 50, nil, 50},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := nextSubject(test.top, test.clients); got != test.want {
				t.Fatalf("got %d want %d", got, test.want)
			}
		})
	}
}

// shownAfter simulates a compositor that lists window only after kago mapped
// it again remaps times: each remap before that lost the race between
// Xwayland's first commit and wlroots pairing the new surface.
type shownAfter struct {
	window    xproto.Window
	remaps    int
	remapped  []time.Time
	abandoned bool
}

func (c *shownAfter) hidden() ([]xproto.Window, error) {
	if c.abandoned || (c.remaps > 0 && len(c.remapped) >= c.remaps) {
		return nil, nil
	}
	return []xproto.Window{c.window}, nil
}

func (c *shownAfter) remap(window xproto.Window) error {
	if window != c.window {
		return errors.New("remapped another window")
	}
	c.remapped = append(c.remapped, time.Now())
	return nil
}

func (c *shownAfter) abandon(xproto.Window) error {
	c.abandoned = true
	return nil
}

// A subject whose first frame and first remap both lost the pairing race was
// abandoned after one remap and never received a key (KGO4002 active=0
// focus=1 on CI). kago now maps it again until the compositor lists it.
func TestAwaitListedRemapsUntilListed(t *testing.T) {
	interval := 30 * time.Millisecond
	client := &shownAfter{window: 42, remaps: 3}
	start := time.Now()
	if err := awaitListed(context.Background(), interval, client.hidden, client.remap, client.abandon); err != nil {
		t.Fatal(err)
	}
	if client.abandoned || len(client.remapped) != 3 {
		t.Fatalf("remapped %d times, abandoned %t; want 3 remaps and no abandon", len(client.remapped), client.abandoned)
	}
	previous := start
	for i, at := range client.remapped {
		if gap := at.Sub(previous); gap < interval {
			t.Fatalf("remap %d came %v after the previous one, before the %v interval", i+1, gap, interval)
		}
		previous = at
	}
}

// A client that never draws is never listed; kago gives up on it after
// remapAttempts remaps so that it cannot stall later steps.
func TestAwaitListedAbandonsAfterRemapAttempts(t *testing.T) {
	interval := 10 * time.Millisecond
	client := &shownAfter{window: 42}
	if err := awaitListed(context.Background(), interval, client.hidden, client.remap, client.abandon); err != nil {
		t.Fatal(err)
	}
	if !client.abandoned || len(client.remapped) != remapAttempts {
		t.Fatalf("remapped %d times, abandoned %t; want %d remaps and abandon", len(client.remapped), client.abandoned, remapAttempts)
	}
	if last := client.remapped[len(client.remapped)-1]; time.Since(last) < interval {
		t.Fatalf("abandoned %v after the last remap, before the %v interval", time.Since(last), interval)
	}
}

// A client that appears while kago waits for another gets its own interval
// before its first remap.
func TestAwaitListedTimesEachClient(t *testing.T) {
	interval := 40 * time.Millisecond
	start := time.Now()
	var late time.Time
	remapped := map[xproto.Window][]time.Time{}
	hidden := func() ([]xproto.Window, error) {
		windows := []xproto.Window{}
		if len(remapped[1]) < 2 {
			windows = append(windows, 1)
		}
		if time.Since(start) >= interval*3/2 && len(remapped[2]) < 1 {
			if late.IsZero() {
				late = time.Now()
			}
			windows = append(windows, 2)
		}
		return windows, nil
	}
	remap := func(window xproto.Window) error {
		remapped[window] = append(remapped[window], time.Now())
		return nil
	}
	if err := awaitListed(context.Background(), interval, hidden, remap, func(xproto.Window) error { return errors.New("abandoned") }); err != nil {
		t.Fatal(err)
	}
	if len(remapped[2]) != 1 {
		t.Fatalf("late client remapped %d times", len(remapped[2]))
	}
	if gap := remapped[2][0].Sub(late); gap < interval {
		t.Fatalf("late client remapped %v after it appeared, before the %v interval", gap, interval)
	}
}

func TestAwaitListedReportsErrors(t *testing.T) {
	failed := errors.New("failed")
	client := &shownAfter{window: 42}
	if err := awaitListed(context.Background(), time.Millisecond, client.hidden, func(xproto.Window) error { return failed }, client.abandon); !errors.Is(err, failed) {
		t.Fatalf("remap error: %v", err)
	}
	if err := awaitListed(context.Background(), time.Millisecond, client.hidden, client.remap, func(xproto.Window) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("abandon error: %v", err)
	}
	if err := awaitListed(context.Background(), time.Millisecond, func() ([]xproto.Window, error) { return nil, failed }, client.remap, client.abandon); !errors.Is(err, failed) {
		t.Fatalf("hidden error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitListed(ctx, time.Hour, (&shownAfter{window: 42}).hidden, client.remap, client.abandon); err != nil {
		t.Fatalf("ended wait: %v", err)
	}
}
