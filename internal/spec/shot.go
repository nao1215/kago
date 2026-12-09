package spec

// Shot identifies a baseline and optional comparison overrides.
type Shot struct {
	// AllowBlank permits a uniform capture or an entirely transparent approved image.
	AllowBlank bool `json:"allow_blank,omitempty"`
	// Name identifies the approved PNG.
	Name string `json:"name,omitempty"`
	// Masks contains ignored [x,y,width,height] rectangles.
	Masks Rectangles `json:"masks,omitempty"`
	// Threshold overrides suite comparison settings.
	Threshold Threshold `json:"threshold,omitempty"`
}
