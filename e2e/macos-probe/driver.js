// Probe: list the windows of a process, click inside the first one, press a
// key, scroll, and print what CoreGraphics reports.
ObjC.import('Cocoa');
ObjC.import('CoreGraphics');

function windows(pid) {
  var ref = $.CGWindowListCopyWindowInfo(1 | 16, 0);
  var list = ObjC.deepUnwrap(ObjC.castRefToObject(ref));
  return list.filter(function (w) { return w.kCGWindowOwnerPID === pid; });
}

function post(e) { $.CGEventPost(0, e); }

function run(argv) {
  var pid = parseInt(argv[0], 10);
  var mine = windows(pid);
  console.log('windows ' + JSON.stringify(mine));
  if (mine.length === 0) { return 'no window'; }
  var b = mine[0].kCGWindowBounds;
  var x = b.X + b.Width / 2, y = b.Y + b.Height / 2 + 10;
  console.log('preflight post=' + $.CGPreflightPostEventAccess() + ' capture=' + $.CGPreflightScreenCaptureAccess());
  var p = $.CGPointMake(x, y);
  post($.CGEventCreateMouseEvent(null, 5, p, 0));
  delay(0.2);
  post($.CGEventCreateMouseEvent(null, 1, p, 0));
  post($.CGEventCreateMouseEvent(null, 2, p, 0));
  delay(0.5);
  // keycode 0 is 'a'; with the command flag cleared, shift held.
  var down = $.CGEventCreateKeyboardEvent(null, 0, true);
  $.CGEventSetFlags(down, 0x20000);
  post(down);
  var up = $.CGEventCreateKeyboardEvent(null, 0, false);
  $.CGEventSetFlags(up, 0x20000);
  post(up);
  delay(0.2);
  post($.CGEventCreateScrollWheelEvent2(null, 1, 1, -3, 0, 0));
  delay(0.5);
  console.log('front ' + $.NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier);
  return 'window ' + mine[0].kCGWindowNumber;
}
