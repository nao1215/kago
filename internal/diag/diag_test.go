package diag

import (
	"errors"
	"testing"
)

func TestRegistry(t *testing.T) {
	for _, e := range All() {
		found, ok := Lookup(e.Code.String())
		if !ok || found != e || e.Summary == "" || e.Detail == "" || e.Fix == "" {
			t.Fatal(e)
		}
		cause := errors.New("cause")
		err := e.Code.Errorf("context: %w", cause)
		code, ok := Of(err)
		if !ok || code != e.Code || !errors.Is(err, cause) {
			t.Fatal(err)
		}
		// Ensure keeps an existing diagnostic instead of wrapping it.
		if kept := Ensure(err, Output); !errors.Is(kept, err) || kept.Error() != err.Error() {
			t.Fatal(kept)
		}
	}
	for _, name := range []string{"KGO0000", "KGO1999", "KGO9999", "KGO20010", "2001"} {
		if _, ok := Lookup(name); ok {
			t.Fatal(name)
		}
	}
	if Ensure(nil, Output) != nil {
		t.Fatal("nil became an error")
	}
	if got := Execution.Errorf("x").Error(); got != "KGO4002: x (kago explain KGO4002)" {
		t.Fatal(got)
	}
	if got := Spec.Errorf("x").Error(); got != "KGO2002: x" {
		t.Fatal(got)
	}
}
func TestRegistrationGuard(t *testing.T) {
	for _, f := range []func(){
		func() { register(1001, "s", "d", "f") },
		func() { register(6001, "s", "d", "f") },
		func() { register(2999, "", "d", "f") },
		func() { register(2999, "s", "", "f") },
		func() { register(2999, "s", "d", "") },
		func() { register(2001, "s", "d", "f") },
		func() {
			err := (Code{}).Errorf("invalid")
			t.Errorf("unregistered code returned %v", err)
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("invalid diagnostic accepted")
				}
			}()
			f()
		}()
	}
}
