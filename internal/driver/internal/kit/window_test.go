package kit

import (
	"errors"
	"testing"

	"github.com/nao1215/kago/internal/driver"
)

// TestNoOtherWindow reports an application that exited during the selection
// of the active window as an exited application, with its exit status.
func TestNoOtherWindow(t *testing.T) {
	status := errors.New("exit status 3")
	err := NoOtherWindow(status)
	if !errors.Is(err, driver.ErrExited) || err.Error() != driver.Exited("window: active: application exited without a window other than the subject", status).Error() {
		t.Fatal(err)
	}
}
