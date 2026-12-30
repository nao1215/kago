package engine

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestApprovedImagesApproveOnce counts each approval, writes the image where
// a later load reads it, and stops reporting a pending approval for it.
func TestApprovedImagesApproveOnce(t *testing.T) {
	images := newApprovedImages(t.TempDir(), t.TempDir(), true)
	if !images.approvesLater("opened") {
		t.Fatal("an unapproved image in update mode is not pending")
	}
	img := painted(color.RGBA{R: 255, A: 255})
	if err := images.approve("opened", img); err != nil {
		t.Fatal(err)
	}
	if images.approvesLater("opened") || images.updated != 1 {
		t.Fatalf("after approval: pending %v, updated %d", images.approvesLater("opened"), images.updated)
	}
	got, err := images.load("opened")
	if err != nil || !got.Rect.Eq(img.Rect) {
		t.Fatalf("load after approve: %v %v", got, err)
	}
	checking := newApprovedImages(t.TempDir(), "", false)
	if checking.approvesLater("opened") {
		t.Fatal("a run that does not approve has a pending approval")
	}
}

// TestApprovedImagesCopyToTheMirror writes a capture under the mirror in the
// layout of the approved images and leaves the approved images alone.
func TestApprovedImagesCopyToTheMirror(t *testing.T) {
	dir, mirror := t.TempDir(), t.TempDir()
	images := newApprovedImages(dir, mirror, false)
	if err := images.copy("initial", painted(color.RGBA{R: 255, A: 255})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mirror, "initial.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(images.path("initial")); !os.IsNotExist(err) {
		t.Fatalf("copy wrote an approved image: %v", err)
	}
}

// TestApprovedImagesExtra fails on an approved image no step used, keeps
// the used ones, and in update mode removes the unused one instead.
func TestApprovedImagesExtra(t *testing.T) {
	for _, update := range []bool{false, true} {
		dir := t.TempDir()
		images := newApprovedImages(dir, "", update)
		for _, name := range []string{"used", "stale"} {
			if err := savePNG(images.path(name), painted(color.RGBA{R: 255, A: 255})); err != nil {
				t.Fatal(err)
			}
		}
		images.use("used")
		err := images.extra()
		if !update {
			if err == nil || !strings.Contains(err.Error(), "extra baseline: "+images.path("stale")) {
				t.Fatalf("check mode: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(images.path("stale")); !os.IsNotExist(err) {
			t.Fatalf("update mode kept the unused image: %v", err)
		}
		if _, err := os.Stat(images.path("used")); err != nil {
			t.Fatalf("update mode removed a used image: %v", err)
		}
	}
}

// TestApprovedImagesExtraInADirectoryNamedLikeAPattern finds an extra
// approved image in a directory whose name holds the characters of a file
// name pattern, such as a web framework's [id] route.
func TestApprovedImagesExtraInADirectoryNamedLikeAPattern(t *testing.T) {
	for _, name := range []string{"[id]", "wip[", "a*b"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			continue // Windows has no such name.
		}
		if err := os.WriteFile(filepath.Join(dir, "stale.png"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		images := newApprovedImages(dir, "", false)
		if err := images.extra(); err == nil || !strings.Contains(err.Error(), "extra baseline: "+filepath.Join(dir, "stale.png")) {
			t.Errorf("%s: extra baseline: %v", name, err)
		}
	}
}
