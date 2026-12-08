package hygiene

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"

	"github.com/nao1215/kago/internal/spec"
)

// InputBetweenShots lists the pairs of consecutive shots of each scenario
// of suite that have an input step between them, as scenario/shot names.
// The steps of a repeat count once, in place.
func InputBetweenShots(suite *spec.Spec) [][2]string {
	var pairs [][2]string
	for _, scenario := range suite.Scenarios {
		previous, input := "", false
		var walk func(steps []spec.Step)
		walk = func(steps []spec.Step) {
			for _, step := range steps {
				switch {
				case step.Repeat != nil:
					walk(step.Repeat.Steps)
				case step.Shot != nil:
					name := scenario.Name + "/" + step.Shot.Name
					if previous != "" && input && previous != name {
						pairs = append(pairs, [2]string{previous, name})
					}
					previous, input = name, false
				case step.Key != nil || step.Type != nil || step.Click != nil || step.Move != nil || step.Drag != nil || step.Wheel != nil:
					input = true
				}
			}
		}
		walk(scenario.Steps)
	}
	return pairs
}

// IdenticalShots reports each pair of InputBetweenShots, over the specs in
// dir, whose approved images under dir/__screens__/<platform> hold the same
// pixels: the input between the shots changed nothing either checks.
func IdenticalShots(dir string) ([]string, error) {
	specs, err := filepath.Glob(filepath.Join(dir, "*.kago.yaml"))
	if err != nil {
		return nil, err
	}
	var pairs [][2]string
	for _, path := range specs {
		// #nosec G304 -- The glob enumerates repository specs.
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		suite, err := spec.Parse(path, data)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, InputBetweenShots(suite)...)
	}
	platforms, err := os.ReadDir(filepath.Join(dir, "__screens__"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var found []string
	for _, platform := range platforms {
		base := filepath.Join(dir, "__screens__", platform.Name())
		for _, pair := range pairs {
			first, second := filepath.Join(base, pair[0]+".png"), filepath.Join(base, pair[1]+".png")
			same, err := samePixels(first, second)
			if err != nil {
				return nil, err
			}
			if same {
				found = append(found, fmt.Sprintf("%s and %s hold the same pixels although input came between them", first, second))
			}
		}
	}
	return found, nil
}

// samePixels reports whether the PNG images at a and b both exist and hold
// the same pixels.
func samePixels(a, b string) (bool, error) {
	var images []*image.RGBA
	for _, path := range []string{a, b} {
		// #nosec G304 -- The paths are approved images beneath a repository spec directory.
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
		rgba := image.NewRGBA(img.Bounds())
		draw.Draw(rgba, rgba.Rect, img, img.Bounds().Min, draw.Src)
		images = append(images, rgba)
	}
	return images[0].Rect.Size() == images[1].Rect.Size() && slices.Equal(images[0].Pix, images[1].Pix), nil
}
