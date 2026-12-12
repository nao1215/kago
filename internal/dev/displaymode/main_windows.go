//go:build windows

// Command displaymode sets the scale of a Windows CI runner's primary
// display to the percent its argument gives, for the session: Windows
// applies the change at once and keeps it until the user logs off. It
// prints the scale the display then has, and fails when the display does
// not offer that scale or does not take it.
package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	win "golang.org/x/sys/windows"
)

// scales are the steps Windows offers, in percent. The display
// configuration counts them from the display's recommended scale.
var scales = []int{100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500}

// The undocumented device information types that read and set the scale,
// DISPLAYCONFIG_DEVICE_INFO_GET_DPI_SCALE and _SET_DPI_SCALE, which the
// Settings application uses.
const (
	getScale = -3
	setScale = -4
	// activePaths is QDC_ONLY_ACTIVE_PATHS.
	activePaths = 2
)

var (
	user32                      = win.NewLazySystemDLL("user32.dll")
	shcore                      = win.NewLazySystemDLL("shcore.dll")
	procGetDisplayConfigBuffers = user32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig      = user32.NewProc("QueryDisplayConfig")
	procGetDeviceInfo           = user32.NewProc("DisplayConfigGetDeviceInfo")
	procSetDeviceInfo           = user32.NewProc("DisplayConfigSetDeviceInfo")
	procSetAwareness            = user32.NewProc("SetProcessDpiAwarenessContext")
	procMonitorFromPoint        = user32.NewProc("MonitorFromPoint")
	procGetDpiForMonitor        = shcore.NewProc("GetDpiForMonitor")
)

// luid is LUID.
type luid struct {
	low  uint32
	high int32
}

// pathInfo is DISPLAYCONFIG_PATH_INFO, 72 bytes; only the source's
// adapter and id are read.
type pathInfo struct {
	adapter luid
	source  uint32
	_       [15]uint32
}

// modeInfo is DISPLAYCONFIG_MODE_INFO, 64 bytes.
type modeInfo [64]byte

// header is DISPLAYCONFIG_DEVICE_INFO_HEADER.
type header struct {
	kind    int32
	size    uint32
	adapter luid
	id      uint32
}

// scaleInfo is what the get request fills: the steps from the
// recommended scale.
type scaleInfo struct {
	header
	min, cur, max int32
}

// scaleRequest is what the set request reads: the step to apply.
type scaleRequest struct {
	header
	step int32
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if _, werr := fmt.Fprintln(os.Stderr, "displaymode:", err); werr != nil {
			os.Exit(2) // stderr cannot carry the error; the distinct exit code does.
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 2 || args[0] != "-scale" {
		return fmt.Errorf("usage: displaymode -scale PERCENT")
	}
	want, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}
	target := slices.Index(scales, want)
	if target < 0 {
		return fmt.Errorf("scale %d%% is none of %v", want, scales)
	}
	// Without per-monitor awareness every monitor reads 96 DPI.
	// #nosec G103 -- DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is (HANDLE)-4.
	_, _, _ = procSetAwareness.Call(^uintptr(3))
	info, err := readScale()
	if err != nil {
		return err
	}
	current, err := primaryScale()
	if err != nil {
		return err
	}
	at := slices.Index(scales, current)
	if at < 0 {
		return fmt.Errorf("the display is at %d%%, none of %v", current, scales)
	}
	// #nosec G115 -- The steps are indexes of scales.
	step := int32(target - (at - int(info.cur)))
	if step < info.min || step > info.max {
		return fmt.Errorf("the display offers %d to %d steps from its recommended scale, %d%% is %d", info.min, info.max, want, step)
	}
	// #nosec G115 -- The structure is a few bytes.
	request := scaleRequest{header: header{kind: setScale, size: uint32(unsafe.Sizeof(scaleRequest{})), adapter: info.adapter, id: info.id}, step: step}
	// #nosec G103 -- DisplayConfigSetDeviceInfo reads the structure it is given.
	if code, _, _ := procSetDeviceInfo.Call(uintptr(unsafe.Pointer(&request))); code != 0 {
		return fmt.Errorf("setting %d%%: error %d", want, code)
	}
	got, err := primaryScale()
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the display is at %d%% after the change", got)
	}
	_, err = fmt.Printf("%d%%\n", want)
	return err
}

// readScale reads the steps of the first active display path.
func readScale() (scaleInfo, error) {
	var paths, modes uint32
	// #nosec G103 -- The call writes the two counts.
	if code, _, _ := procGetDisplayConfigBuffers.Call(activePaths, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&modes))); code != 0 || paths == 0 {
		return scaleInfo{}, fmt.Errorf("GetDisplayConfigBufferSizes: error %d, %d paths", code, paths)
	}
	p, m := make([]pathInfo, paths), make([]modeInfo, modes)
	// #nosec G103 -- The call fills the buffers within the counts.
	if code, _, _ := procQueryDisplayConfig.Call(activePaths, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&p[0])), uintptr(unsafe.Pointer(&modes)), uintptr(unsafe.Pointer(&m[0])), 0); code != 0 {
		return scaleInfo{}, fmt.Errorf("QueryDisplayConfig: error %d", code)
	}
	// #nosec G115 -- The structure is a few bytes.
	info := scaleInfo{header: header{kind: getScale, size: uint32(unsafe.Sizeof(scaleInfo{})), adapter: p[0].adapter, id: p[0].source}}
	// #nosec G103 -- DisplayConfigGetDeviceInfo fills the structure it is given.
	if code, _, _ := procGetDeviceInfo.Call(uintptr(unsafe.Pointer(&info))); code != 0 {
		return scaleInfo{}, fmt.Errorf("reading the scale: error %d", code)
	}
	return info, nil
}

// primaryScale returns the primary display's scale in percent.
func primaryScale() (int, error) {
	// MONITOR_DEFAULTTOPRIMARY for the point (0, 0).
	monitor, _, _ := procMonitorFromPoint.Call(0, 1)
	var x, y uint32
	// #nosec G103 -- GetDpiForMonitor writes the two values it is given.
	if code, _, _ := procGetDpiForMonitor.Call(monitor, 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y))); code != 0 {
		return 0, fmt.Errorf("GetDpiForMonitor: HRESULT %#x", code)
	}
	return int(driver.ScaleOfDPI(int(x))), nil
}
