//go:build linux

package linuxhost

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
	"github.com/nao1215/kago/internal/wlwire"
	"golang.org/x/sys/unix"
)

// compositor answers a client on a socket: it advertises the globals a
// selection needs, says a sync is done and keeps the requests it reads.
type compositor struct {
	t      *testing.T
	conn   *wlwire.Conn
	mimes  []string
	source uint32
	set    chan struct{}
}

// check reports a failure of f, on any goroutine.
func (c *compositor) check(f func() error) {
	if err := f(); err != nil {
		c.t.Error(err)
	}
}

// startCompositor listens as display in a fresh runtime directory.
func startCompositor(t *testing.T) (*compositor, string) {
	t.Helper()
	runtime := t.TempDir()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(runtime, "display"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	c := &compositor{t: t, set: make(chan struct{})}
	go func() {
		defer c.check(listener.Close)
		socket, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		c.conn = wlwire.NewConn(socket)
		c.serve()
	}()
	return c, runtime
}

// serve reads requests, which have the form of events, until the client leaves.
func (c *compositor) serve() {
	names := map[uint32]string{}
	objects := map[uint32]string{wlwire.DisplayID: "wl_display"}
	for {
		msg, err := c.conn.Read()
		if err != nil {
			return
		}
		r := wlwire.Reader{B: msg.Body}
		switch object := objects[msg.Sender]; {
		case object == "wl_display" && msg.Opcode == wlwire.DisplaySync:
			callback := r.Uint()
			c.check(func() error { return c.conn.Send(callback, 0, (&wlwire.Args{}).Uint(0)) })
			if c.source != 0 {
				close(c.set)
			}
		case object == "wl_display":
			registry := r.Uint()
			objects[registry] = "wl_registry"
			for i, iface := range []string{"wl_seat", "zwlr_data_control_manager_v1"} {
				name := uint32(i + 1)
				names[name] = iface
				c.check(func() error {
					return c.conn.Send(registry, 0, (&wlwire.Args{}).Uint(name).String(iface).Uint(2))
				})
			}
		case object == "wl_registry":
			name := r.Uint()
			_, _ = r.String(), r.Uint()
			objects[r.Uint()] = names[name]
		case object == "zwlr_data_control_manager_v1" && msg.Opcode == dataManagerCreateSource:
			objects[r.Uint()] = "source"
		case object == "zwlr_data_control_manager_v1":
			objects[r.Uint()] = "device"
		case object == "source":
			c.mimes = append(c.mimes, r.String())
		case object == "device":
			c.source = r.Uint()
		}
	}
}

// ask has the client write the format mime and returns the end to read.
func (c *compositor) ask(mime string) *os.File {
	c.t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.conn.Send(c.source, dataSourceEventSend, (&wlwire.Args{}).String(mime).FD(int(write.Fd()))); err != nil {
		c.t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { c.check(read.Close) })
	return read
}

func openSelection(t *testing.T, content driver.Clipboard) (*selection, *compositor) {
	t.Helper()
	c, runtime := startCompositor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := newSelection(ctx, runtime, "display", content)
	if err != nil {
		t.Fatal(err)
	}
	<-c.set
	t.Cleanup(func() { c.check(s.close) })
	return s, c
}

func readAll(t *testing.T, file *os.File) []byte {
	t.Helper()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSelectionServesEveryFormat(t *testing.T) {
	_, c := openSelection(t, driver.Clipboard{Files: []string{"/tmp/a b.png", "/tmp/絵.png"}})
	for mime, want := range map[string]string{
		"text/uri-list":                "file:///tmp/a%20b.png\r\nfile:///tmp/%E7%B5%B5.png\r\n",
		"x-special/gnome-copied-files": "copy\nfile:///tmp/a%20b.png\nfile:///tmp/%E7%B5%B5.png",
		"UTF8_STRING":                  "/tmp/a b.png\n/tmp/絵.png",
		"image/png":                    "",
	} {
		if got := string(readAll(t, c.ask(mime))); got != want {
			t.Errorf("%s = %q, want %q", mime, got, want)
		}
	}
	if c.mimes[0] != "text/uri-list" {
		t.Errorf("offered %q first", c.mimes[0])
	}
}

// A picture larger than a pipe reaches one reader while another, which never
// reads, keeps its own waiting; closing the selection ends that one too.
func TestSelectionIsNotHeldUpByAReader(t *testing.T) {
	picture := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	s, c := openSelection(t, driver.Clipboard{PNG: picture})
	idle := c.ask("image/png")
	if got := readAll(t, c.ask("image/png")); !bytes.Equal(got, picture) {
		t.Fatalf("read %d bytes, want %d", len(got), len(picture))
	}
	closed := make(chan error, 1)
	go func() { closed <- s.close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close waits for a reader that does not read")
	}
	if _, err := unix.FcntlInt(idle.Fd(), unix.F_GETFD, 0); err != nil {
		t.Fatal(err)
	}
}

// Another owner of the clipboard ends the selection's goroutine.
func TestSelectionEndsWhenReplaced(t *testing.T) {
	s, c := openSelection(t, driver.Clipboard{Text: "a"})
	if err := c.conn.Send(c.source, dataSourceEventCancel, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the selection still serves")
	}
}

func TestSelectionNeedsDataControl(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := newSelection(ctx, t.TempDir(), "display", driver.Clipboard{Text: "a"}); err == nil {
		t.Fatal("a selection without a compositor")
	}
}

// Who reads one selection gets all of it, though another took its place.
func TestReplacedSelectionFinishesItsReaders(t *testing.T) {
	picture := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	s, c := openSelection(t, driver.Clipboard{PNG: picture})
	reader := c.ask("image/png")
	first := make([]byte, 16)
	if _, err := io.ReadFull(reader, first); err != nil {
		t.Fatal(err)
	}
	if err := c.conn.Send(c.source, dataSourceEventCancel, nil); err != nil {
		t.Fatal(err)
	}
	<-s.done
	if got := append(first, readAll(t, reader)...); !bytes.Equal(got, picture) {
		t.Fatalf("read %d bytes, want %d", len(got), len(picture))
	}
}

// A client may have a file written to in place of a pipe.
func TestSelectionWritesToAFile(t *testing.T) {
	_, c := openSelection(t, driver.Clipboard{Text: "to a file"})
	path := filepath.Join(t.TempDir(), "pasted")
	file, err := os.Create(path) // #nosec G304 -- A file of the test.
	if err != nil {
		t.Fatal(err)
	}
	if err := c.conn.Send(c.source, dataSourceEventSend, (&wlwire.Args{}).String("text/plain").FD(int(file.Fd()))); err != nil {
		t.Fatal(err)
	}
	c.check(file.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := kit.Poll(ctx, PollInterval, func() (bool, error) {
		data, err := os.ReadFile(path) // #nosec G304 -- A file of the test.
		return string(data) == "to a file", err
	}, func(err error) error { return err }); err != nil {
		t.Fatalf("the file stays empty: %v", err)
	}
}
