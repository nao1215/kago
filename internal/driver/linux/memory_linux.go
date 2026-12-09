//go:build linux

package linux

import (
	"context"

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
	rss, err := linuxhost.Memory(ctx, s.app)
	if err == nil || s.app == nil {
		return rss, err
	}
	pid := s.propertyWindow(s.window, "_NET_WM_PID")
	if pid == 0 {
		return 0, err
	}
	// The selected client belongs to the exclusively owned display, including detached launchers.
	return linuxhost.Resident(ctx, int(pid))
}

// Output returns the application's output and its change notifications.
func (s *session) Output() (string, <-chan struct{}) { return s.appLog.String(), s.appLog.Changed }
