// place moves and sizes a window of a process through System Events, run
// by osascript as JXA once per request: System Events can hold a request to
// a process that is exiting for minutes, and the driver ends this process
// instead of the bridge. Its arguments are the process id, the window's
// frame as x, y, width and height, and the frame to give it; it prints true
// once it set the frame, false when the process has no such window.
function run(argv) {
  var n = argv.map(function (a) { return parseInt(a, 10); });
  var pid = n[0], from = n.slice(1, 5), to = n.slice(5, 9);
  var found = Application('System Events').processes.whose({ unixId: pid })();
  if (found.length === 0) { throw new Error('System Events has no process ' + pid); }
  var list = found[0].windows();
  for (var i = 0; i < list.length; i++) {
    var at = list[i].position(), size = list[i].size();
    if (at[0] === from[0] && at[1] === from[1] && size[0] === from[2] && size[1] === from[3]) {
      list[i].position = [to[0], to[1]];
      list[i].size = [to[2], to[3]];
      return 'true';
    }
  }
  return 'false';
}
