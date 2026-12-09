// Probe: ways to type text through Quartz from JXA.
ObjC.import('Cocoa');
ObjC.import('CoreGraphics');
function log(s) { console.log(s); }
function post(e) { $.CGEventPost(0, e); }
function run(argv) {
  var variants = {
    refone: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      var r = Ref(); r[0] = t.charCodeAt(0);
      $.CGEventKeyboardSetUnicodeString(e, 1, r);
      return e;
    },
    reftwo: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      var r = Ref(); for (var i = 0; i < t.length; i++) { r[i] = t.charCodeAt(i); }
      $.CGEventKeyboardSetUnicodeString(e, t.length, r);
      return e;
    },
    cfptr: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      var s = $(t);
      var p = $.CFStringGetCharactersPtr(s);
      log('cfptr ' + p);
      $.CGEventKeyboardSetUnicodeString(e, Number(s.length), p);
      return e;
    },
    nsevent: function (t, down) {
      var ns = $.NSEvent.keyEventWithTypeLocationModifierFlagsTimestampWindowNumberContextCharactersCharactersIgnoringModifiersIsARepeatKeyCode(down ? 10 : 11, $.NSMakePoint(0, 0), 0, 0, 0, null, $(t), $(t), false, 0);
      log('nsevent nil=' + ns.isNil());
      return ns.CGEvent;
    },
    array: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      var units = []; for (var i = 0; i < t.length; i++) { units.push(t.charCodeAt(i)); }
      $.CGEventKeyboardSetUnicodeString(e, units.length, units);
      return e;
    },
    nsstring: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      $.CGEventKeyboardSetUnicodeString(e, t.length, $(t));
      return e;
    },
    jsstring: function (t, down) {
      var e = $.CGEventCreateKeyboardEvent(null, 0, down);
      $.CGEventKeyboardSetUnicodeString(e, t.length, t);
      return e;
    }
  };
  var name = argv[0], text = argv[1];
  try {
    if (name === 'keystroke') {
      Application('System Events').keystroke(text);
      return 'ok';
    }
    var d = variants[name](text, true);
    // Read it back.
    var len = Ref(), buf = Ref();
    try { $.CGEventKeyboardGetUnicodeString(d, 8, len, buf); log(name + ' readback len=' + len[0] + ' buf=' + buf[0] + ',' + buf[1]); } catch (e) { log(name + ' readback error ' + e); }
    post(d);
    post(variants[name](text, false));
    return 'ok';
  } catch (e) {
    return name + ' error ' + e;
  }
}
