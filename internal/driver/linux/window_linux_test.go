//go:build linux

package linux

import (
	"testing"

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
