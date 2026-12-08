// A Cocoa window written in JXA that logs the input it reads to stderr and
// turns red on a click, blue on a key.
ObjC.import('Cocoa');

function log(text) {
  var line = $.NSString.alloc.initWithUTF8String(text + '\n');
  $.NSFileHandle.fileHandleWithStandardError.writeData(line.dataUsingEncoding($.NSUTF8StringEncoding));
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
        log('press ' + p.x + ' ' + p.y + ' mods=' + e.modifierFlags);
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
      implementation: function (e) { log('wheel ' + e.scrollingDeltaY); }
    },
    'keyDown:': {
      types: ['void', ['id']],
      implementation: function (e) {
        log('key ' + e.keyCode + ' chars=' + e.characters.js + ' mods=' + e.modifierFlags);
        this.window.backgroundColor = $.NSColor.blueColor;
      }
    }
  }
});

var app = $.NSApplication.sharedApplication;
app.setActivationPolicy($.NSApplicationActivationPolicyRegular);
var win = $.NSWindow.alloc.initWithContentRectStyleMaskBackingDefer(
  $.NSMakeRect(200, 200, 320, 240), 1 | 2, $.NSBackingStoreBuffered, false);
win.title = 'kago probe';
win.backgroundColor = $.NSColor.greenColor;
var view = $.KagoView.alloc.initWithFrame($.NSMakeRect(0, 0, 320, 240));
win.contentView = view;
win.makeKeyAndOrderFront(null);
win.makeFirstResponder(view);
app.activateIgnoringOtherApps(true);
log('ready pid=' + $.NSProcessInfo.processInfo.processIdentifier);
app.run;
