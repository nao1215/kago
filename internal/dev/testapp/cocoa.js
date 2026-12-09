// The Cocoa window of the macOS test client, run by osascript as JXA. The
// Go test client paints; this script shows its frames and reports input.
// It reads one JSON command per line on stdin (draw a PNG, set the title,
// quit) and writes one JSON event per line on stdout
// after a record separator and "kago ". After each input event it waits
// for the Go client to write a line to the acknowledgement FIFO, so the
// main thread stays busy while the client handles the input, as a
// single-threaded application's would. It ends when stdin closes.
ObjC.import('Cocoa');
ObjC.import('stdlib');
ObjC.import('QuartzCore');

var stdin = $.NSFileHandle.fileHandleWithStandardInput;
var stdout = $.NSFileHandle.fileHandleWithStandardOutput;
var app = $.NSApplication.sharedApplication;
var win, view, popup = null;
var buffer = '';
var lastWidth = 0, lastHeight = 0;
var acks = null;

// trace writes a line to stderr, which reaches kago's application log.
function trace(text) {
  $.NSFileHandle.fileHandleWithStandardError.writeData($(text + '\n').dataUsingEncoding($.NSUTF8StringEncoding));
}

function emit(value) {
  var text = '\u001ekago ' + JSON.stringify(value) + '\n';
  // $() converts every character; initWithUTF8String would mangle non-ASCII.
  stdout.writeData($(text).dataUsingEncoding($.NSUTF8StringEncoding));
}

// Modifier flags of NSEvent.
var modifierNames = [[1 << 17, 'shift'], [1 << 18, 'ctrl'], [1 << 19, 'alt'], [1 << 20, 'super']];

function mods(e) {
  var flags = Number(e.modifierFlags), names = [];
  modifierNames.forEach(function (m) { if (flags & m[0]) { names.push(m[1]); } });
  return names.length === 0 ? 'none' : names.join('+');
}

// point returns the event's location in view coordinates, origin top left.
function point(e) {
  var p = e.locationInWindow;
  var height = view.frame.size.height;
  return { x: Math.floor(p.x), y: Math.floor(height - p.y) };
}

// input emits an input event and waits until the Go client handled it.
// The acknowledgement is a line that may name a change of the windows the
// handling made, which the window applies before it returns, as a
// single-threaded application shows a popup while it handles the key.
function input(value) {
  emit(value);
  var line = '';
  for (;;) {
    var data = acks.availableData;
    if (Number(data.length) === 0) { $.exit(0); }
    line += $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
    if (line.indexOf('\n') >= 0) { break; }
  }
  if (line.trim() === 'popup') {
    try {
      togglePopup();
      trace('popup ' + (popup === null ? 'closed' : 'shown as window ' + popup.windowNumber));
    } catch (e) {
      trace('popup failed: ' + e);
    }
  }
}

function pointer(kind, button) {
  return function (e) {
    var p = point(e);
    input({ kind: kind, button: button, x: p.x, y: p.y, clicks: Number(e.clickCount), mods: mods(e), time: Math.round(e.timestamp * 1000) });
  };
}

function method(implementation) {
  return { types: ['void', ['id']], implementation: implementation };
}

ObjC.registerSubclass({
  name: 'KagoTestView',
  superclass: 'NSView',
  methods: {
    'acceptsFirstResponder': { types: ['bool', []], implementation: function () { return true; } },
    'acceptsFirstMouse:': { types: ['bool', ['id']], implementation: function () { return true; } },
    'mouseDown:': method(pointer('press', 'left')),
    'mouseUp:': method(pointer('release', 'left')),
    'rightMouseDown:': method(pointer('press', 'right')),
    'rightMouseUp:': method(pointer('release', 'right')),
    'otherMouseDown:': method(pointer('press', 'middle')),
    'otherMouseUp:': method(pointer('release', 'middle')),
    'mouseDragged:': method(pointer('motion', 'left')),
    'scrollWheel:': method(function (e) {
      var p = point(e);
      input({ kind: 'wheel', x: p.x, y: p.y, delta: Number(e.deltaY), mods: mods(e) });
    }),
    'keyDown:': method(function (e) {
      input({ kind: 'key', down: true, code: Number(e.keyCode), chars: e.characters.js, mods: mods(e) });
    }),
    'keyUp:': method(function (e) {
      input({ kind: 'key', down: false, code: Number(e.keyCode), chars: '', mods: mods(e) });
    }),
    'flagsChanged:': method(function (e) {
      input({ kind: 'flags', code: Number(e.keyCode), mods: mods(e) });
    })
  }
});

