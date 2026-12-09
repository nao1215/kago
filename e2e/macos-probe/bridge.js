// A long-lived bridge: reads one JSON request per line on stdin and writes
// one JSON reply per line on stdout. Probe for the driver's design.
ObjC.import('Cocoa');
ObjC.import('stdlib');
ObjC.import('CoreGraphics');
ObjC.import('ApplicationServices');

var stdin = $.NSFileHandle.fileHandleWithStandardInput;
var stdout = $.NSFileHandle.fileHandleWithStandardOutput;

function reply(value) {
  var text = JSON.stringify(value) + '\n';
  stdout.writeData($.NSString.alloc.initWithUTF8String(text).dataUsingEncoding($.NSUTF8StringEncoding));
}

function windows(pid) {
  var list = ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo(1 | 16, 0)));
  return list.filter(function (w) { return pid === undefined || w.kCGWindowOwnerPID === pid; });
}

function attr(el, name) {
  var ref = Ref();
  var err = $.AXUIElementCopyAttributeValue(el, $(name), ref);
  if (err !== 0) { return { err: err }; }
  return ref[0];
}

function names(el) {
  var ref = Ref();
  var err = $.AXUIElementCopyAttributeNames(el, ref);
  if (err !== 0) { return 'err ' + err; }
  return ObjC.deepUnwrap(ObjC.castRefToObject(ref[0]));
}

function describe(value) {
  try {
    var o = ObjC.castRefToObject(value);
    return o.description.js;
  } catch (e) {
    return String(value) + ' (' + e + ')';
  }
}

function ax(pid) {
  var app = $.AXUIElementCreateApplication(pid);
  var out = { names: names(app) };
  var wins = attr(app, 'AXWindows');
  if (wins.err !== undefined) { out.windows = wins; return out; }
  var arr = ObjC.castRefToObject(wins);
  out.windows = [];
  for (var i = 0; i < arr.count; i++) {
    var w = arr.objectAtIndex(i);
    var item = { names: names(w) };
    ['AXSections', 'AXTitleUIElement', 'AXGrowArea', 'AXFrame', 'AXTitle', 'AXRole', 'AXSubrole', 'AXPosition', 'AXSize', 'AXMain', 'AXFocused', 'AXMinimized', 'AXFullScreen'].forEach(function (n) {
      var v = attr(w, n);
      item[n] = v.err !== undefined ? 'err ' + v.err : describe(v);
    });
    var sections = attr(w, 'AXSections');
    if (sections.err === undefined) {
      var sa = ObjC.castRefToObject(sections);
      item.sectionFrames = [];
      for (var si = 0; si < sa.count; si++) {
        var sec = sa.objectAtIndex(si);
        var obj = sec.objectForKey($('SectionObject'));
        item.sectionFrames.push({ id: describe(sec.objectForKey($('SectionUniqueID'))), role: describe(attr(obj, 'AXRole')), frame: describe(attr(obj, 'AXFrame')) });
      }
    }
    var kids = attr(w, 'AXChildren');
    item.children = [];
    if (kids.err === undefined) {
      var ka = ObjC.castRefToObject(kids);
      for (var j = 0; j < ka.count; j++) {
        var k = ka.objectAtIndex(j);
        item.children.push({
          role: describe(attr(k, 'AXRole')), subrole: describe(attr(k, 'AXSubrole')), frame: describe(attr(k, 'AXFrame')),
          position: describe(attr(k, 'AXPosition')), size: describe(attr(k, 'AXSize'))
        });
      }
    }
    out.windows.push(item);
  }
  return out;
}

function hit(pid, x, y) {
  var app = $.AXUIElementCreateApplication(pid);
  var ref = Ref();
  var err = $.AXUIElementCopyElementAtPosition(app, x, y, ref);
  if (err !== 0) { return { err: err }; }
  var el = ref[0];
  return { role: describe(attr(el, 'AXRole')), subrole: describe(attr(el, 'AXSubrole')), position: describe(attr(el, 'AXPosition')), size: describe(attr(el, 'AXSize')) };
}

function place(pid, x, y, w, h) {
  var se = Application('System Events');
  var p = se.processes.whose({ unixId: pid })()[0];
  var win = p.windows()[0];
  win.position = [x, y];
  win.size = [w, h];
  return { position: win.position(), size: win.size() };
}

function raise(pid) {
  var app = $.AXUIElementCreateApplication(pid);
  var r1 = $.AXUIElementSetAttributeValue(app, $('AXFrontmost'), $.kCFBooleanTrue);
  var wins = attr(app, 'AXWindows');
  var r2 = 'none', r3 = 'none';
  if (wins.err === undefined) {
    var w = ObjC.castRefToObject(wins).objectAtIndex(0);
    r2 = $.AXUIElementPerformAction(w, $('AXRaise'));
    r3 = $.AXUIElementSetAttributeValue(w, $('AXMain'), $.kCFBooleanTrue);
  }
  return { frontmost: r1, raise: r2, main: r3 };
}

