//go:build linux

package wayland

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSway serves one IPC connection: it answers each request with the
// reply reply returns for it, after first sending the events in before.
func fakeSway(t *testing.T, reply func(kind uint32, payload string) (uint32, string), before ...uint32) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		for {
			kind, payload, err := readIPC(c)
			if err != nil {
				return
			}
			for _, event := range before {
				_ = writeIPC(c, event, []byte(`{}`))
			}
			gotKind, body := reply(kind, string(payload))
			if writeIPC(c, gotKind, []byte(body)) != nil {
				return
			}
		}
	}()
	return path
}

func TestIPC_FrameRoundTrip(t *testing.T) {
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

func TestIPC_ReadRejectsBadMagicAndHugePayload(t *testing.T) {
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
func TestIPC_RequestSkipsInterleavedEvents(t *testing.T) {
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) {
		return kind, `[{"success":true}]`
	}, ipcEventWindow)
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.command(context.Background(), "floating enable", "border none"); err != nil {
		t.Fatal(err)
	}
}

func TestIPC_CommandReportsSwayError(t *testing.T) {
	var got string
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) {
		got = payload
		return kind, `[{"success":true},{"success":false,"error":"Unknown command"}]`
	})
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	err = c.command(context.Background(), "a", "b")
	if err == nil || !strings.Contains(err.Error(), "Unknown command") {
		t.Fatalf("got %v", err)
	}
	if got != "a; b" {
		t.Fatalf("sway received %q", got)
	}
}

func TestIPC_RequestHonoursDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err == nil {
			defer c.Close()
			// Read until the client gives up, never answering.
			_, _ = io.Copy(io.Discard, c)
		}
	}()
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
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

func TestIPC_TreeListsViewsWithClientRects(t *testing.T) {
	path := fakeSway(t, func(kind uint32, payload string) (uint32, string) { return kind, treeJSON })
	c, err := dialIPC(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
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

func TestIPC_SubscribeSignalsWindowEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipc.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if _, payload, err := readIPC(c); err != nil || string(payload) != `["window"]` {
			return
		}
		_ = writeIPC(c, ipcSubscribe, []byte(`{"success":true}`))
		_ = writeIPC(c, ipcEventFlag|7, []byte(`{}`))
		_ = writeIPC(c, ipcEventWindow, []byte(`{"change":"focus"}`))
	}()
	events := make(chan struct{}, 1)
	sub, done, err := subscribe(path, events)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.close()
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("no window event signalled")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not end with the connection")
	}
}
