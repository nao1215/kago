// Package flight keeps a bounded recording of what the engine asked of the
// driver, what the driver reported, and the frames they captured, and writes
// the part around a failed step next to the report. A failure that happens
// once in dozens of runs does not happen in the run started with
// --debug-steps, so the recording is always on and only its writing waits
// for a failure.
package flight

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxEvents bounds the events kept; the oldest go first.
	maxEvents = 20000
	// maxFrameBytes bounds the pixels of the frames kept, about two dozen
	// frames of 1280x800; the oldest go first, the last one stays.
	maxFrameBytes = 96 << 20
	// maxPNGBytes bounds encoded frame data retained per recorder.
	maxPNGBytes = 8 << 20
)

// Event is one thing the engine or the driver did or saw.
type Event struct {
	// At is when the event happened.
	At time.Time `json:"-"`
	// Millis is At in milliseconds since the recording started.
	Millis float64 `json:"t_ms"`
	// Source is "engine" or "driver".
	Source string `json:"source"`
	// Kind names the event, such as "input" or "capture".
	Kind string `json:"kind"`
	// Detail holds the event's values.
	Detail map[string]any `json:"detail,omitempty"`
}

// frame is a captured image kept with the time it was captured.
type frame struct {
	id  uint64
	at  time.Time
	img *image.RGBA
}

// Recorder keeps the latest events and frames of one scenario. It is safe
// for use by the engine and the driver's goroutines at once.
type Recorder struct {
	mu         sync.Mutex
	framesMu   sync.Mutex
	start      time.Time
	events     []Event
	frames     []frame
	frameBytes int
	serial     atomic.Uint64
	samples    *atomic.Uint64
	pngs       pngCache
}

// New starts a recording with the optional counter shared by the frame sampler.
func New(samples *atomic.Uint64) *Recorder {
	return &Recorder{
		start:   time.Now(),
		samples: samples,
		pngs:    pngCache{encoder: png.Encoder{CompressionLevel: png.BestSpeed}, limit: maxPNGBytes},
	}
}

// Event records an event of the driver; it is the driver.Recorder the
// engine gives a driver.Recordable.
func (r *Recorder) Event(kind string, detail map[string]any) {
	r.add("driver", kind, detail)
}

// Note records an event of the engine, such as the start or the end of a
// step.
func (r *Recorder) Note(kind string, detail map[string]any) {
	r.add("engine", kind, detail)
}

func (r *Recorder) add(source, kind string, detail map[string]any) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, Event{At: now, Millis: millis(now.Sub(r.start)), Source: source, Kind: kind, Detail: detail})
	if len(r.events) > maxEvents {
		r.events = append(r.events[:0:0], r.events[len(r.events)-maxEvents:]...)
	}
}

// keep stores a copy of img when it differs from the frame kept last, and
// reports whether it did.
func (r *Recorder) keep(img *image.RGBA) bool {
	now := time.Now()
	// Comparing full frames must leave driver notifications free to wake settling.
	r.framesMu.Lock()
	defer r.framesMu.Unlock()
	if n := len(r.frames); n > 0 {
		prev := r.frames[n-1].img
		if prev.Rect == img.Rect && prev.Stride == img.Stride && bytes.Equal(prev.Pix, img.Pix) {
			return false
		}
	}
	clone := &image.RGBA{Pix: bytes.Clone(img.Pix), Stride: img.Stride, Rect: img.Rect}
	r.frames = append(r.frames, frame{id: r.serial.Add(1), at: now, img: clone})
	r.frameBytes += len(clone.Pix)
	for r.frameBytes > maxFrameBytes && len(r.frames) > 1 {
		r.frameBytes -= len(r.frames[0].img.Pix)
		r.frames[0] = frame{}
		r.frames = r.frames[1:]
	}
	return true
}

// FrameID identifies the last distinct capture, even after older frames expire.
func (r *Recorder) FrameID() uint64 {
	return r.serial.Load()
}

