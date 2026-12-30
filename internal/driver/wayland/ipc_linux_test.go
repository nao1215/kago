//go:build linux

package wayland

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/driver/internal/linuxhost"
)

// closing closes with close when the test ends; closing something the
// test already closed is not an error.
func closing(t testing.TB, close func() error) {
	t.Helper()
	t.Cleanup(func() {
		if err := close(); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
}

// socketPath returns a path for a Unix socket named name in a new directory
// that is removed when the test ends. It is not under t.TempDir, whose name
// holds the test's: a long test name under a deep TMPDIR, such as the one a
// mutation run gives, makes the path longer than the 108 bytes a socket
// address can hold, and bind fails.
func socketPath(t testing.TB, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "kago")
	if err != nil {
		t.Fatal(err)
	}
	closing(t, func() error { return os.RemoveAll(dir) })
	return filepath.Join(dir, name)
}

// background runs f on its own goroutine and reports its error when the
// test ends, after f returned.
func background(t testing.TB, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	t.Cleanup(func() {
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
			t.Error(err)
		}
	})
}

// fakeSway serves IPC connections: it answers each request with the reply
// reply returns for it, after first sending the events in before. It
// accepts the connection a request dials again after a failure.
func fakeSway(t *testing.T, reply func(kind uint32, payload string) (uint32, string), before ...uint32) string {
	t.Helper()
	path := socketPath(t, "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	background(t, func() error {
		return serve(listener, func(c net.Conn) error {
			for {
				kind, payload, err := readIPC(c)
				if err != nil {
					return err
				}
				for _, event := range before {
					if err := writeIPC(c, event, []byte(`{}`)); err != nil {
						return err
					}
				}
				gotKind, body := reply(kind, string(payload))
				if err := writeIPC(c, gotKind, []byte(body)); err != nil {
					return err
				}
			}
		})
	})
	// Registered after background, so the listener closes before the test
	// waits for it.
	closing(t, listener.Close)
	return path
}

// serve runs handle on every connection listener accepts, each on its own
// goroutine, until the listener closes. It then waits for the handlers and
// returns their errors, leaving out the ones of a peer that closed its end,
// and closes the connections.
func serve(listener net.Listener, handle func(net.Conn) error) error {
	var (
		served   sync.WaitGroup
		mu       sync.Mutex
		failures []error
	)
	for {
		c, err := listener.Accept()
		if err != nil {
			served.Wait()
			return errors.Join(append(failures, linuxhost.IgnoreClosed(err))...)
		}
		served.Add(1)
		go func() {
			defer served.Done()
			err := errors.Join(peerGone(handle(c)), linuxhost.IgnoreClosed(c.Close()))
			mu.Lock()
			defer mu.Unlock()
			failures = append(failures, err)
		}()
	}
}

// peerGone drops the error of using a connection whose peer closed it.
func peerGone(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return nil
	}
	return err
}

func TestIPCFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := writeIPC(&buf, ipcGetTree, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte(ipcMagic)) || buf.Len() != ipcHeaderSize+3 {
		t.Fatalf("frame %q", buf.Bytes())
	}
	kind, payload, err := readIPC(&buf)
	if err != nil || kind != ipcGetTree || string(payload) != "abc" {
		t.Fatalf("got %d %q %v", kind, payload, err)
	}
}

func TestIPCReadRejectsBadMagicAndHugePayload(t *testing.T) {
	bad := append([]byte("i4-ipc"), make([]byte, 8)...)
	if _, _, err := readIPC(bytes.NewReader(bad)); err == nil {
		t.Fatal("accepted a frame without the magic")
	}
	huge := []byte(ipcMagic)
	huge = binary.NativeEndian.AppendUint32(huge, ipcMaxPayload+1)
	huge = binary.NativeEndian.AppendUint32(huge, ipcGetTree)
	if _, _, err := readIPC(bytes.NewReader(huge)); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("got %v, want a size error", err)
	}
}

// A reply arrives after events sway interleaves on the same connection.
func TestIPCRequestSkipsInterleavedEvents(t *testing.T) {
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) {
		return kind, `[{"success":true}]`
	}, ipcEventWindow)
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	if err := c.command(context.Background(), "floating enable", "border none"); err != nil {
		t.Fatal(err)
	}
}

func TestIPCCommandReportsSwayError(t *testing.T) {
	var got string
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) {
		got = payload
		return kind, `[{"success":true},{"success":false,"error":"Unknown command"}]`
	})
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	err = c.command(context.Background(), "a", "b")
	if err == nil || !strings.Contains(err.Error(), "Unknown command") {
		t.Fatalf("got %v", err)
	}
	if got != "a; b" {
		t.Fatalf("sway received %q", got)
	}
}

func TestIPCRequestHonoursDeadline(t *testing.T) {
	path := socketPath(t, "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, listener.Close)
	background(t, func() (err error) {
		c, err := listener.Accept()
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, linuxhost.IgnoreClosed(c.Close())) }()
		// Read until the client gives up, never answering.
		_, err = io.Copy(io.Discard, c)
		return err
	})
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.tree(ctx); err == nil {
		t.Fatal("tree succeeded without a reply")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("tree waited %v past its deadline", elapsed)
	}
}

