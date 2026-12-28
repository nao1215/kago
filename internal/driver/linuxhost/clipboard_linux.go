//go:build linux

package linuxhost

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/wlwire"
	"golang.org/x/sys/unix"
)

// Request and event opcodes of zwlr_data_control_manager_v1, its device and
// its source.
const (
	dataManagerCreateSource = 0
	dataManagerGetDevice    = 1
	dataDeviceSetSelection  = 0
	dataSourceOffer         = 0
	dataSourceEventSend     = 0
	dataSourceEventCancel   = 1
)

// clipboardWrite bounds how long an application may take to read what it
// asked for; one that stops reading must not keep a writer for good.
const clipboardWrite = 30 * time.Second

// offer is one format of a selection.
type offer struct {
	mime string
	data []byte
}

// offers are the formats a Linux desktop offers for c, the preferred first:
// those of a browser's "Copy image", of GNOME's file manager and of a text
// field.
func offers(c driver.Clipboard) []offer {
	text := func(s string) []offer {
		mimes := []string{"text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "TEXT"}
		if !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) {
			// Latin-1 by definition, so only what is the same in UTF-8.
			mimes = append(mimes, "STRING")
		}
		all := make([]offer, len(mimes))
		for i, mime := range mimes {
			all[i] = offer{mime, []byte(s)}
		}
		return all
	}
	switch {
	case c.PNG != nil:
		return []offer{{"image/png", c.PNG}}
	case len(c.Files) > 0:
		uris := make([]string, len(c.Files))
		for i, path := range c.Files {
			uris[i] = (&url.URL{Scheme: "file", Path: path}).String()
		}
		return append([]offer{
			{"text/uri-list", []byte(strings.Join(uris, "\r\n") + "\r\n")},
			{"x-special/gnome-copied-files", []byte("copy\n" + strings.Join(uris, "\n"))},
		}, text(c.PathText())...)
	default:
		return text(c.Text)
	}
}

// selection owns the clipboard of one compositor until something else is
// copied or it is closed. It has a connection of its own, which only its
// goroutine reads once the selection is set.
type selection struct {
	w       *wlwire.Client
	source  uint32
	offers  []offer
	stopped context.Context
	stop    context.CancelFunc
	writers sync.WaitGroup
	done    chan struct{}
	// mu guards failed, what went wrong while serving.
	mu     sync.Mutex
	failed error
}

// newSelection sets c as the clipboard of the compositor at display and
// serves it. When it returns, the compositor offers c to its clients.
func newSelection(ctx context.Context, runtime, display string, c driver.Clipboard) (*selection, error) {
	conn, err := wlwire.Dial(runtime, display)
	if err != nil {
		return nil, err
	}
	// A send event carries the descriptor to write to.
	conn.KeepFDs()
	stopped, stop := context.WithCancel(context.Background())
	s := &selection{w: wlwire.NewClient(conn), offers: offers(c), stopped: stopped, stop: stop, done: make(chan struct{})}
	// A cancelled run does not wait for a compositor that does not answer.
	interrupt := context.AfterFunc(ctx, func() { s.interrupt() })
	err = s.set(ctx)
	interrupt()
	if err != nil {
		stop()
		s.writers.Wait()
		return nil, fmt.Errorf("clipboard: %w", errors.Join(err, conn.Close()))
	}
	go s.serve()
	return s, nil
}

// interrupt ends a read of the connection. A socket that cannot be woken
// is closed already, or fails with the deadline of the operation.
func (s *selection) interrupt() {
	if err := s.w.C.Socket().SetReadDeadline(time.Now()); err != nil {
		s.stop()
	}
}

func (s *selection) set(ctx context.Context) error {
	if err := s.w.Start(ctx); err != nil {
		return err
	}
	seat, err := s.w.Bind("wl_seat", 1)
	if err != nil {
		return err
	}
	manager, err := s.w.Bind("zwlr_data_control_manager_v1", 1)
	if err != nil {
		return err
	}
	device := s.w.C.NewID()
	if err := s.w.C.Send(manager, dataManagerGetDevice, (&wlwire.Args{}).Uint(device).Uint(seat)); err != nil {
		return err
	}
	s.source = s.w.C.NewID()
	s.w.Handle(s.source, s.onSource)
	if err := s.w.C.Send(manager, dataManagerCreateSource, (&wlwire.Args{}).Uint(s.source)); err != nil {
		return err
	}
	for _, o := range s.offers {
		if err := s.w.C.Send(s.source, dataSourceOffer, (&wlwire.Args{}).String(o.mime)); err != nil {
			return err
		}
	}
	if err := s.w.C.Send(device, dataDeviceSetSelection, (&wlwire.Args{}).Uint(s.source)); err != nil {
		return err
	}
	return s.w.Roundtrip(ctx)
}

