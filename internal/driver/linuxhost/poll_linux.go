//go:build linux

package linuxhost

import "time"

// PollInterval spaces the queries of a Linux driver's driver.Poll: the
// window tree, geometry, captures, the runtime directory and sockets.
const PollInterval = 10 * time.Millisecond
