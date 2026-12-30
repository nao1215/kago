package kit

import (
	"context"
	"time"

	"github.com/nao1215/kago/internal/driver"
)

// closeGrace is how long Stop waits after the close request before it ends
// the application.
const closeGrace = time.Second

// application is the launched application as Stop ends it; *process.Child
// is one, and its zero value is no application.
type application interface {
	comparable
	// AwaitExit waits until the application and every process it left
	// exited, and reports whether they did before ctx ended.
	AwaitExit(ctx context.Context) bool
	// Stop ends what is left of the application: on Unix SIGTERM, then
	// SIGKILL, to its process group, on Windows TerminateJobObject.
	Stop() (terminated, killed bool, err error)
	// Ended names the signals Stop sent and, when the launched process
	// ended before them, its exit code or what crashed it.
	Ended(terminated, killed bool) (signals string, code int, crash string)
}

// Stop ends app for a driver. Unless the engine asked the application to
// quit (quit is its grace), it sends request through ask, which returns how
// many windows accepted it, and waits closeGrace. It then waits until every
// process of the application exited and stops what is left. A launcher that
// exited does not end the wait while the application it started is left, and
// a signal sent to that application is reported. An application with no
// window that accepts the request is stopped at once. An application that
// exited before any signal reports the exit status of the launched process or
// what crashed it, and so does a launched process that ended before the
// signals Stop sent to the processes it left.
func Stop[A application](ctx context.Context, app A, quit time.Duration, request string, ask func() (int, error)) (driver.Exit, error) {
	var none A
	if app == none {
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
	exit.Signal, exit.Code, exit.Crash = app.Ended(terminated, killed)
	return exit, err
}
