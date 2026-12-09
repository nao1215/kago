// Probe: sample a window's pixels cheaply inside JXA.
ObjC.import('Cocoa');
ObjC.import('CoreGraphics');
function run(argv) {
  var id = parseInt(argv[0], 10), out = [];
  var previous = null;
  for (var i = 0; i < 20; i++) {
    var start = Date.now();
    var image;
    try {
      // kCGWindowListOptionIncludingWindow = 8, kCGWindowImageBoundsIgnoreFraming = 1
      image = $.CGWindowListCreateImage($.CGRectNull, 8, id, 1);
    } catch (e) { return 'create error ' + e; }
    if (!image || image.isNil && image.isNil()) { return 'nil image'; }
    var data = ObjC.castRefToObject($.CGDataProviderCopyData($.CGImageGetDataProvider(image)));
    var same = previous !== null && data.isEqualToData(previous);
    previous = data;
    out.push((Date.now() - start) + 'ms len=' + data.length + ' w=' + $.CGImageGetWidth(image) + ' same=' + same);
  }
  return out.join('\n');
}
