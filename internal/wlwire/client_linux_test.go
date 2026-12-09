//go:build linux

package wlwire

import (
	"strings"
	"testing"
)

// A global the compositor removes can no longer be bound.
func TestClientForgetsARemovedGlobal(t *testing.T) {
	c, _ := socketPair(t)
	w := NewClient(c)
	w.registry = 2
	w.Handle(w.registry, w.onRegistry)
	global := Message{Sender: w.registry, Opcode: registryEventGlobal, Body: (&Args{}).Uint(7).String("wl_seat").Uint(8).Bytes()}
	if err := w.Deliver(global); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Bind("wl_seat", 5); err != nil {
		t.Fatal(err)
	}
	remove := Message{Sender: w.registry, Opcode: registryEventRemove, Body: (&Args{}).Uint(7).Bytes()}
	if err := w.Deliver(remove); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Bind("wl_seat", 5); err == nil || !strings.Contains(err.Error(), "does not offer wl_seat") {
		t.Fatalf("Bind after the removal: %v", err)
	}
}

func TestClientReportsAProtocolError(t *testing.T) {
	w := NewClient(nil)
	err := w.Deliver(Message{Sender: DisplayID, Opcode: displayEventError, Body: (&Args{}).Uint(3).Uint(1).String("invalid arguments").Bytes()})
	if err == nil || err.Error() != "wayland protocol error on object 3 (code 1): invalid arguments" {
		t.Fatalf("Deliver = %v", err)
	}
}
