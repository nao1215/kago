//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"reflect"
	"testing"
)

func TestClickEventsCountTheClicks(t *testing.T) {
	events := clickEvents(image.Pt(3, 4), "", 2, flagShift)
	want := [][]event{
		{{Kind: "down", X: 3, Y: 4, Button: "left", Clicks: 1, Flags: flagShift}, {Kind: "up", X: 3, Y: 4, Button: "left", Clicks: 1, Flags: flagShift}},
		{{Kind: "down", X: 3, Y: 4, Button: "left", Clicks: 2, Flags: flagShift}, {Kind: "up", X: 3, Y: 4, Button: "left", Clicks: 2, Flags: flagShift}},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events %+v, want %+v", events, want)
	}
}

func TestWheelEventsScrollUpForNegativeNotches(t *testing.T) {
	if events := wheelEvents(-2, 0); len(events) != 2 || events[0].Lines != 1 {
		t.Fatalf("two notches up: %+v", events)
	}
	if events := wheelEvents(3, flagControl); len(events) != 3 || events[2].Lines != -1 || events[2].Flags != flagControl {
		t.Fatalf("three notches down with ctrl: %+v", events)
	}
}

func TestAwaitClickReadStopsWaitingAtTheLimit(t *testing.T) {
	busy := func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("application did not answer: %w", ctx.Err())
	}
	if err := awaitClickRead(context.Background(), busy); err != nil {
		t.Fatalf("a busy application must not fail the click: %v", err)
	}
}

func TestAwaitClickReadReportsOtherFailures(t *testing.T) {
	broken := errors.New("accessibility denied")
	err := awaitClickRead(context.Background(), func(context.Context) error { return broken })
	if !errors.Is(err, broken) {
		t.Fatalf("err %v, want %v", err, broken)
	}
}

func TestAwaitClickReadStopsWithTheStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := awaitClickRead(ctx, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want the step's cancellation", err)
	}
}
