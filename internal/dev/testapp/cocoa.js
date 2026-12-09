// The Cocoa windows of the macOS test client, run by osascript as JXA. The
// Go test client paints; this script shows its frames and reports input.
// It reads one JSON command per line on stdin (draw a PNG, set the title,
// show the main window again, quit) and writes one JSON event
// per line on stdout after a record separator and "kago ". After each
// input event it waits for the Go client to write a line to the
// acknowledgement FIFO, so the main thread stays busy while the client
// handles the input, as a single-threaded application's would. It ends
// when stdin closes.
ObjC.import('Cocoa');
ObjC.import('stdlib');
ObjC.import('QuartzCore');

var stdin = $.NSFileHandle.fileHandleWithStandardInput;
var stdout = $.NSFileHandle.fileHandleWithStandardOutput;
var app = $.NSApplication.sharedApplication;
var win, view, popup = null, second = null, secondView = null, controller = null;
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

// input emits an input event of e and waits until the Go client handled
// it. The acknowledgement is a line that may name changes of the windows
// the handling made, which the window applies before it returns, as a
// single-threaded application shows a popup while it handles the key.
function input(value, e) {
  value.win = second !== null && Number(e.window.windowNumber) === Number(second.windowNumber) ? 'second' : 'main';
  emit(value);
  var line = '';
  for (;;) {
    var data = acks.availableData;
    if (Number(data.length) === 0) { $.exit(0); }
    line += $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
    if (line.indexOf('\n') >= 0) { break; }
  }
  line.trim().split(' ').forEach(function (change) {
    if (change === '') { return; }
    try {
      apply(change);
    } catch (err) {
      trace(change + ' failed: ' + err);
    }
  });
}

// apply makes one change an acknowledgement names: toggle the popup, open
// the second window or paint it from a PNG, close it, hide or show the
// main window. Each reaches the window server before the input returns.
function apply(change) {
  var colon = change.indexOf(':');
  var op = colon < 0 ? change : change.slice(0, colon), path = colon < 0 ? '' : change.slice(colon + 1);
  switch (op) {
    case 'popup':
      togglePopup();
      trace('popup ' + (popup === null ? 'closed' : 'shown as window ' + popup.windowNumber));
      break;
    case 'second':
      openSecond(path);
      break;
    case 'paint':
      show(secondView, path);
      break;
    case 'close':
      second.orderOut(null);
      second.close;
      second = null;
      secondView = null;
      break;
    case 'hide':
      win.orderOut(null);
      break;
    case 'show':
      win.makeKeyAndOrderFront(null);
      break;
  }
  $.CATransaction.flush;
}

function pointer(kind, button) {
  return function (e) {
    var p = point(e);
    input({ kind: kind, button: button, x: p.x, y: p.y, clicks: Number(e.clickCount), mods: mods(e), time: Math.round(e.timestamp * 1000) }, e);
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
      input({ kind: 'wheel', x: p.x, y: p.y, delta: Number(e.deltaY), mods: mods(e) }, e);
    }),
    'keyDown:': method(function (e) {
      input({ kind: 'key', down: true, code: Number(e.keyCode), chars: e.characters.js, mods: mods(e) }, e);
    }),
    'keyUp:': method(function (e) {
      input({ kind: 'key', down: false, code: Number(e.keyCode), chars: '', mods: mods(e) }, e);
    }),
    'flagsChanged:': method(function (e) {
      input({ kind: 'flags', code: Number(e.keyCode), mods: mods(e) }, e);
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

// show makes the PNG at path the contents of a view.
function show(target, path) {
  target.layer.contents = $.NSImage.alloc.initWithContentsOfFile(path);
  target.layer.contentsScale = 1;
}

function command(c) {
  switch (c.op) {
    case 'draw':
      show(view, c.path);
      break;
    case 'title':
      win.title = c.text;
      break;
    case 'show':
      win.makeKeyAndOrderFront(null);
      break;
    case 'quit':
      $.exit(0);
  }
}

// newView returns a test view of the size that shows its layer's contents
// from the top left.
function newView(width, height) {
  var v = $.KagoTestView.alloc.initWithFrame($.NSMakeRect(0, 0, width, height));
  v.wantsLayer = true;
  v.layer.contentsGravity = $('topLeft');
  return v;
}

// openMain opens the main window with its client area at x, y, the
// bottom-left corner in Cocoa's coordinates, and makes it key.
function openMain(x, y, width, height, style) {
  win = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer($.NSMakeRect(x, y, width, height), style, $.NSBackingStoreBuffered, false);
  win.releasedWhenClosed = false;
  win.title = 'kago main';
  view = newView(width, height);
  win.contentView = view;
  win.delegate = controller;
  win.makeKeyAndOrderFront(null);
  win.makeFirstResponder(view);
}

// splash shows a plain window titled like the main window until the
// process exits after 450 ms, as a splash window gives way to the main one.
function splash(width, height, title) {
  var w = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer($.NSMakeRect(200, 200, width, height), 1, $.NSBackingStoreBuffered, false);
  w.releasedWhenClosed = false;
  w.title = title;
  w.backgroundColor = $.NSColor.colorWithSRGBRedGreenBlueAlpha(0x18 / 255, 0x30 / 255, 0x46 / 255, 1);
  w.makeKeyAndOrderFront(null);
  app.activateIgnoringOtherApps(true);
  $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.45));
  $.exit(0);
}

// openSecond opens a 160x120 window showing the PNG at path, its client
// area 40 points in from the main window's, and makes it key.
function openSecond(path) {
  var content = win.contentRectForFrameRect(win.frame);
  var top = content.origin.y + content.size.height;
  second = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer($.NSMakeRect(content.origin.x + 40, top - 40 - 120, 160, 120), 1 | 2, $.NSBackingStoreBuffered, false);
  second.releasedWhenClosed = false;
  second.title = 'kago secondary';
  secondView = newView(160, 120);
  second.contentView = secondView;
  show(secondView, path);
  second.makeKeyAndOrderFront(null);
  second.makeFirstResponder(secondView);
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
  if (argv[3] === 'splash') { splash(width, height, title); }
  acks = $.NSFileHandle.fileHandleForReadingAtPath(argv[3]);
  // Titled, closable unless the client has no close request, miniaturizable and resizable.
  var style = argv[4] === 'closable' ? 1 | 2 | 4 | 8 : 1 | 4 | 8;
  app.setActivationPolicy($.NSApplicationActivationPolicyRegular);
  controller = $.KagoTestController.alloc.init;
  openMain(200, 200, width, height, style);
  win.title = title;
  $.NSNotificationCenter.defaultCenter.addObserverSelectorNameObject(controller, 'read:', $.NSFileHandleReadCompletionNotification, stdin);
  stdin.readInBackgroundAndNotify;
  $.NSTimer.scheduledTimerWithTimeIntervalTargetSelectorUserInfoRepeats(0.02, controller, 'tick:', null, true);
  app.activateIgnoringOtherApps(true);
  emit({ kind: 'ready', pid: Number($.NSProcessInfo.processInfo.processIdentifier) });
  app.run;
}
