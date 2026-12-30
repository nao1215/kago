package kit

import (
	"fmt"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// NoOtherWindow is the error of a selection of the active window that
// ended with the application: it exited without showing a window other
// than the subject. exit is its exit status, nil when unknown.
func NoOtherWindow(exit error) error {
	return driver.Exited(fmt.Sprintf("window: %s: application exited without a window other than the subject", gui.Active), exit)
}
