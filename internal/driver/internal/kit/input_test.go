package kit

import (
	"testing"

	"github.com/nao1215/kago/internal/gui"
)

// TestPointerPoints accepts the values each pointer action needs and names
// what is missing otherwise; a kind it does not know is left to the driver.
func TestPointerPoints(t *testing.T) {
	for _, tc := range []struct {
		in   gui.Input
		want string
	}{
		{gui.Input{Kind: gui.Click}, "pointer action needs coordinates"},
		{gui.Input{Kind: gui.Move, Points: []int{1}}, "pointer action needs coordinates"},
		{gui.Input{Kind: gui.Drag, Points: []int{1, 2}}, "drag needs four coordinates"},
		{gui.Input{Kind: gui.Wheel, Points: []int{1, 2}}, "wheel needs three values"},
		{gui.Input{Kind: gui.Wheel, Points: []int{1, 2, 3, 4}}, "wheel needs three values"},
		{gui.Input{Kind: gui.Click, Points: []int{1, 2}}, ""},
		{gui.Input{Kind: gui.Drag, Points: []int{1, 2, 3, 4}}, ""},
		{gui.Input{Kind: gui.Wheel, Points: []int{1, 2, -3}}, ""},
		{gui.Input{Kind: "hover", Points: []int{1, 2}}, ""},
	} {
		p, err := PointerPoints(tc.in)
		if tc.want == "" && (err != nil || len(p) != len(tc.in.Points)) || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Errorf("%+v: %v %v, want %q", tc.in, p, err, tc.want)
		}
	}
}

// TestSelectsActive selects the subject for "" and subject, the active
// window for active, and rejects any other selection.
func TestSelectsActive(t *testing.T) {
	for w, want := range map[gui.Window]bool{"": false, gui.Subject: false, gui.Active: true} {
		if got, err := SelectsActive(w); err != nil || got != want {
			t.Errorf("%q: %t %v", w, got, err)
		}
	}
	if _, err := SelectsActive("popup"); err == nil || err.Error() != `unknown window selection "popup"` {
		t.Fatal(err)
	}
}
