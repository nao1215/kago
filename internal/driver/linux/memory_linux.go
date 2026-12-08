//go:build linux

package linux

import (
	"context"
	"fmt"
	"os"

	"github.com/nao1215/kago/internal/driver/linuxhost"
)

// Memory sums RSS over a /proc process-tree snapshot, counting shared pages per process, not PSS.
func (s *session) Memory(ctx context.Context) (rss uint64, err error) {
	err = s.bounded(ctx, func(ctx context.Context) error {
		rss, err = s.memory(ctx)
		return err
	})
	return rss, err
}

func (s *session) memory(ctx context.Context) (uint64, error) {
	if s.app == nil {
		return 0, fmt.Errorf("application not launched")
	}
	// #nosec G115 -- The operating system page size is positive and fits uint64.
	rss, err := linuxhost.ResidentTree(ctx, "/proc", s.app.PID(), uint64(os.Getpagesize()))
	if err == nil {
		return rss, nil
	}
	pid := s.propertyWindow(s.window, "_NET_WM_PID")
	if pid == 0 {
		return 0, err
	}
	// The selected client belongs to the exclusively owned display, including detached launchers.
	// #nosec G115 -- The operating system page size is positive and fits uint64.
	return linuxhost.ResidentTree(ctx, "/proc", int(pid), uint64(os.Getpagesize()))
}
