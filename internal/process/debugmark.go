package process

import (
	"fmt"
	"os"
	"time"
)

// DebugMark appends a timestamped label to KAGO_DEBUG_TIMING. Temporary.
func DebugMark(format string, args ...any) {
	path := os.Getenv("KAGO_DEBUG_TIMING")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%d %s\n", time.Now().UnixNano(), fmt.Sprintf(format, args...))
	_ = f.Close()
}
