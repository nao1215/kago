// Probe: do the HID event counters count exactly the events kago posts?
ObjC.import('Cocoa');
ObjC.import('CoreGraphics');
function counts() {
  var any = 0xFFFFFFFF;
  return {
    hid: Number($.CGEventSourceCounterForEventType(1, any)),
    session: Number($.CGEventSourceCounterForEventType(0, any)),
    hidMove: Number($.CGEventSourceCounterForEventType(1, 5)),
    hidDown: Number($.CGEventSourceCounterForEventType(1, 1)),
    hidKey: Number($.CGEventSourceCounterForEventType(1, 10))
  };
}
function diff(a, b) { var o = {}; for (var k in a) { o[k] = b[k] - a[k]; } return JSON.stringify(o); }
function run() {
  var out = [];
  var priv = $.CGEventSourceCreate(-1);
  var hidsrc = $.CGEventSourceCreate(1);
  var cases = [
    ['null move x3', function () { for (var i = 0; i < 3; i++) { $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 5, $.CGPointMake(300 + i, 300), 0)); } }],
    ['null click', function () { var p = $.CGPointMake(310, 310); $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 1, p, 0)); $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 2, p, 0)); }],
    ['null key a', function () { $.CGEventPost(0, $.CGEventCreateKeyboardEvent(null, 0, true)); $.CGEventPost(0, $.CGEventCreateKeyboardEvent(null, 0, false)); }],
    ['private move x3', function () { for (var i = 0; i < 3; i++) { $.CGEventPost(0, $.CGEventCreateMouseEvent(priv, 5, $.CGPointMake(320 + i, 300), 0)); } }],
    ['private key a', function () { $.CGEventPost(0, $.CGEventCreateKeyboardEvent(priv, 0, true)); $.CGEventPost(0, $.CGEventCreateKeyboardEvent(priv, 0, false)); }],
    ['hidsrc move x3', function () { for (var i = 0; i < 3; i++) { $.CGEventPost(0, $.CGEventCreateMouseEvent(hidsrc, 5, $.CGPointMake(340 + i, 300), 0)); } }],
    ['session tap move x3', function () { for (var i = 0; i < 3; i++) { $.CGEventPost(1, $.CGEventCreateMouseEvent(null, 5, $.CGPointMake(360 + i, 300), 0)); } }],
    ['nothing', function () {}]
  ];
  cases.forEach(function (c) {
    var before = counts();
    c[1]();
    delay(0.3);
    out.push(c[0] + ': ' + diff(before, counts()));
  });
  return out.join('\n');
}
