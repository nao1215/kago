//go:build darwin

package macos

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/driver/internal/kit"
)

// SetClipboard puts c on the general pasteboard, the one of the desktop kago
// runs on.
func (s *session) SetClipboard(ctx context.Context, c driver.Clipboard) error {
	return s.bounded(ctx, func(ctx context.Context) error {
		failed, err := kit.Call(ctx, pasteboard, func() error { return copyToPasteboard(ctx, c) })
		if err := errors.Join(failed, err); err != nil {
			return fmt.Errorf("clipboard: %w", err)
		}
		return nil
	})
}

// pasteboard bounds the calls to the pasteboard, which belongs to another
// process. One at a time, so a call given up on does not mix with the next.
var pasteboard = kit.NewGuard("the pasteboard server", 1)

// copyToPasteboard makes everything first and replaces the pasteboard last,
// unless ctx ended meanwhile: a late copy would be the next scenario's.
func copyToPasteboard(ctx context.Context, c driver.Clipboard) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	send := func(to objc.ID, name string, args ...any) objc.ID {
		return objc.Send[objc.ID](to, objc.RegisterName(name), args...)
	}
	pool := send(send(class("NSAutoreleasePool"), "alloc"), "init")
	defer send(pool, "drain")
	text := func(s string) objc.ID { return send(class("NSString"), "stringWithUTF8String:", s) }

	items := send(class("NSMutableArray"), "array")
	switch {
	case c.PNG != nil:
		// #nosec G103 -- The call copies the bytes.
		data := send(class("NSData"), "dataWithBytes:length:", unsafe.Pointer(&c.PNG[0]), uint(len(c.PNG)))
		// A browser copies a picture in both formats, and older toolkits
		// read TIFF alone.
		tiff := send(send(class("NSBitmapImageRep"), "imageRepWithData:", data), "TIFFRepresentation")
		if tiff == 0 {
			return errors.New("the system cannot read the picture")
		}
		item := send(send(send(class("NSPasteboardItem"), "alloc"), "init"), "autorelease")
		objc.Send[bool](item, objc.RegisterName("setData:forType:"), data, text("public.png"))
		objc.Send[bool](item, objc.RegisterName("setData:forType:"), tiff, text("public.tiff"))
		send(items, "addObject:", item)
	case len(c.Files) > 0:
		for _, path := range c.Files {
			send(items, "addObject:", send(class("NSURL"), "fileURLWithPath:", text(path)))
		}
	default:
		send(items, "addObject:", text(c.Text))
	}
	board := send(class("NSPasteboard"), "generalPasteboard")
	if err := ctx.Err(); err != nil {
		return err
	}
	objc.Send[int](board, objc.RegisterName("clearContents"))
	if !objc.Send[bool](board, objc.RegisterName("writeObjects:"), items) {
		return errors.New("the pasteboard refused what was copied")
	}
	return nil
}
