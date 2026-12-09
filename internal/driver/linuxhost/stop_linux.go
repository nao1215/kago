//go:build linux

package linuxhost

import "github.com/nao1215/kago/internal/process"

// Gone reports that the launched process app and every process left in its
// process group exited. A launcher that exits after starting the application
// in its group is not gone.
func Gone(app *process.Child) bool {
	return app != nil && !app.Running()
}
