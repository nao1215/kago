package spec

import (
	"errors"
	"fmt"
	"testing"
)

// TestAtKeepsTheCause locates an error at an object without hiding it from
// errors.Is, and locates no error at all as nil.
func TestAtKeepsTheCause(t *testing.T) {
	cause := errors.New("cause")
	var object Step
	err := fmt.Errorf("step: %w", at(&object, cause))
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is(%v, cause) = false", err)
	}
	if err.Error() != "step: cause" {
		t.Fatalf("message %q, want %q", err, "step: cause")
	}
	if err := at(&object, nil); err != nil {
		t.Fatalf("at(nil) = %v, want nil", err)
	}
}