// serve answers the clients that paste until the selection is replaced,
// closed or loses its compositor. It closes the connection itself: a close
// under a read could miss a descriptor that arrives with it.
func (s *selection) serve() {
	defer close(s.done)
	for s.w.Dispatch(s.stopped) == nil {
	}
	s.keep(IgnoreClosed(s.w.Close()))
}

// keep remembers a failure for close to report.
func (s *selection) keep(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = errors.Join(s.failed, err)
}

// errReplaced ends serve once another selection took this one's place.
var errReplaced = errors.New("the clipboard has another owner")

func (s *selection) onSource(msg wlwire.Message) error {
	switch msg.Opcode {
	case dataSourceEventSend:
		r := wlwire.Reader{B: msg.Body}
		mime := r.String()
		fd, err := s.w.C.TakeFD()
		if err != nil {
			return err
		}
		if r.Err != nil {
			return errors.Join(r.Err, unix.Close(fd))
		}
		s.write(mime, fd)
	case dataSourceEventCancel:
		return errReplaced
	}
	return nil
}

// write sends the format mime to fd, which it owns, without holding serve: a
// picture is larger than a pipe, and the reader may take its time.
func (s *selection) write(mime string, fd int) {
	var data []byte
	for _, o := range s.offers {
		if o.mime == mime {
			data = o.data
		}
	}
	s.writers.Add(1)
	go func() {
		defer s.writers.Done()
		s.keep(s.writeTo(fd, data))
	}()
}

// writeTo writes data to fd and closes it. A reader that went away, that
// takes longer than clipboardWrite or that the selection did not outlive is
// no failure of the selection.
func (s *selection) writeTo(fd int, data []byte) (err error) {
	// Only a non-blocking descriptor takes a deadline.
	if err := unix.SetNonblock(fd, true); err != nil {
		return errors.Join(err, unix.Close(fd))
	}
	file := os.NewFile(uintptr(fd), "clipboard")
	defer func() { err = errors.Join(err, file.Close()) }()
	if err := file.SetWriteDeadline(time.Now().Add(clipboardWrite)); errors.Is(err, os.ErrNoDeadline) {
		// A regular file, which never blocks.
		_, err = file.Write(data)
		return err
	} else if err != nil {
		return err
	}
	var interrupted error
	woken := make(chan struct{})
	stop := context.AfterFunc(s.stopped, func() {
		defer close(woken)
		interrupted = file.SetWriteDeadline(time.Now())
	})
	_, err = file.Write(data)
	if !stop() {
		<-woken
	}
	if errors.Is(err, unix.EPIPE) || errors.Is(err, os.ErrDeadlineExceeded) {
		err = nil
	}
	return errors.Join(err, interrupted)
}

// close gives up the selection and waits for its goroutines.
func (s *selection) close() error {
	s.stop()
	s.interrupt()
	<-s.done
	s.writers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}

// SetClipboard puts c on the clipboard of the private compositor whose
// Wayland socket is display.
func (h *Host) SetClipboard(ctx context.Context, display string, c driver.Clipboard) error {
	next, err := newSelection(ctx, h.Runtime, display, c)
	if err != nil {
		return err
	}
	before := h.selection
	h.selection = next
	if before == nil {
		return nil
	}
	// Who still reads the one before gets the rest of it. It has let go of
	// its connection with the new one, and ends with its last reader.
	h.replaced = append(h.replaced, before)
	return nil
}

// releaseClipboard ends every selection, also under a reader that has not
// finished.
func (h *Host) releaseClipboard() error {
	failures := []error{h.selection.release()}
	for _, s := range h.replaced {
		failures = append(failures, s.release())
	}
	return errors.Join(failures...)
}

// release closes s, which is nil before the first clipboard step.
func (s *selection) release() error {
	if s == nil {
		return nil
	}
	return s.close()
}
