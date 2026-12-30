package engine

import (
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/nao1215/kago/internal/fsutil"
)

// approvedImages is where a scenario's approved images live, the copy of its
// captures in the same layout under the artifacts directory, and which images
// this run used and approved.
type approvedImages struct {
	// dir holds the approved images of the scenario.
	dir string
	// mirror is Artifacts/__screens__ in the layout of dir.
	mirror string
	// update approves captured checkpoints and removes obsolete images.
	update bool
	// used names the images a shot or a screen wait of this run read.
	used map[string]bool
	// approved names the images this run approved, in update mode.
	approved map[string]bool
	// updated counts the images this run approved.
	updated int
}

func newApprovedImages(dir, mirror string, update bool) approvedImages {
	return approvedImages{dir: dir, mirror: mirror, update: update, used: map[string]bool{}, approved: map[string]bool{}}
}

// use marks the named image as read by this run, so it is not obsolete.
func (a *approvedImages) use(name string) { a.used[name] = true }

// path is the approved image of name.
func (a *approvedImages) path(name string) string { return filepath.Join(a.dir, name+".png") }

// load reads the approved image of name.
func (a *approvedImages) load(name string) (*image.RGBA, error) { return loadPNG(a.path(name)) }

// copy writes a capture of name to the mirror.
func (a *approvedImages) copy(name string, img *image.RGBA) error {
	return savePNG(filepath.Join(a.mirror, name+".png"), img)
}

// approve replaces the approved image of name with img.
func (a *approvedImages) approve(name string, img *image.RGBA) error {
	if err := savePNG(a.path(name), img); err != nil {
		return err
	}
	a.approved[name] = true
	a.updated++
	return nil
}

// approvesLater reports whether, in update mode, a shot of the scenario is
// to approve the named image that this run has not approved yet.
func (a *approvedImages) approvesLater(name string) bool {
	return a.update && !a.approved[name]
}

// extra fails on an approved image no step of the run read, or removes it
// in update mode.
func (a *approvedImages) extra() error {
	paths, err := fsutil.FilesNamed(a.dir, func(name string) bool { return strings.HasSuffix(name, ".png") })
	if err != nil {
		return err
	}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".png")
		if a.used[name] {
			continue
		}
		if !a.update {
			return assertion{"extra baseline: " + path}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}
