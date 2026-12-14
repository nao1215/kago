// Package fsutil holds file system operations whose behavior differs by
// operating system in a way kago has to absorb.
//
// Its only wait is Windows deletion's: a file or directory stays in use for
// a moment after the process that held it ended, as Go's testing package
// knows when it removes a test's temporary directory. It does not wait for
// an application's state; the engine waits for that on change
// notifications, files and approved images.
package fsutil