const treeJSON = `{"id":1,"type":"root","nodes":[{"id":2,"type":"output","name":"HEADLESS-1","nodes":[
 {"id":3,"type":"workspace","nodes":[{"id":4,"type":"con","pid":0,"nodes":[]}],
  "floating_nodes":[
   {"id":10,"type":"floating_con","pid":42,"app_id":"rosier","name":"rosier","focused":false,
    "rect":{"x":0,"y":0,"width":1280,"height":800},"window_rect":{"x":0,"y":0,"width":1280,"height":800}},
   {"id":11,"type":"floating_con","pid":42,"app_id":"rosier","name":"pip","focused":true,
    "rect":{"x":900,"y":500,"width":382,"height":242},"window_rect":{"x":1,"y":1,"width":380,"height":240}}]}]}]}`

func TestIPCTreeListsViewsWithClientRects(t *testing.T) {
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) { return kind, treeJSON })
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	root, err := c.tree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	views := root.views()
	if len(views) != 2 || views[0].ID != 10 || views[1].ID != 11 {
		t.Fatalf("views %+v", views)
	}
	if got, want := views[1].client(), (rect{X: 901, Y: 501, Width: 380, Height: 240}); got != want {
		t.Fatalf("client rect %+v, want %+v", got, want)
	}
}

func TestIPCSubscribeSignalsWindowEvents(t *testing.T) {
	path := socketPath(t, "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, listener.Close)
	background(t, func() (err error) {
		c, err := listener.Accept()
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, linuxhost.IgnoreClosed(c.Close())) }()
		if _, payload, err := readIPC(c); err != nil || string(payload) != `["window"]` {
			return fmt.Errorf("subscribe request %q: %w", payload, err)
		}
		return errors.Join(
			writeIPC(c, ipcSubscribe, []byte(`{"success":true}`)),
			writeIPC(c, ipcEventFlag|7, []byte(`{}`)),
			writeIPC(c, ipcEventWindow, []byte(`{"change":"focus"}`)),
		)
	})
	events := make(chan struct{}, 1)
	sub, listen, err := subscribe(context.Background(), path, events)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, sub.close)
	done := make(chan error, 1)
	go func() { done <- listen() }()
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("no window event signalled")
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("subscription ended with %v, want end of file", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not end with the connection")
	}
}

// A reply that arrives after its request gave up never answers a later
// request: each request gets the reply to its own payload.
func TestIPCRequestAfterDeadlineGetsItsOwnReply(t *testing.T) {
	path := socketPath(t, "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var first sync.Once
	background(t, func() error {
		return serve(listener, func(c net.Conn) error {
			hold := false
			first.Do(func() { hold = true })
			for {
				kind, payload, err := readIPC(c)
				if err != nil {
					return err
				}
				if hold {
					<-release
					hold = false
				}
				// Echo the payload, so a reply names its request.
				if err := writeIPC(c, kind, payload); err != nil {
					return err
				}
			}
		})
	})
	closing(t, listener.Close)
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	closing(t, c.close)
	late, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.request(late, ipcRunCommand, "first"); err == nil {
		t.Fatal("the held request succeeded")
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := c.request(ctx, ipcRunCommand, "second")
	if err != nil || string(reply) != "second" {
		t.Fatalf("the next request got %q, %v; want its own reply", reply, err)
	}
}

// treeServer sends one reply per GET_TREE on an in-memory connection.
func treeServer(t testing.TB, replies ...string) (*ipc, *atomic.Int64) {
	t.Helper()
	client, server := net.Pipe()
	count := new(atomic.Int64)
	background(t, func() (err error) {
		defer func() { err = errors.Join(err, server.Close()) }()
		for {
			kind, _, err := readIPC(server)
			if err != nil {
				return err
			}
			if kind != ipcGetTree {
				return fmt.Errorf("unexpected request %d", kind)
			}
			idx := (count.Add(1) - 1) % int64(len(replies))
			if err := writeIPC(server, kind, []byte(replies[idx])); err != nil {
				return err
			}
		}
	})
	c := &ipc{socket: client}
	closing(t, c.close)
	return c, count
}

func TestTreeReusesOnlyIdenticalFreshReplies(t *testing.T) {
	moved := strings.ReplaceAll(treeJSON, `"x":900`, `"x":901`)
	large := treeJSON + strings.Repeat(" ", 64<<10)
	replies := []string{"", treeJSON, treeJSON, moved, moved, "{", large, large, treeJSON}
	c, requests := treeServer(t, replies...)
	var previous node
	for i, reply := range replies {
		var want node
		wantErr := json.Unmarshal([]byte(reply), &want)
		got, err := c.tree(t.Context())
		if requests.Load() != int64(i+1) {
			t.Fatalf("lookup %d did not request its own tree", i+1)
		}
		if (err != nil) != (wantErr != nil) || !reflect.DeepEqual(got, want) {
			t.Fatalf("lookup %d got %+v, %v, want %+v, %v", i+1, got, err, want, wantErr)
		}
		if len(previous.Nodes) > 0 && len(got.Nodes) > 0 {
			reused := &previous.Nodes[0] == &got.Nodes[0]
			if wantReuse := i == 2 || i == 4; reused != wantReuse {
				t.Errorf("lookup %d reused decoded nodes = %t, want %t", i+1, reused, wantReuse)
			}
		}
		previous = got
	}
	if err := c.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.tree(t.Context()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("lookup after close returned %v", err)
	}
}

func BenchmarkSwayTree(b *testing.B) {
	for _, tc := range []struct {
		name    string
		replies []string
	}{
		{"repeat", []string{treeJSON}},
		{"move", []string{treeJSON, strings.ReplaceAll(treeJSON, `"x":900`, `"x":901`)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			c, _ := treeServer(b, tc.replies...)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := c.tree(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
