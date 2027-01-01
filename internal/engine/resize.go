package engine

import (
	"context"
	"errors"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
)

// resize waits for the last input even without an idle probe. Only the
// driver operation is bounded by app.timeout. Settling has its own deadline.
func (e *execution) resize(ctx context.Context, size [2]int) error {
	timeout := driver.OperationTimeout(ctx)
	if err := e.fenceInput(ctx, timeout); err != nil {
		return err
	}
	if err := e.idleForInput(ctx); err != nil {
		return err
	}
	request, cancel := context.WithTimeout(ctx, timeout)
	err := e.device.Resize(request, size[0], size[1])
	cancel()
	if err != nil {
		var refused *gui.SizeError
		if errors.As(err, &refused) {
			return diag.WindowSize.Errorf("resize: %w", err)
		}
		return err
	}
	e.frames.size = size
	if err := e.stable(ctx, e.settling); err != nil {
		return err
	}
	// Some clients restore a fixed size after accepting the initial request.
	if got, want := e.frames.last.Rect.Size(), e.deviceSize(); got != want {
		return diag.WindowSize.Errorf("resize requested %dx%d (%dx%d device pixels), observed client %dx%d device pixels after settling", size[0], size[1], want.X, want.Y, got.X, got.Y)
	}
	return nil
}
