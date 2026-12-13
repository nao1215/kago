package driver

import (
	"context"
	"image"
	"time"
)

// dragSteps is how many pointer motions a drag sends from its start to its
// end, on every driver.
const dragSteps = 5

// DragPath returns the points a drag's pointer moves through after the
// press at (p[0], p[1]), the last one its end (p[2], p[3]), in the
// coordinates p uses. Every driver moves through the same points.
func DragPath(p []int) []image.Point {
	path := make([]image.Point, 0, dragSteps)
	for i := 1; i <= dragSteps; i++ {
		path = append(path, image.Pt(p[0]+(p[2]-p[0])*i/dragSteps, p[1]+(p[3]-p[1])*i/dragSteps))
	}
	return path
}

// A drag releases its button once the screen stayed unchanged for
// releaseQuiet after the last move, or after releaseWait at most: a toolkit
// such as egui handles the events of one frame together and ignores the
// moves of the frame that releases, so the release waits until the
// application drew the last move, as a hand stops before it lets go.
const (
	releaseQuiet = 100 * time.Millisecond
	releaseWait  = time.Second
)

// AwaitDrawn returns once repaints, a count of the screen's changes, stayed
// the same for releaseQuiet, or after releaseWait for an application that
// keeps repainting. A driver calls it between a drag's last move and its
// release.
func AwaitDrawn(ctx context.Context, interval time.Duration, repaints func() uint64) error {
	start := time.Now()
	last, since := repaints(), start
	return Poll(ctx, interval, func() (bool, error) {
		now := time.Now()
		if n := repaints(); n != last {
			last, since = n, now
		}
		return now.Sub(since) >= releaseQuiet || now.Sub(start) >= releaseWait, nil
	}, nil)
}
