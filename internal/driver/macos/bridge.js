// The macOS driver's bridge to the window server, run by osascript as JXA.
// It reads one JSON request per line on stdin and writes one reply per line
// on stdout, after a record separator and "kago ", so a line JXA itself
// writes cannot pass for a reply. It ends when stdin closes.
ObjC.import('Cocoa');
ObjC.import('stdlib');
ObjC.import('CoreGraphics');
ObjC.import('ApplicationServices');

var stdin = $.NSFileHandle.fileHandleWithStandardInput;
var stdout = $.NSFileHandle.fileHandleWithStandardOutput;

function write(value) {
  var text = '\u001ekago ' + JSON.stringify(value) + '\n';
  // $() converts every character; initWithUTF8String would mangle non-ASCII.
  stdout.writeData($(text).dataUsingEncoding($.NSUTF8StringEncoding));
}

// Window list options: every window, or only those on screen, without the desktop.
var listAll = 0, listOnScreen = 1, excludeDesktop = 16;

function windowInfo(option) {
  return ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo(option | excludeDesktop, 0))) || [];
}

// windows lists the windows of the processes in pids, the frontmost first.
// Only the on-screen list is ordered front to back: the list of every
// window can name a window just shown after the windows below it. So the
// on-screen windows come in their order, then the rest.
function windows(pids) {
  var owned = {}, listed = {};
  pids.forEach(function (pid) { owned[pid] = true; });
  var list = windowInfo(listOnScreen).concat(windowInfo(listAll)).filter(function (w) {
    if (!owned[w.kCGWindowOwnerPID] || listed[w.kCGWindowNumber]) { return false; }
    listed[w.kCGWindowNumber] = true;
    return true;
  });
  return list.map(function (w) {
    var b = w.kCGWindowBounds;
    return {
      id: w.kCGWindowNumber, pid: w.kCGWindowOwnerPID, title: w.kCGWindowName || '', layer: w.kCGWindowLayer,
      x: b.X, y: b.Y, w: b.Width, h: b.Height, onscreen: !!w.kCGWindowIsOnscreen, alpha: w.kCGWindowAlpha
    };
  });
}

// attribute returns the value of an accessibility attribute as an object,
// which later calls take as an element, or null.
function attribute(element, name) {
  var ref = Ref();
  if ($.AXUIElementCopyAttributeValue(element, $(name), ref) !== 0) { return null; }
  return ObjC.castRefToObject(ref[0]);
}

function describe(value) { return value.description.js; }

// rect reads an AXValue holding a point, a size or a rectangle.
function rect(value) {
  var text = describe(value), out = {};
  ['x', 'y', 'w', 'h'].forEach(function (key) {
    var m = new RegExp('\\b' + key + ':(-?[0-9.]+)').exec(text);
    if (m) { out[key] = Math.round(parseFloat(m[1])); }
  });
  return out;
}

// axWindow returns the accessibility element of the window of pid whose
// frame is frame, as the window list reports it.
function axWindow(pid, frame) {
  var app = $.AXUIElementCreateApplication(pid);
  $.AXUIElementSetMessagingTimeout(app, 2);
  var list = attribute(app, 'AXWindows');
  if (list === null) { return null; }
  var array = list;
  for (var i = 0; i < array.count; i++) {
    var w = array.objectAtIndex(i);
    var at = attribute(w, 'AXFrame');
    if (at === null) { continue; }
    var r = rect(at);
    if (r.x === frame.x && r.y === frame.y && r.w === frame.w && r.h === frame.h) { return w; }
  }
  return null;
}

// titleBar is the height of the standard title bar on this system.
var titleBar = (function () {
  var content = $.NSMakeRect(0, 0, 100, 100);
  return Math.round($.NSWindow.frameRectForContentRectStyleMask(content, 1 | 2 | 4 | 8).size.height - 100);
})();

// inset is how far the content of the window starts below its frame: the
// standard title bar for a window that shows its title, none for a window
// that hides it and draws under a transparent title bar.
function inset(req) {
  var w = axWindow(req.pid, req);
  if (w === null) { return { found: false, inset: 0 }; }
  return { found: true, inset: attribute(w, 'AXTitleUIElement') === null ? 0 : titleBar };
}

function systemProcess(pid) {
  var found = Application('System Events').processes.whose({ unixId: pid })();
  if (found.length === 0) { throw new Error('System Events has no process ' + pid); }
  return found[0];
}

// place moves and sizes the window of pid whose frame is from.
function place(req) {
  var p = systemProcess(req.pid);
  var list = p.windows();
  for (var i = 0; i < list.length; i++) {
    var at = list[i].position(), size = list[i].size();
    if (at[0] === req.from.x && at[1] === req.from.y && size[0] === req.from.w && size[1] === req.from.h) {
      list[i].position = [req.to.x, req.to.y];
      list[i].size = [req.to.w, req.to.h];
      return true;
    }
  }
  return false;
}

