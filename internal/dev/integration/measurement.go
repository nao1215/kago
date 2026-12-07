//go:build e2e && linux

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// latencySlack bounds how much later than the application's own redraw kago
// may report it: delivering the key before the application reads it, and
// observing the redraw. On CI both took under 2ms in 138 samples, while the
// runner sometimes stalled the application or the X server for hundreds of
// milliseconds, which a fixed bound on the measured duration cannot tell
// from a measurement that includes the quiet period or a hold.
const latencySlack = 100 * time.Millisecond

func validateMetricsFile(t *testing.T, path string) {
	t.Helper()
	schema, err := jsonschema.NewCompiler().Compile("../../engine/testdata/himorime-metrics.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The metrics file belongs to the test.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(document); err != nil {
		t.Fatal(err)
	}
	var metrics struct {
		Metrics []struct{ Name string }
	}
	if err := json.Unmarshal(data, &metrics); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, metric := range metrics.Metrics {
		name := metric.Name
		if seen[name] {
			t.Fatal("duplicate metric", name)
		}
		seen[name] = true
	}
	if len(seen) != 3 || !seen["measurement.delayed"] || !seen["measurement.delayed.rss"] || !seen["measurement.rss_end"] {
		t.Fatal("metric namespace changed", seen)
	}
}

// verifyLatency compares measured, the samples of a scenario in order, with
// the testapp's timeline, which records when it read each delayed redraw key
// (input) and when it wrote idle and drew the redraw. The last samples pair
// with the last keys, because a scenario may press a delayed redraw key
// before its measured ones. kago's measurement starts before the key is read
// and ends after the end event, and adds no more than latencySlack.
func verifyLatency(t *testing.T, path, end string, measured ...time.Duration) {
	t.Helper()
	// #nosec G304 -- The timeline is inside this test's temporary directory.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var spans []time.Duration
	var input int64
	for line := range strings.Lines(string(data)) {
		var event string
		var nanos int64
		if _, err := fmt.Sscanf(line, "%s %d", &event, &nanos); err != nil {
			t.Fatal(err)
		}
		switch {
		case event == "input":
			input = nanos
		case event == end && input != 0:
			spans = append(spans, time.Duration(nanos-input))
			input = 0
		}
	}
	if len(spans) < len(measured) {
		t.Fatalf("incomplete testapp timeline for %d samples:\n%s", len(measured), data)
	}
	spans = spans[len(spans)-len(measured):]
	for i, m := range measured {
		// Separate processes read the wall clock, so allow a millisecond of skew.
		if m < spans[i]-time.Millisecond || m > spans[i]+latencySlack {
			t.Fatalf("sample %d measured %s, the testapp took %s from reading the key to %s", i+1, m, spans[i], end)
		}
	}
}
