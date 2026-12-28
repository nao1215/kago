//go:build darwin

package macos

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/nao1215/kago/internal/driver"
)

// SetClipboard puts c on the general pasteboard, the one of the desktop kago
// runs on.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(context.Context) error { return copyToPasteboard(c) })
}

func copyToPasteboard(c driver.Clipboard) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	send := func(to objc.ID, name string, args ...any) objc.ID {
		return objc.Send[objc.ID](to, objc.RegisterName(name), args...)
	}
	pool := send(send(class("NSAutoreleasePool"), "alloc"), "init")
	defer send(pool, "drain")
	text := func(s string) objc.ID { return send(class("NSString"), "stringWithUTF8String:", s) }

	board := send(class("NSPasteboard"), "generalPasteboard")
	objc.Send[int](board, objc.RegisterName("clearContents"))
	var set bool
	switch {
	case c.PNG != nil:
		// #nosec G103 -- The call reads the memory before it returns.
		data := send(class("NSData"), "dataWithBytes:length:", unsafe.Pointer(&c.PNG[0]), uint(len(c.PNG)))
		set = objc.Send[bool](board, objc.RegisterName("setData:forType:"), data, text("public.png"))
	case len(c.Files) > 0:
		urls := send(class("NSMutableArray"), "array")
		for _, path := range c.Files {
			send(urls, "addObject:", send(class("NSURL"), "fileURLWithPath:", text(path)))
		}
		set = objc.Send[bool](board, objc.RegisterName("writeObjects:"), urls)
	default:
		set = objc.Send[bool](board, objc.RegisterName("setString:forType:"), text(c.Text), text("public.utf8-plain-text"))
	}
	if !set {
		return errors.New("clipboard: the pasteboard refused what was copied")
	}
	return nil
}