// front makes pid the frontmost application and raises its window whose
// frame is frame. Only System Events may activate another application from
// a process in the background.
function front(req) {
  systemProcess(req.pid).frontmost = true;
  var w = axWindow(req.pid, req);
  if (w !== null) {
    $.AXUIElementPerformAction(w, $('AXRaise'));
  }
  return frontmost();
}

// frontmost returns the frontmost application's process. The workspace
// learns of activations on the run loop, which the bridge runs only here.
function frontmost() {
  $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.005));
  var app = $.NSWorkspace.sharedWorkspace.frontmostApplication;
  return app.isNil() ? 0 : app.processIdentifier;
}

// focused returns the frame of the focused window of pid, or null.
function focused(req) {
  var app = $.AXUIElementCreateApplication(req.pid);
  $.AXUIElementSetMessagingTimeout(app, 2);
  var w = attribute(app, 'AXFocusedWindow');
  if (w === null) { return null; }
  var at = attribute(w, 'AXFrame');
  return at === null ? null : rect(at);
}

// enabled reports whether an accessibility element takes presses.
function enabled(element) {
  var value = attribute(element, 'AXEnabled');
  return value === null || value.boolValue;
}

// cannotComplete is the accessibility error of a request the application
// did not answer in time.
var cannotComplete = -25204;

// ping returns once the application's main thread answered an accessibility
// request, the error code of the request otherwise.
function ping(req) {
  var app = $.AXUIElementCreateApplication(req.pid);
  $.AXUIElementSetMessagingTimeout(app, req.timeout);
  var ref = Ref();
  return $.AXUIElementCopyAttributeValue(app, $('AXRole'), ref);
}

// close presses the close button of every window of the processes in pids
// and returns how many it pressed. An application that exits as it closes
// the window cannot answer the press, which then reports that it could not
// complete: that press counts.
function close(req) {
  var pressed = 0;
  req.pids.forEach(function (pid) {
    var app = $.AXUIElementCreateApplication(pid);
    $.AXUIElementSetMessagingTimeout(app, 2);
    var list = attribute(app, 'AXWindows');
    if (list === null) { return; }
    var array = list;
    for (var i = 0; i < array.count; i++) {
      var button = attribute(array.objectAtIndex(i), 'AXCloseButton');
      if (button === null || !enabled(button)) { continue; }
      var result = $.AXUIElementPerformAction(button, $('AXPress'));
      if (result === 0 || result === cannotComplete) { pressed++; }
    }
  });
  return pressed;
}

// Event types and fields of Quartz Event Services.
var mouseMoved = 5, clickState = 1;
var mouseTypes = {
  left: { down: 1, up: 2, drag: 6 }, right: { down: 3, up: 4, drag: 7 }, middle: { down: 25, up: 26, drag: 27 }
};
var buttonNumbers = { left: 0, right: 1, middle: 2 };

// textEvent is a key event that types e.text whatever the keyboard layout.
// CGEventKeyboardSetUnicodeString reads UTF-16 code units from a buffer:
// CFStringGetCharactersPtr returns the buffer of a string kept in UTF-16,
// which JXA hands over as such, while a JS string, a JS array, an NSString,
// the bytes of an NSData and an NSEvent built with the text all arrive
// without the characters. CFString keeps text that fits 8 bits in 8 bits,
// without such a buffer, so a CJK character after the text keeps the string
// in UTF-16; the length passed leaves it out.
function textEvent(e) {
  var event = $.CGEventCreateKeyboardEvent(null, e.code, e.down);
  var kept = $(e.text + '\u65e5');
  var units = $.CFStringGetCharactersPtr(kept);
  if (!units) { throw new Error('no UTF-16 buffer for the text'); }
  $.CGEventKeyboardSetUnicodeString(event, e.text.length, units);
  return event;
}

// sessionTap is where kago posts its events: after the HID system, so the
// HID event counters count only what devices and people send, which is how
// the driver notices human input.
var sessionTap = 1;

// hidState is the event source state of the HID system.
var hidState = 1;

// humanCounts returns how many key presses, button presses, pointer moves
// and wheel events the HID system has seen. Other event types are left out:
// the system posts some of its own, such as when an application activates.
function humanCounts() {
  function count(type) { return Number($.CGEventSourceCounterForEventType(hidState, type)); }
  return {
    keys: count(10), moves: count(5) + count(6) + count(7) + count(27),
    buttons: count(1) + count(3) + count(25), wheel: count(22)
  };
}

