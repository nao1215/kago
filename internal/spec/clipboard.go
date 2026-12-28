package spec

// Clipboard is what a clipboard step copies: exactly one of its keys.
type Clipboard struct {
	// Text is copied text.
	Text *string `json:"text,omitempty"`
	// Image is a PNG file beside the spec, copied as a picture.
	Image string `json:"image,omitempty"`
	// Files are files or folders of the scenario workdir, copied as a file manager copies them.
	Files []string `json:"files,omitempty"`
}
