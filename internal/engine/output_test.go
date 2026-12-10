package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/spec"
)

// TestWaitOutputWaitsForTheApplicationToWrite checks that an output wait
// ends when the application writes a matching line, also one written after
// the wait began, and that a timeout quotes the end of the output.
func TestWaitOutputWaitsForTheApplicationToWrite(t *testing.T) {
	for _, test := range []struct {
		name    string
		pattern string
		want    string
	}{
		{"written later", "saved [0-9]+ files", ""},
		{"never written", "could not save", "did not match within 200ms"},
	} {
		t.Run(test.name, func(t *testing.T) {
			suite, options := makeSpec(t)
			options.Update = true
			suite.Scenarios[0].Steps = append([]spec.Step{{Wait: &spec.Wait{Output: test.pattern, Timeout: dur("200ms")}}}, suite.Scenarios[0].Steps...)
			device := newFake()
			device.Output()
			device.launchHook = func(driver.App) {
				go func() {
					<-time.After(50 * time.Millisecond)
					if _, err := device.output.Write([]byte("loaded\nsaved 3 files\n")); err != nil {
						t.Error(err)
					}
				}()
			}
			r := runFake(t, suite, options, device)
			if test.want == "" {
				if r.Error != "" {
					t.Fatal(r.Error)
				}
				return
			}
			if !strings.Contains(r.Error, test.want) || !strings.Contains(r.Error, `saved 3 files\n`) {
				t.Fatalf("error %q, want %q and the end of the output", r.Error, test.want)
			}
		})
	}
}

// TestTailKeepsWholeCharacters checks that the quoted end of an output starts
// on a whole character, so %q never shows half of one as \x bytes.
func TestTailKeepsWholeCharacters(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"four", "four"},
		{"abcdef", "...cdef"},
		{"a日本語", "...語"}, // the last 4 bytes start with the end of the second character
		{"日本語", "...語"},  // the last 4 bytes start inside the second character
	} {
		if got := tail(c.text, 4); got != c.want {
			t.Errorf("tail(%q, 4) = %q, want %q", c.text, got, c.want)
		}
	}
}