// post sends events in order: pointer moves, button presses and releases,
// keys and wheel notches. Every event carries the flags of the modifiers
// held, so the application reads them whatever the system's own state.
// Events posted after the HID system do not move the cursor, so a move
// warps it first.
function post(req) {
  req.events.forEach(function (e) {
    var event;
    var at = $.CGPointMake(e.x || 0, e.y || 0);
    switch (e.kind) {
      case 'move':
        $.CGWarpMouseCursorPosition(at);
        event = $.CGEventCreateMouseEvent(null, e.button ? mouseTypes[e.button].drag : mouseMoved, at, buttonNumbers[e.button || 'left']);
        break;
      case 'down':
      case 'up':
        event = $.CGEventCreateMouseEvent(null, mouseTypes[e.button][e.kind], at, buttonNumbers[e.button]);
        $.CGEventSetIntegerValueField(event, clickState, e.clicks || 1);
        break;
      case 'key':
        event = e.text ? textEvent(e) : $.CGEventCreateKeyboardEvent(null, e.code, e.down);
        break;
      case 'wheel':
        event = $.CGEventCreateScrollWheelEvent(null, 1, 1, e.lines);
        break;
      default:
        throw new Error('unknown event ' + e.kind);
    }
    $.CGEventSetFlags(event, e.flags || 0);
    $.CGEventPost(sessionTap, event);
    if (e.pause) { delay(e.pause / 1000); }
  });
  return true;
}

// Window image options: the one window named, its bounds without the shadow.
var includingWindow = 8, ignoreFraming = 1;

// windowImage returns the window server's copy of window id and its
// pixels, or null for a window that has none, such as one hidden or closed
// meanwhile. The function is deprecated since macOS 14 yet answers within
// about 10 ms, ten times faster than screencapture; the driver falls back
// to screencapture only on a system without it.
function windowImage(id) {
  if (typeof $.CGWindowListCreateImage !== 'function') {
    throw new Error('CGWindowListCreateImage is unavailable');
  }
  var image = $.CGWindowListCreateImage($.CGRectNull, includingWindow, id, ignoreFraming);
  if (!image || Number($.CGImageGetWidth(image)) === 0) { return null; }
  var provider = $.CGImageGetDataProvider(image);
  if (!provider) { return null; }
  var bytes = ObjC.castRefToObject($.CGDataProviderCopyData(provider));
  if (!bytes || bytes.isNil()) { return null; }
  return { image: image, bytes: bytes };
}

// shoot returns the pixels of req.window and how to read them.
function shoot(req) {
  var copy = windowImage(req.window);
  // The driver matches this text: a window without an image is waited for again.
  if (copy === null) { throw new Error('window ' + req.window + ' has no image'); }
  var image = copy.image;
  return {
    w: Number($.CGImageGetWidth(image)), h: Number($.CGImageGetHeight(image)), stride: Number($.CGImageGetBytesPerRow(image)),
    bits: Number($.CGImageGetBitsPerPixel(image)), info: Number($.CGImageGetBitmapInfo(image)),
    data: copy.bytes.base64EncodedStringWithOptions(0).js
  };
}

// samples holds the last pixels of each sampled window.
var samples = {};

// sample reports whether the pixels of a window in ids differ from its last
// sample, or the window is new; a window that gives no image counts as
// changed.
function sample(req) {
  var changed = false, seen = {};
  req.ids.forEach(function (id) {
    seen[id] = true;
    var copy = windowImage(id);
    if (copy === null) { changed = true; delete samples[id]; return; }
    var bytes = copy.bytes;
    if (samples[id] === undefined || !bytes.isEqualToData(samples[id])) { changed = true; }
    samples[id] = bytes;
  });
  Object.keys(samples).forEach(function (id) { if (!seen[id]) { delete samples[id]; } });
  return changed;
}

// cursor returns where the pointer is.
function cursor() {
  var at = $.CGEventGetLocation($.CGEventCreate(null));
  return { x: Math.round(at.x), y: Math.round(at.y) };
}

// display returns the main display's size in points and its scale.
function display() {
  var screen = $.NSScreen.mainScreen;
  var frame = screen.frame;
  return { w: Math.round(frame.size.width), h: Math.round(frame.size.height), scale: screen.backingScaleFactor };
}

var operations = {
  windows: function (req) { return windows(req.pids); },
  inset: inset, place: place, front: front, frontmost: frontmost, focused: focused, ping: ping,
  close: close, post: post, cursor: cursor, display: display, shoot: shoot, sample: sample, human: humanCounts
};

function run() {
  var buffer = '';
  for (;;) {
    var data = stdin.availableData;
    if (Number(data.length) === 0) { $.exit(0); }
    buffer += $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
    var end;
    while ((end = buffer.indexOf('\n')) >= 0) {
      var line = buffer.slice(0, end);
      buffer = buffer.slice(end + 1);
      if (line === '') { continue; }
      var req = JSON.parse(line);
      var op = operations[req.op];
      try {
        if (op === undefined) { throw new Error('unknown operation ' + req.op); }
        write({ id: req.id, ok: op(req) });
      } catch (e) {
        write({ id: req.id, error: String(e) });
      }
    }
  }
}
