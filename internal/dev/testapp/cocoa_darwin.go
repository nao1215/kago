//go:build darwin

package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nao1215/kago/internal/process"
)

// cocoaScript shows the Cocoa window of the macOS test client.
//
//go:embed cocoa.js
var cocoaScript []byte

// cocoaApp is the macOS test client: this process keeps the state and
// paints it, as the other clients do, and an osascript child running
// cocoa.js shows the frames in a Cocoa window and reports its input. The
// child stays in this process's group, which kago owns.
type cocoaApp struct {
	state           uint32
	marker          bool
	markerAnimation bool
	animation       int
	pressed         bool
	text            string
	ballast         [][]byte
	width, height   int
	ready, quit     string
	dir             string
	frames          int
	window          *os.File
	acks            *os.File
	// reply is what the acknowledgement of the input in hand names.
	reply   string
	changes chan uint32
	// second is whether the 160x120 second window is open, and
	// secondColor its colour.
	second      bool
	secondColor uint32
	// hidden is whether the main window is hidden.
	hidden bool
}

// cocoaEvent is one event cocoa.js reports.
type cocoaEvent struct {
	Kind   string  `json:"kind"`
	Button string  `json:"button"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Clicks int     `json:"clicks"`
	Mods   string  `json:"mods"`
	Time   int64   `json:"time"`
	Delta  float64 `json:"delta"`
	Down   bool    `json:"down"`
	Code   int     `json:"code"`
	Chars  string  `json:"chars"`
	W      int     `json:"w"`
	H      int     `json:"h"`
	// Win names the window that received input: main or second.
	Win string `json:"win"`
}

// eventMark starts each event line cocoa.js writes.
var eventMark = []byte("\x1ekago ")

// readEvents splits the child's output into events until it ends; other
// lines, such as osascript warnings, go to stderr.
func readEvents(output *io.PipeReader, events chan<- cocoaEvent) {
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		var e cocoaEvent
		if body, ok := bytes.CutPrefix(lines.Bytes(), eventMark); ok && json.Unmarshal(body, &e) == nil {
			events <- e
			continue
		}
		if _, err := fmt.Fprintf(os.Stderr, "%s\n", lines.Bytes()); err != nil {
			break
		}
	}
	output.CloseWithError(lines.Err())
}

func runCocoa() (err error) {
	dir, err := os.MkdirTemp("", "kago-testapp-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	script := filepath.Join(dir, "cocoa.js")
	if err := os.WriteFile(script, cocoaScript, 0600); err != nil {
		return err
	}
	a, err := newCocoaApp(dir, script)
	if err != nil {
		return err
	}
	fifo := filepath.Join(dir, "acks")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	a.window = write
	events := make(chan cocoaEvent, 64)
	output, sink := io.Pipe()
	closable := "closable"
	if os.Getenv("KAGO_DELETE") == "none" {
		closable = "fixed"
	}
	child, err := process.Start(context.Background(), "/usr/bin/osascript", []string{"-l", "JavaScript", script, strconv.Itoa(a.width), strconv.Itoa(a.height), "kago main", fifo, closable}, os.Environ(), dir, sink, process.Options{Stdin: read})
	err = errors.Join(err, read.Close())
	if err != nil {
		return errors.Join(err, write.Close(), sink.Close())
	}
	go readEvents(output, events)
	// Opening a FIFO waits for its reader, which the window opens first thing.
	// #nosec G304 -- The FIFO is inside the client's private directory.
	if a.acks, err = os.OpenFile(fifo, os.O_WRONLY, 0); err != nil {
		return errors.Join(err, write.Close(), sink.Close())
	}
	defer func() {
		// The window exits on quit; closing its input ends it too, and Stop reaps it.
		quitErr := a.send(map[string]string{"op": "quit"})
		closeErr := errors.Join(write.Close(), a.acks.Close())
		_, _, stopErr := child.Stop()
		err = errors.Join(err, quitErr, closeErr, stopErr, sink.Close())
	}()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case e := <-events:
			if err := a.event(e); err != nil {
				return err
			}
			if err := a.acknowledge(e); err != nil {
				return err
			}
		case state := <-a.changes:
			if err := a.changeState(state); err != nil {
				return err
			}
		case <-ticker.C:
			// #nosec G703 -- KAGO_QUIT explicitly selects this test process's quit file.
			if _, err := os.Stat(a.quit); a.quit != "" && err == nil {
				return nil
			}
			if err := a.tick(); err != nil {
				return err
			}
		case <-child.Done():
			return fmt.Errorf("the window process exited: %w", child.Exit())
		}
	}
}

// newCocoaApp returns the client in the state the environment asks for,
// after the splash window KAGO_SPLASH asks for.
func newCocoaApp(dir, script string) (*cocoaApp, error) {
	a := &cocoaApp{width: 320, height: 240, ready: os.Getenv("KAGO_READY"), quit: os.Getenv("KAGO_QUIT"), dir: dir, changes: make(chan uint32, 8), markerAnimation: os.Getenv("KAGO_ANIMATE_MARKER") == "1"}
	if value := os.Getenv("KAGO_INITIAL_STATE"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return nil, err
		}
		a.state = uint32(n)
	}
	if os.Getenv("KAGO_SPLASH") == "1" {
		// A splash window of its own process, gone with it, gives way to the main window.
		if err := showSplash(script, a.width, a.height); err != nil {
			return nil, err
		}
		a.state = 7
	}
	return a, nil
}

// showSplash runs cocoa.js to show a splash window until it exits.
func showSplash(script string, width, height int) error {
	child, err := process.Start(context.Background(), "/usr/bin/osascript", []string{"-l", "JavaScript", script, strconv.Itoa(width), strconv.Itoa(height), "kago main", "splash"}, os.Environ(), filepath.Dir(script), os.Stderr)
	if err != nil {
		return err
	}
	if code, signal := child.Status(); code != 0 || signal != 0 {
		return fmt.Errorf("the splash window process ended with status %d, signal %v", code, signal)
	}
	return nil
}

// acknowledge lets the window go on after an input event it waits on.
func (a *cocoaApp) acknowledge(e cocoaEvent) error {
	switch e.Kind {
	case "key", "flags", "press", "release", "motion", "wheel":
		reply := a.reply
		a.reply = ""
		_, err := a.acks.Write([]byte(reply + "\n"))
		return err
	}
	return nil
}

// send writes one command to the window process.
func (a *cocoaApp) send(command map[string]string) error {
	line, err := json.Marshal(command)
	if err != nil {
		return err
	}
	_, err = a.window.Write(append(line, '\n'))
	return err
}

// draw paints the state into a PNG the main window shows.
func (a *cocoaApp) draw() error {
	if a.width <= 0 || a.height <= 0 {
		return nil
	}
	pixels := make([]byte, a.width*a.height*4)
	paintState(pixels, a.width, a.height, a.width*4, a.state, false, a.marker)
	path, err := a.frame("frame", pixels, a.width, a.height)
	if err != nil {
		return err
	}
	return a.send(map[string]string{"op": "draw", "path": path})
}

// frame writes pixels as painted, blue, green, red and an unused byte
// each, to a PNG and returns its path. Two files of each name alternate,
// so the window never reads one being written.
func (a *cocoaApp) frame(name string, pixels []byte, width, height int) (string, error) {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i+4 <= len(pixels) && i+4 <= len(img.Pix); i += 4 {
		src, dst := pixels[i:i+4:i+4], img.Pix[i:i+4:i+4]
		dst[0], dst[1], dst[2], dst[3] = src[2], src[1], src[0], 0xff
	}
	a.frames++
	path := filepath.Join(a.dir, fmt.Sprintf("%s-%d.png", name, a.frames%2))
	// #nosec G304 -- The frame is written inside the client's private directory.
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	return path, errors.Join(png.Encode(f, img), f.Close())
}

func (a *cocoaApp) signal(value string) error {
	if a.ready == "" {
		return nil
	}
	return os.WriteFile(a.ready, []byte(value), 0600)
}

// modifierCodes names the virtual keys of the modifiers in the log.
var modifierCodes = map[int]string{0x38: "shift", 0x3C: "shift", 0x3B: "ctrl", 0x3E: "ctrl", 0x3A: "alt", 0x3D: "alt", 0x37: "super", 0x36: "super"}

func (a *cocoaApp) event(e cocoaEvent) error {
	switch e.Kind {
	case "size":
		first := a.frames == 0
		a.width, a.height = e.W, e.H
		if err := a.draw(); err != nil || !first {
			return err
		}
		return a.signal("idle")
	case "close":
		if os.Getenv("KAGO_DELETE") == "ignore" {
			return nil
		}
		return errClosed
	case "flags":
		name, ok := modifierCodes[e.Code]
		if !ok {
			return nil
		}
		verb := "released"
		if strings.Contains("+"+e.Mods+"+", "+"+name+"+") {
			verb = "pressed"
		}
		return receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#02x %s mods=%s", e.Code, verb, e.Mods))
	case "key":
		return a.key(e)
	case "press", "release":
		return a.button(e)
	case "motion":
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("motion %d %d", e.X, e.Y)); err != nil || !a.pressed {
			return err
		}
		a.state = 6
		return a.draw()
	case "wheel":
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("wheel %g %d %d mods=%s", e.Delta, e.X, e.Y, e.Mods)); err != nil || e.Delta == 0 {
			return err
		}
		a.state = 5
		if e.Delta > 0 {
			a.state = 4
		}
		return a.draw()
	}
	return nil
}

// key logs a key and handles the characters it typed as the other clients do.
func (a *cocoaApp) key(e cocoaEvent) error {
	verb := "released"
	if e.Down {
		verb = "pressed"
	}
	if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("key %#02x %s mods=%s", e.Code, verb, e.Mods)); err != nil || !e.Down {
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", "key"); err != nil {
		return err
	}
	if handled, err := a.windowKey(e); handled || err != nil {
		return err
	}
	for _, r := range e.Chars {
		if err := receipt("KAGO_INPUT_LOG", fmt.Sprintf("char %U mods=%s", r, e.Mods)); err != nil {
			return err
		}
		if !typed(r) {
			continue
		}
		a.text += string(r)
		if err := writeTyped(a.text); err != nil {
			return err
		}
		if os.Getenv("KAGO_RECORD_ONLY") == "1" {
			continue
		}
		err := a.command(r)
		if os.Getenv("KAGO_TRACE_INPUTS") == "1" {
			// Like the other clients, so the application log shows what was read.
			_, werr := fmt.Fprintf(os.Stdout, "char=%U state=%d marker=%t animation=%t reply=%q\n", r, a.state, a.marker, a.markerAnimation, a.reply)
			err = errors.Join(err, werr)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// typed reports whether r types text: control characters and the
// function keys' private-use characters type nothing.
func typed(r rune) bool {
	return r >= 0x20 && r != 0x7f && (r < 0xF700 || r > 0xF8FF)
}

// button logs a press or release; a left press paints state 2 and a right
// press state 3.
func (a *cocoaApp) button(e cocoaEvent) error {
	err := errors.Join(
		receipt("KAGO_INPUT_LOG", fmt.Sprintf("button %s %s %d %d mods=%s time=%d", e.Button, e.Kind, e.X, e.Y, e.Mods, e.Time)),
		receipt("KAGO_POINTER_EVENTS", fmt.Sprintf("%s %d %d", e.Kind, e.X, e.Y)),
	)
	if err != nil || e.Kind == "release" {
		a.pressed = false
		return err
	}
	if err := receipt("KAGO_EVENT_LOG", fmt.Sprintf("press@%d", e.Time)); err != nil {
		return err
	}
	switch e.Button {
	case "left":
		a.pressed = true
		a.state = 2
	case "right":
		a.state = 3
	default:
		return nil
	}
	return a.draw()
}

// command handles a character typed to the window with the meaning the X11
// client gives the key.
func (a *cocoaApp) command(r rune) error {
	received := time.Now()
	switch r {
	case 'd', 'g':
		if r == 'g' {
			a.markerAnimation = true
		}
		if err := timeline("input", received); err != nil {
			return err
		}
		time.AfterFunc(250*time.Millisecond, func() { a.changes <- 1 })
		return a.signal("busy")
	case 'a':
		a.animation = 12
		return a.signal("busy")
	case 'b':
		// Stay busy without reading events; input sent meanwhile is read late.
		<-time.After(1200 * time.Millisecond)
		return nil
	case 'y':
		<-time.After(1200 * time.Millisecond)
		a.state = 1
	case 'q':
		os.Exit(0)
	case 'm':
		a.marker = !a.marker
	case 'r':
		a.state = 0
	case 't':
		return a.send(map[string]string{"op": "title", "text": "kago retitled"})
	case 'p':
		// The window toggles its popup when the key's acknowledgement names it.
		a.change("popup")
		return nil
	case 'l':
		ballast := make([]byte, ballastSize)
		for i := 0; i < len(ballast); i += os.Getpagesize() {
			ballast[i] = 1
		}
		a.ballast = append(a.ballast, ballast)
		a.state = 1
	default:
		a.state = 1
	}
	return a.draw()
}

// changeState shows a hidden main window again and paints a state that a
// delayed key asked for.
func (a *cocoaApp) changeState(state uint32) error {
	if a.hidden {
		a.hidden = false
		if err := a.send(map[string]string{"op": "show"}); err != nil {
			return err
		}
	}
	a.state = state
	if err := a.signal("idle"); err != nil {
		return err
	}
	if err := timeline("idle", time.Now()); err != nil {
		return err
	}
	if err := a.draw(); err != nil {
		return err
	}
	return timeline("drawn", time.Now())
}

func (a *cocoaApp) tick() error {
	if a.markerAnimation {
		a.marker = !a.marker
		if err := a.draw(); err != nil {
			return err
		}
	}
	if a.animation <= 0 {
		return nil
	}
	a.animation--
	a.state = uint32(a.animation%2) + 8
	if a.animation == 0 {
		a.state = 7
		if err := a.signal("idle"); err != nil {
			return err
		}
	}
	return a.draw()
}