// The controller reads commands, reports the view's size and turns the
// close button into an event: the Go client decides whether to exit.
ObjC.registerSubclass({
  name: 'KagoTestController',
  methods: {
    'read:': method(function (note) {
      var data = note.userInfo.objectForKey($.NSFileHandleNotificationDataItem);
      if (Number(data.length) === 0) { $.exit(0); }
      buffer += $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
      var end;
      while ((end = buffer.indexOf('\n')) >= 0) {
        var line = buffer.slice(0, end);
        buffer = buffer.slice(end + 1);
        if (line !== '') { command(JSON.parse(line)); }
      }
      stdin.readInBackgroundAndNotify;
    }),
    'tick:': method(function () {
      var size = view.frame.size;
      var w = Math.round(size.width), h = Math.round(size.height);
      if (w !== lastWidth || h !== lastHeight) {
        lastWidth = w;
        lastHeight = h;
        emit({ kind: 'size', w: w, h: h });
      }
    }),
    'windowShouldClose:': {
      types: ['bool', ['id']],
      implementation: function () { emit({ kind: 'close' }); return false; }
    }
  }
});

function command(c) {
  switch (c.op) {
    case 'draw':
      var image = $.NSImage.alloc.initWithContentsOfFile(c.path);
      view.layer.contents = image;
      view.layer.contentsScale = 1;
      break;
    case 'title':
      win.title = c.text;
      break;
    case 'quit':
      $.exit(0);
  }
}

// togglePopup opens a green borderless 80x60 window over the client area
// at (80, 80), as the other clients open their popup, or closes it.
function togglePopup() {
  if (popup !== null) {
    win.removeChildWindow(popup);
    popup.orderOut(null);
    popup = null;
    $.CATransaction.flush;
    return;
  }
  var content = win.contentRectForFrameRect(win.frame);
  var top = content.origin.y + content.size.height;
  popup = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer($.NSMakeRect(content.origin.x + 80, top - 80 - 60, 80, 60), 0, $.NSBackingStoreBuffered, false);
  popup.releasedWhenClosed = false;
  popup.hasShadow = false;
  popup.backgroundColor = $.NSColor.colorWithSRGBRedGreenBlueAlpha(0x27 / 255, 0xae / 255, 0x60 / 255, 1);
  // A child window stays above its parent and moves with it.
  win.addChildWindowOrdered(popup, 1);
  popup.display;
  // Commit the new window to the window server now, not at the end of the
  // run loop pass, so it shows before the key's handling ends.
  $.CATransaction.flush;
}

function run(argv) {
  var width = parseInt(argv[0], 10), height = parseInt(argv[1], 10), title = argv[2];
  acks = $.NSFileHandle.fileHandleForReadingAtPath(argv[3]);
  // Titled, closable unless the client has no close request, miniaturizable and resizable.
  var style = argv[4] === 'closable' ? 1 | 2 | 4 | 8 : 1 | 4 | 8;
  app.setActivationPolicy($.NSApplicationActivationPolicyRegular);
  win = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer($.NSMakeRect(200, 200, width, height), style, $.NSBackingStoreBuffered, false);
  win.title = title;
  view = $.KagoTestView.alloc.initWithFrame($.NSMakeRect(0, 0, width, height));
  view.wantsLayer = true;
  view.layer.contentsGravity = $('topLeft');
  win.contentView = view;
  var controller = $.KagoTestController.alloc.init;
  win.delegate = controller;
  $.NSNotificationCenter.defaultCenter.addObserverSelectorNameObject(controller, 'read:', $.NSFileHandleReadCompletionNotification, stdin);
  stdin.readInBackgroundAndNotify;
  $.NSTimer.scheduledTimerWithTimeIntervalTargetSelectorUserInfoRepeats(0.02, controller, 'tick:', null, true);
  win.makeKeyAndOrderFront(null);
  win.makeFirstResponder(view);
  app.activateIgnoringOtherApps(true);
  emit({ kind: 'ready', pid: Number($.NSProcessInfo.processInfo.processIdentifier) });
  app.run;
}
