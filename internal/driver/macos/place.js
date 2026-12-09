// place moves and sizes a window of a process, run by osascript as JXA
// once per request. Its arguments are the process id, the window's frame as
// x, y, width and height in global points from the top left, and the frame
// to give it. It prints how it set the frame, or false when the process has
// no such window.
//
// The accessibility API sets the frame directly, each request bounded by a
// messaging timeout. System Events, the way an AppleScript would, is the
// fallback only: it can hold a request to a process that is exiting for
// minutes, and every later request waits behind it.
ObjC.import('Cocoa');
ObjC.import('ApplicationServices');

ObjC.bindFunction('AXValueCreate', ['id', ['unsigned int', 'void*']]);
ObjC.bindFunction('AXUIElementSetAttributeValue', ['int', ['id', 'id', 'id']]);

// AXValue types of a point and a size.
var pointValue = 1, sizeValue = 2;

var base64Digits = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

// pair returns two CGFloats, 64-bit doubles on every Mac kago runs on, as
// data whose bytes AXValueCreate reads. The data must outlive that call.
function pair(a, b) {
  var bytes = new Uint8Array(new Float64Array([a, b]).buffer), text = '';
  for (var i = 0; i < bytes.length; i += 3) {
    var n = (bytes[i] << 16) | ((bytes[i + 1] || 0) << 8) | (bytes[i + 2] || 0);
    text += base64Digits[n >> 18 & 63] + base64Digits[n >> 12 & 63] +
      (i + 1 < bytes.length ? base64Digits[n >> 6 & 63] : '=') + (i + 2 < bytes.length ? base64Digits[n & 63] : '=');
  }
  return $.NSData.alloc.initWithBase64EncodedStringOptions($(text), 0);
}

function attribute(element, name) {
  var ref = Ref();
  if ($.AXUIElementCopyAttributeValue(element, $(name), ref) !== 0) { return null; }
  return ObjC.castRefToObject(ref[0]);
}

// frameOf reads the AXFrame of an element as [x, y, width, height].
function frameOf(element) {
  var value = attribute(element, 'AXFrame');
  if (value === null) { return null; }
  var text = value.description.js;
  return ['x', 'y', 'w', 'h'].map(function (key) {
    var m = new RegExp('\\b' + key + ':(-?[0-9.]+)').exec(text);
    return m ? Math.round(parseFloat(m[1])) : NaN;
  });
}

function same(a, b) {
  return a[0] === b[0] && a[1] === b[1] && a[2] === b[2] && a[3] === b[3];
}

// byAccessibility sets the frame through the accessibility API. It returns
// true or false as place does, and throws when the API cannot be used.
function byAccessibility(pid, from, to) {
  var app = $.AXUIElementCreateApplication(pid);
  $.AXUIElementSetMessagingTimeout(app, 2);
  var list = attribute(app, 'AXWindows');
  if (list === null) { throw new Error('process ' + pid + ' lists no windows to accessibility'); }
  for (var i = 0; i < list.count; i++) {
    var w = list.objectAtIndex(i), frame = frameOf(w);
    if (frame === null || !same(frame, from)) { continue; }
    var at = pair(to[0], to[1]), size = pair(to[2], to[3]);
    var moved = $.AXUIElementSetAttributeValue(w, $('AXPosition'), $.AXValueCreate(pointValue, at.bytes));
    var sized = $.AXUIElementSetAttributeValue(w, $('AXSize'), $.AXValueCreate(sizeValue, size.bytes));
    if (moved !== 0 || sized !== 0) { throw new Error('accessibility refused the frame: position ' + moved + ', size ' + sized); }
    return true;
  }
  return false;
}

function bySystemEvents(pid, from, to) {
  var found = Application('System Events').processes.whose({ unixId: pid })();
  if (found.length === 0) { throw new Error('System Events has no process ' + pid); }
  var list = found[0].windows();
  for (var i = 0; i < list.length; i++) {
    var at = list[i].position(), size = list[i].size();
    if (same([at[0], at[1], size[0], size[1]], from)) {
      list[i].position = [to[0], to[1]];
      list[i].size = [to[2], to[3]];
      return true;
    }
  }
  return false;
}

function run(argv) {
  var n = argv.map(function (a) { return parseInt(a, 10); });
  var pid = n[0], from = n.slice(1, 5), to = n.slice(5, 9);
  try {
    return byAccessibility(pid, from, to) ? 'accessibility' : 'false';
  } catch (e) {
    return bySystemEvents(pid, from, to) ? 'system events after: ' + e : 'false';
  }
}
