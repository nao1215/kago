//go:build darwin

package macos

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// windowServer guards the calls that wait for the window server: the
// window lists and the window images, which kago makes from the engine and
// from the sampling at once.
var windowServer = kit.NewGuard("the window server", 4)

// Window list options: every window, or only those on screen, without the
// desktop.
const (
	listAll        = 0
	listOnScreen   = 1
	excludeDesktop = 16
)

// systemWindows lists the windows of the processes in pids, the frontmost
// first, with their frames in global points; hidden ones too unless
// onScreen. Only the on-screen list is ordered front to back: the list of
// every window can name a window that was shown a moment ago after the
// windows below it. So the on-screen windows come in their order, then the
// rest.
func systemWindows(pids []int, onScreen bool) []appWindow {
	owned := map[int]bool{}
	for _, pid := range pids {
		owned[pid] = true
	}
	seen := map[uint32]bool{}
	var windows []appWindow
	options := []uint32{listOnScreen, listAll}
	if onScreen {
		options = options[:1]
	}
	for _, option := range options {
		list := cgWindowListCopyWindowInfo(option|excludeDesktop, 0)
		if list == 0 {
			continue
		}
		for i := range cfArrayGetCount(list) {
			info := cfArrayGetValueAtIndex(list, i)
			pid := int(cfInt(lookup(info, "kCGWindowOwnerPID")))
			id := uint32(cfInt(lookup(info, "kCGWindowNumber"))) // #nosec G115 -- window numbers are 32-bit.
			if !owned[pid] || seen[id] {
				continue
			}
			seen[id] = true
			bounds := lookup(info, "kCGWindowBounds")
			frame := cgRect{
				Origin: cgPoint{X: cfFloat(lookup(bounds, "X")), Y: cfFloat(lookup(bounds, "Y"))},
				Size:   cgSize{W: cfFloat(lookup(bounds, "Width")), H: cfFloat(lookup(bounds, "Height"))},
			}
			onScreen := lookup(info, "kCGWindowIsOnscreen")
			windows = append(windows, appWindow{
				id: id, pid: pid, title: goString(lookup(info, "kCGWindowName")), layer: int(cfInt(lookup(info, "kCGWindowLayer"))),
				shown: onScreen != 0 && cfBooleanGetValue(onScreen) && cfFloat(lookup(info, "kCGWindowAlpha")) > 0,
				frame: rectangleOf(frame),
			})
		}
		cfRelease(list)
	}
	return windows
}

// Window image options: the one window named, its bounds without the
// shadow, and the resolution: every backing pixel, or one pixel a point.
const (
	includingWindow   = 8
	ignoreFraming     = 1
	bestResolution    = 8
	nominalResolution = 16
)

// imageOptions are the window image options for an image of pixels pixels
// a point: 2 asks a HiDPI display for every backing pixel, 1 for one pixel
// a point on any display.
func imageOptions(pixels int) uint32 {
	if pixels > 1 {
		return ignoreFraming | bestResolution
	}
	return ignoreFraming | nominalResolution
}

// windowCopy is the window server's copy of a window: its pixels as the
// image lays them out.
type windowCopy struct {
	copiedImage
	data []byte
}

// errNoImage reports a window the window server has no image of, such as
// one hidden or closed after it was listed.
var errNoImage = fmt.Errorf("the window has no image: %w", errWindowGone)

// copyWindowImage returns the window server's copy of window id. The
// function is deprecated since macOS 14 yet answers within about 10 ms,
// ten times faster than screencapture; the caller falls back to
// screencapture on a system without it.
func copyWindowImage(id uint32, pixels int) (windowCopy, error) {
	var c windowCopy
	err := withWindowImage(id, pixels, func(layout copiedImage, pixels []byte) {
		c = windowCopy{copiedImage: layout, data: append([]byte(nil), pixels...)}
	})
	return c, err
}

// withWindowImage calls fn with the layout and pixels of the window
// server's copy of window id at pixels pixels a point, which live until fn
// returns.
func withWindowImage(id uint32, pixels int, fn func(layout copiedImage, data []byte)) error {
	image := cgWindowListCreateImage(cgRectNull, includingWindow, id, imageOptions(pixels))
	if image == 0 {
		return errNoImage
	}
	defer cfRelease(image)
	layout := copiedImage{
		W: cgImageGetWidth(image), H: cgImageGetHeight(image), Stride: cgImageGetBytesPerRow(image),
		Bits: cgImageGetBitsPerPixel(image), Info: cgImageGetBitmapInfo(image),
	}
	provider := cgImageGetDataProvider(image)
	if layout.W == 0 || provider == 0 {
		return errNoImage
	}
	data := cgDataProviderCopyData(provider)
	if data == 0 {
		return errNoImage
	}
	defer cfRelease(data)
	n := cfDataGetLength(data)
	if n == 0 {
		return errNoImage
	}
	// #nosec G103 -- The CFData holds n bytes until it is released below.
	fn(layout, unsafe.Slice((*byte)(cfDataGetBytePtr(data)), n))
	return nil
}

// cursor returns where the pointer is, in global points.
func cursor() point {
	event := cgEventCreate(0)
	defer cfRelease(event)
	at := cgEventGetLocation(event)
	return point{X: int(math.Round(at.X)), Y: int(math.Round(at.Y))}
}

// mainDisplay returns the main display's size in points and its scale. A
// display without a mode to read, as during a reconfiguration, is an error,
// not a display at scale 1.
func mainDisplay() (display, error) {
	id := cgMainDisplayID()
	bounds := cgDisplayBounds(id)
	d := display{W: int(math.Round(bounds.Size.W)), H: int(math.Round(bounds.Size.H))}
	mode := cgDisplayCopyDisplayMode(id)
	if mode == 0 {
		return d, fmt.Errorf("the main display %d has no mode to read", id)
	}
	defer cgDisplayModeRelease(mode)
	width := cgDisplayModeGetWidth(mode)
	if width <= 0 {
		return d, fmt.Errorf("the main display %d reports a mode %d points wide", id, width)
	}
	d.Scale = float64(cgDisplayModeGetPixelWidth(mode)) / float64(width)
	return d, nil
}

// hidState is the event source state of the HID system.
const hidState = 1

// readHID returns how many key presses, button presses, pointer moves and
// wheel events the HID system has seen. Other event types are left out:
// the system posts some of its own, such as when an application activates.
func readHID() hidCounts {
	count := func(kinds ...uint32) uint64 {
		var n uint64
		for _, kind := range kinds {
			n += uint64(cgEventSourceCounterForEventType(hidState, kind))
		}
		return n
	}
	return hidCounts{Keys: count(10), Moves: count(5, 6, 7, 27), Buttons: count(1, 3, 25), Wheel: count(22)}
}
