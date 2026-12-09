// A Cocoa window written in JXA that logs the input it reads to stderr and
// turns red on a click, blue on a key. With the argument "full" its content
// covers the whole frame under a transparent title bar, as gpui windows do.
ObjC.import('Cocoa');

function log(text) {
  $.NSFileHandle.fileHandleWithStandardError.writeData($(text + '\n').dataUsingEncoding($.NSUTF8StringEncoding));
}

ObjC.registerSubclass({
  name: 'KagoView',
  superclass: 'NSView',
  methods: {
    'acceptsFirstResponder': { types: ['bool', []], implementation: function () { return true; } },
    'acceptsFirstMouse:': { types: ['bool', ['id']], implementation: function () { return true; } },
    'mouseDown:': {
      types: ['void', ['id']],
      implementation: function (e) {
        var p = e.locationInWindow;
        log('press ' + p.x + ' ' + p.y + ' mods=' + e.modifierFlags + ' clicks=' + e.clickCount);
        this.window.backgroundColor = $.NSColor.redColor;
      }
    },
    'mouseUp:': {
      types: ['void', ['id']],
      implementation: function (e) {
        var p = e.locationInWindow;
        log('release ' + p.x + ' ' + p.y);
      }
    },
    'scrollWheel:': {
      types: ['void', ['id']],
      implementation: function (e) { log('wheel dy=' + e.deltaY + ' sdy=' + e.scrollingDeltaY + ' precise=' + e.hasPreciseScrollingDeltas); }
    },
    'keyDown:': {
      types: ['void', ['id']],
      implementation: function (e) {
        var c = e.characters.js, codes = []; for (var i = 0; i < c.length; i++) { codes.push(c.charCodeAt(i).toString(16)); } log('key ' + e.keyCode + ' chars=' + codes.join(',') + ' mods=' + e.modifierFlags);
        this.window.backgroundColor = $.NSColor.blueColor;
      }
    }
  }
});

function run(argv) {
  var full = argv[0] === 'full';
  var app = $.NSApplication.sharedApplication;
  app.setActivationPolicy($.NSApplicationActivationPolicyRegular);
  var mask = 1 | 2 | 8;
  if (full) { mask |= 32768; }
  var win = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer(
    $.NSMakeRect(full ? 600 : 200, 200, 320, 240), mask, $.NSBackingStoreBuffered, false);
  win.title = full ? 'kago full' : 'kago probe';
  if (full) {
    win.titlebarAppearsTransparent = true;
    win.titleVisibility = 1;
  }
  win.backgroundColor = $.NSColor.greenColor;
  var view = $.KagoView.alloc.initWithFrame($.NSMakeRect(0, 0, 320, 240));
  win.contentView = view;
  win.makeKeyAndOrderFront(null);
  win.makeFirstResponder(view);
  app.activateIgnoringOtherApps(true);
  log('ready pid=' + $.NSProcessInfo.processInfo.processIdentifier + ' full=' + full);
  app.run;
}
