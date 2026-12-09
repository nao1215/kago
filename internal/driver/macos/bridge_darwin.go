//go:build darwin

package macos

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/nao1215/kago/internal/process"
)

// bridgeScript is the JXA program osascript runs as the bridge.
//
//go:embed bridge.js
var bridgeScript []byte

// osascript runs the bridge. It ships with macOS, and the system grants the
// accessibility and screen recording permissions a GitHub runner has to it
// as it does to the shell.
const osascript = "/usr/bin/osascript"

// replyMark starts each reply line the bridge writes, as bridge.js does.
var replyMark = []byte("\x1ekago ")

// bridge talks to one osascript process that runs bridge.js: one request
// at a time, as one JSON line, answered by one reply line.
type bridge struct {
	mu      sync.Mutex
	child   *process.Child
	stdin   *os.File
	dir     string
	next    uint64
	replies chan reply
	out     replyReader
}

// reply is one reply line of the bridge.
type reply struct {
	// ID is the number of the request it answers.
	ID uint64 `json:"id"`
	// OK is the result of a request that succeeded.
	OK json.RawMessage `json:"ok"`
	// Error describes a request that failed; empty otherwise.
	Error string `json:"error"`
}

// startBridge starts the bridge from a private directory that holds its
// script; the bridge outlives ctx until close.
func startBridge(ctx context.Context) (b *bridge, err error) {
	dir, err := os.MkdirTemp("", "kago-macos-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	script := filepath.Join(dir, "bridge.js")
	if err := os.WriteFile(script, bridgeScript, 0600); err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	b = &bridge{stdin: write, dir: dir, replies: make(chan reply, 16)}
	b.out.replies = b.replies
	output, sink := io.Pipe()
	child, err := process.Start(context.WithoutCancel(ctx), osascript, []string{"-l", "JavaScript", script}, os.Environ(), dir, sink, process.Options{Stdin: read})
	// The bridge holds its own copy of the read end.
	err = errors.Join(err, read.Close())
	if err != nil {
		return nil, errors.Join(err, write.Close(), sink.Close())
	}
	b.child = child
	go b.out.read(output)
	go func() {
		// The output ends once the bridge exited and its pipe drained.
		<-child.Done()
		sink.CloseWithError(child.Wait())
	}()
	return b, nil
}

// call sends op with the fields of req and decodes the reply into out,
// which may be nil. A call that ctx ends leaves the bridge usable: the late
// reply is dropped by its number.
func (b *bridge) call(ctx context.Context, op string, req map[string]any, out any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	id := b.next
	message := map[string]any{"id": id, "op": op}
	for key, value := range req {
		if _, taken := message[key]; taken {
			return fmt.Errorf("bridge %s: the request field %q is the bridge's own", op, key)
		}
		message[key] = value
	}
	line, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if _, err := b.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("bridge %s: %w; bridge output: %s", op, err, b.out.log())
	}
	for {
		select {
		case r := <-b.replies:
			if r.ID != id {
				continue
			}
			if r.Error != "" {
				return fmt.Errorf("bridge %s: %s", op, r.Error)
			}
			if out == nil {
				return nil
			}
			return json.Unmarshal(r.OK, out)
		case <-ctx.Done():
			return fmt.Errorf("bridge %s: %w", op, ctx.Err())
		case <-b.child.Done():
			status := b.child.Wait()
			if status == nil {
				status = errors.New("exit status 0")
			}
			return fmt.Errorf("bridge %s: osascript exited: %w; bridge output: %s", op, status, b.out.log())
		}
	}
}

// close ends the bridge: closing its input ends its loop, and Stop reaps it.
func (b *bridge) close() error {
	err := b.stdin.Close()
	_, _, stopErr := b.child.Stop()
	return errors.Join(err, stopErr, os.RemoveAll(b.dir))
}

// replyReader splits the bridge's output into lines: replies go to the
// channel, any other line, such as an osascript warning, to the log.
type replyReader struct {
	mu      sync.Mutex
	other   bytes.Buffer
	replies chan<- reply
}

// read reads output until it ends. A line longer than the scanner's limit
// ends the reading: the next call then waits for its reply until the
// bridge exits or the call's context ends.
func (w *replyReader) read(output *io.PipeReader) {
	lines := bufio.NewScanner(output)
	lines.Buffer(nil, 16<<20)
	for lines.Scan() {
		line := lines.Bytes()
		body, ok := bytes.CutPrefix(line, replyMark)
		var r reply
		if !ok || json.Unmarshal(body, &r) != nil {
			w.mu.Lock()
			// The log keeps the last lines only.
			if w.other.Len() > 1<<16 {
				w.other.Reset()
			}
			w.other.Write(line)
			w.other.WriteByte('\n')
			w.mu.Unlock()
			continue
		}
		select {
		case w.replies <- r:
		default:
			// Only stale replies of abandoned calls can fill the channel.
		}
	}
	output.CloseWithError(lines.Err())
}

func (w *replyReader) log() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.other.String()
}
