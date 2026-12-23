package driver

import "context"

type noWindowWaitKey struct{}

// witnessKey marks a context for WithWitness.
type witnessKey struct{}

// WithWitness asks Capture for a frame that is compared with an image or
// becomes one. A driver whose system can return a frame that was never on
// the screen checks it against the screen then, which takes longer. Captures
// that only watch for a change do without: the next one corrects them.
func WithWitness(ctx context.Context) context.Context {
	return context.WithValue(ctx, witnessKey{}, true)
}

// WantsWitness reports whether the context comes from WithWitness.
func WantsWitness(ctx context.Context) bool {
	return ctx.Value(witnessKey{}) != nil
}

// WithoutWindowWait makes Capture report ErrWindowUnavailable instead of
// waiting for the selected client to map. A trace frame uses it: it records
// the step and must not hold the scenario for a window the step hid.
func WithoutWindowWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, noWindowWaitKey{}, true)
}

// WaitsForWindow reports whether Capture may wait for the selected client to
// map: false under WithoutWindowWait.
func WaitsForWindow(ctx context.Context) bool {
	skip, ok := ctx.Value(noWindowWaitKey{}).(bool)
	return !ok || !skip
}
