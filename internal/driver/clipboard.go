package driver

import "strings"

// Clipboard is what a clipboard step puts on the system clipboard: PNG when
// it is set, else Files when there are any, else Text.
type Clipboard struct {
	// Text is copied text.
	Text string
	// PNG is a copied picture, encoded as PNG.
	PNG []byte
	// Files are the absolute paths of files copied in a file manager.
	Files []string
}

// PathText is the text a file manager copies beside its files: a path a line.
func (c Clipboard) PathText() string { return strings.Join(c.Files, "\n") }