function focused() {
  var sys = $.AXUIElementCreateSystemWide();
  var app = attr(sys, 'AXFocusedApplication');
  if (app.err !== undefined) { return app; }
  var pid = Ref();
  $.AXUIElementGetPid(app, pid);
  return pid[0];
}

function sysFront(pid) {
  var se = Application('System Events');
  var p = se.processes.whose({ unixId: pid })()[0];
  p.frontmost = true;
  return p.frontmost();
}

function displays() {
  var id = $.CGMainDisplayID();
  var out = { main: id, w: $.CGDisplayPixelsWide(id), h: $.CGDisplayPixelsHigh(id) };
  var modes = ObjC.castRefToObject($.CGDisplayCopyAllDisplayModes(id, null));
  out.modes = [];
  for (var i = 0; i < modes.count; i++) {
    var m = modes.objectAtIndex(i);
    out.modes.push($.CGDisplayModeGetWidth(m) + 'x' + $.CGDisplayModeGetHeight(m) + '/' + $.CGDisplayModeGetPixelWidth(m));
  }
  out.titlebar = $.NSWindow.frameRectForContentRectStyleMask($.NSMakeRect(0, 0, 100, 100), 15).size.height - 100;
  return out;
}

function setMode(w, h) {
  var id = $.CGMainDisplayID();
  var modes = ObjC.castRefToObject($.CGDisplayCopyAllDisplayModes(id, null));
  for (var i = 0; i < modes.count; i++) {
    var m = modes.objectAtIndex(i);
    if (Number($.CGDisplayModeGetWidth(m)) === w && Number($.CGDisplayModeGetHeight(m)) === h) {
      return $.CGDisplaySetDisplayMode(id, m, null);
    }
  }
  return 'no mode';
}

function idle() {
  return { hid: $.CGEventSourceSecondsSinceLastEventType(1, 0xFFFFFFFF), session: $.CGEventSourceSecondsSinceLastEventType(0, 0xFFFFFFFF) };
}

function privateClick(x, y) {
  var src = $.CGEventSourceCreate(-1);
  var p = $.CGPointMake(x, y);
  $.CGEventPost(0, $.CGEventCreateMouseEvent(src, 5, p, 0));
  $.CGEventPost(0, $.CGEventCreateMouseEvent(src, 1, p, 0));
  $.CGEventPost(0, $.CGEventCreateMouseEvent(src, 2, p, 0));
  return 'ok';
}

function click(x, y) {
  var p = $.CGPointMake(x, y);
  $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 5, p, 0));
  $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 1, p, 0));
  $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 2, p, 0));
  return 'ok';
}

function handle(req) {
  switch (req.op) {
    case 'windows': return windows(req.pid);
    case 'ax': return ax(req.pid);
    case 'hit': return hit(req.pid, req.x, req.y);
    case 'place': return place(req.pid, req.x, req.y, req.w, req.h);
    case 'click': return click(req.x, req.y);
    case 'pclick': return privateClick(req.x, req.y);
    case 'raise': return raise(req.pid);
    case 'idle': return idle();
    case 'focused': return focused();
    case 'sysfront': return sysFront(req.pid);
    case 'displays': return displays();
    case 'mode': return setMode(req.w, req.h);
    case 'key':
      var d = $.CGEventCreateKeyboardEvent(null, req.code, true);
      $.CGEventPost(0, d);
      $.CGEventPost(0, $.CGEventCreateKeyboardEvent(null, req.code, false));
      return 'ok';
    case 'front':
      $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.01));
      return $.NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;
    case 'activate2':
      var ra = $.NSRunningApplication.runningApplicationWithProcessIdentifier(req.pid);
      var r = ra.activateWithOptions(3);
      $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.01));
      return r;
    case 'activate':
      return $.NSRunningApplication.runningApplicationWithProcessIdentifier(req.pid).activateWithOptions(2);
    default: return 'unknown ' + req.op;
  }
}

function run() {
  var buffer = '';
  for (;;) {
    var data = stdin.availableData;
    if (Number(data.length) === 0) { $.exit(0); }
    buffer += $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js;
    var nl;
    while ((nl = buffer.indexOf('\n')) >= 0) {
      var line = buffer.slice(0, nl);
      buffer = buffer.slice(nl + 1);
      if (line === '') { continue; }
      var start = Date.now();
      var req = JSON.parse(line);
      var out;
      try { out = { ok: handle(req) }; } catch (e) { out = { error: String(e) }; }
      out.op = req.op;
      out.ms = Date.now() - start;
      reply(out);
    }
  }
}
