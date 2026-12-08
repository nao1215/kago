//go:build linux

package linuxhost

import (
	"context"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	"golang.org/x/sys/unix"
)

// closeGrace is how long Stop waits after the close request before it signals.
const closeGrace = time.Second

// Stop ends app for a driver. Unless the engine asked the application to
// quit (quit is its grace), it sends request through ask, which returns how
// many windows accepted it, and waits closeGrace. It then waits until every
// process of the group exited and stops the group. A launcher that exited
// does not end the wait while the application it started is left in the
// group, and a signal sent to that application is reported. An application
// with no window that accepts the request is stopped at once. An application
// that exited before any signal reports the exit status of the launched
// process or the signal that ended it, and so does a launched process that
// ended before the signals Stop sent to the processes it left.
func Stop(ctx context.Context, app *process.Child, quit time.Duration, request string, ask func() (int, error)) (driver.Exit, error) {
	if app == nil {
		return driver.Exit{}, nil
	}
	var exit driver.Exit
	grace := quit
	if quit == 0 {
		exit.Request, exit.Grace, grace = request, closeGrace, closeGrace
		sent, err := ask()
		if err != nil {
			return exit, err
		}
		if sent == 0 {
			grace, exit.Unrequested = 0, true
		}
	}
	wait, cancel := context.WithTimeout(ctx, grace)
	defer cancel()
	app.AwaitExit(wait)
	terminated, killed, err := app.Stop()
	switch {
	case killed:
		exit.Signal = "SIGTERM, then SIGKILL"
	case terminated:
		exit.Signal = "SIGTERM"
	}
	// The launched process exited before kago signaled: its own status counts.
	if code, signal, exited := app.OwnStatus(); exited {
		exit.Code = code
		if signal != 0 {
			exit.Crash = unix.SignalName(signal)
		}
	}
	return exit, err
}

// Gone reports that the launched process app and every process left in its
// process group exited. A launcher that exits after starting the application
// in its group is not gone.
func Gone(app *process.Child) bool {
	return app != nil && !app.Running()
}
