package engine

import (
	"context"
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/nao1215/kago/internal/spec"
)

// outputQuote bounds the end of the output a failed output wait quotes.
const outputQuote = 500

// waitOutput waits until the application's output since the scenario
// started matches the wait's pattern, reading it again whenever the
// application writes more.
func (e *execution) waitOutput(ctx context.Context, w spec.Wait) error {
	pattern, err := regexp.Compile(w.Output)
	if err != nil {
		return fmt.Errorf("wait.output: %w", err)
	}
	timeout := w.Timeout.Or(spec.OutputTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		text, changed := e.device.Output()
		if pattern.MatchString(text) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait.output %q: the application's output did not match within %s: %w (its output ends with %q)", w.Output, timeout, ctx.Err(), tail(text, outputQuote))
		case <-changed:
		}
	}
}

// tail returns the last n bytes of text, or fewer so that it starts on a
// whole character, behind "..." when text was longer.
func tail(text string, n int) string {
	if len(text) <= n {
		return text
	}
	start := len(text) - n
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return "..." + text[start:]
}