// SampledChanges reads the counter shared by a driver that samples frames.
func (r *Recorder) SampledChanges() (uint64, bool) {
	if r.samples == nil {
		return 0, false
	}
	return r.samples.Load(), true
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Elapsed returns the time since the recording started in milliseconds, the
// clock of the recording's t_ms.
func (r *Recorder) Elapsed() float64 { return millis(time.Since(r.start)) }

// window returns the events at or after from, and the frames from the one
// shown at from on: a frame is kept only when it changed, so the screen at
// from can be a frame kept before it.
func (r *Recorder) window(from time.Time) ([]Event, []frame) {
	r.framesMu.Lock()
	defer r.framesMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	var events []Event
	for _, e := range r.events {
		if !e.At.Before(from) {
			events = append(events, e)
		}
	}
	var frames []frame
	for i, f := range r.frames {
		shownAtFrom := i+1 < len(r.frames) && !r.frames[i+1].at.Before(from) || i+1 == len(r.frames)
		if !f.at.Before(from) || shownAtFrom {
			frames = append(frames, f)
		}
	}
	return events, frames
}

// Write writes the events and frames recorded at or after from into dir:
// timeline.jsonl with one event a line, one PNG a frame named by its time,
// and index.html, which lists both in time order.
func (r *Recorder) Write(dir string, from time.Time) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	events, frames := r.window(from)
	var timeline bytes.Buffer
	encoder := json.NewEncoder(&timeline)
	for _, e := range events {
		if err := encoder.Encode(e); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "timeline.jsonl"), timeline.Bytes(), 0o600); err != nil {
		return err
	}
	rows := make([]row, 0, len(events)+len(frames))
	for _, e := range events {
		detail, err := json.Marshal(e.Detail)
		if err != nil {
			return err
		}
		if e.Detail == nil {
			detail = nil
		}
		rows = append(rows, row{at: e.At, Millis: e.Millis, Source: e.Source, Kind: e.Kind, Detail: string(detail)})
	}
	for i, f := range frames {
		ms := millis(f.at.Sub(r.start))
		name := fmt.Sprintf("frame-%03d-%.0fms.png", i+1, ms)
		data, err := r.pngs.encode(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
		rows = append(rows, row{at: f.at, Millis: ms, Source: "frame", Kind: fmt.Sprintf("%dx%d", f.img.Rect.Dx(), f.img.Rect.Dy()), Image: name})
	}
	sortRows(rows)
	var page bytes.Buffer
	if err := indexPage.Execute(&page, rows); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "index.html"), page.Bytes(), 0o600)
}

// pngCache holds encoded frames in insertion order. Numeric keys let the
// recorder drop raw images independently of their encoded copies.
type pngCache struct {
	mu          sync.Mutex
	encoder     png.Encoder
	limit, used int
	entries     map[uint64][]byte
	order       []uint64
}

func (c *pngCache) encode(f frame) ([]byte, error) {
	// Concurrent writers share encodes without delaying captures or events.
	c.mu.Lock()
	defer c.mu.Unlock()
	if data, ok := c.entries[f.id]; ok {
		return data, nil
	}
	var buf bytes.Buffer
	if err := c.encoder.Encode(&buf, f.img); err != nil {
		return nil, err
	}
	if buf.Len() > c.limit {
		return buf.Bytes(), nil
	}
	for c.used+buf.Len() > c.limit {
		oldest := c.order[0]
		c.order = c.order[1:]
		c.used -= len(c.entries[oldest])
		delete(c.entries, oldest)
	}
	if c.entries == nil {
		c.entries = make(map[uint64][]byte)
	}
	// Do not retain spare buffer capacity beyond the byte budget.
	data := make([]byte, buf.Len())
	copy(data, buf.Bytes())
	c.entries[f.id] = data
	c.order = append(c.order, f.id)
	c.used += len(data)
	return data, nil
}

// row is one line of index.html: an event or a frame.
type row struct {
	at time.Time
	// Millis is the time since the recording started.
	Millis float64
	// Source is "engine", "driver" or "frame".
	Source string
	// Kind names the event, or the size of a frame.
	Kind string
	// Detail is the event's values as JSON.
	Detail string
	// Image names a frame's PNG.
	Image string
}

// sortRows orders rows by time, an event before a frame of the same time.
func sortRows(rows []row) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
}

var indexPage = template.Must(template.New("flight").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><title>kago flight recording</title><style>body{font:14px system-ui;margin:1.5rem;background:#15181c;color:#eee}td{padding:2px 8px;vertical-align:top}tr.frame td{border-top:1px solid #444}img{max-width:640px;display:block}code{white-space:pre-wrap}.engine{color:#8bcaff}.driver{color:#c8e6a0}</style><h1>kago flight recording</h1><p>Events and the frames the engine or the driver captured, in time order; times are milliseconds since the scenario started. Frames appear only when they differ from the frame before.</p><table>{{range .}}{{if .Image}}<tr class="frame"><td>{{printf "%.1f" .Millis}}</td><td>frame</td><td colspan="2"><a href="{{.Image}}"><img alt="{{.Image}}" src="{{.Image}}"></a>{{.Kind}}</td></tr>{{else}}<tr><td>{{printf "%.1f" .Millis}}</td><td class="{{.Source}}">{{.Source}}</td><td>{{.Kind}}</td><td><code>{{.Detail}}</code></td></tr>{{end}}{{end}}</table></html>`))
