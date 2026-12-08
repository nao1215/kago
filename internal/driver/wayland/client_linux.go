//go:build linux

// Package wayland runs applications on a private headless sway session and
// drives them through Wayland protocols and sway's IPC.
package wayland

// Request and event opcodes of the wlroots protocols kago uses, the
// zero-based position of a request or an event within its interface. The
// core interfaces' opcodes are in wlwire.
const (
	// zwlr_screencopy_manager_v1, zwlr_screencopy_frame_v1
	screencopyCaptureOutput = 0
	screencopyCaptureRegion = 1
	frameCopy               = 0
	frameDestroy            = 1
	frameCopyWithDamage     = 2
	frameEventBuffer        = 0
	frameEventFlags         = 1
	frameEventReady         = 2
	frameEventFailed        = 3
	frameEventBufferDone    = 6
	frameFlagYInvert        = 1

	// zwlr_virtual_pointer_manager_v1, zwlr_virtual_pointer_v1
	pointerManagerCreate  = 0
	pointerMotionAbsolute = 1
	pointerButton         = 2
	pointerFrame          = 4
	pointerAxisSource     = 5
	pointerAxisDiscrete   = 7

	// zwp_virtual_keyboard_manager_v1, zwp_virtual_keyboard_v1
	keyboardManagerCreate = 0
	vkKeymap              = 0
	vkKey                 = 1
	vkModifiers           = 2
)
