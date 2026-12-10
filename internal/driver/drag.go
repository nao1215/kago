package driver

import "image"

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
