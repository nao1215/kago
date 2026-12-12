package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// goreleaserConfig is the part of .goreleaser.yml the release contract reads.
type goreleaserConfig struct {
	ProjectName string `yaml:"project_name"`
	Builds      []struct {
		Main    string   `yaml:"main"`
		Ldflags []string `yaml:"ldflags"`
		Goos    []string `yaml:"goos"`
		Goarch  []string `yaml:"goarch"`
	} `yaml:"builds"`
	Archives []struct {
		NameTemplate    string   `yaml:"name_template"`
		Formats         []string `yaml:"formats"`
		FormatOverrides []struct {
			Goos    string   `yaml:"goos"`
			Formats []string `yaml:"formats"`
		} `yaml:"format_overrides"`
	} `yaml:"archives"`
	Nfpms []struct {
		Formats      []string `yaml:"formats"`
		Dependencies []string `yaml:"dependencies"`
	} `yaml:"nfpms"`
	Checksum struct {
		NameTemplate string `yaml:"name_template"`
	} `yaml:"checksum"`
	Signs []struct {
		Cmd       string   `yaml:"cmd"`
		Signature string   `yaml:"signature"`
		Args      []string `yaml:"args"`
		Artifacts string   `yaml:"artifacts"`
	} `yaml:"signs"`
}

// TestReleaseAssetNames pins the release asset names and the signer identity.
// Installers build download URLs from the archive names and verify
// checksums.txt with its cosign bundle, whose identity is
// .github/workflows/release.yml on a v* tag. Renaming any of them breaks those
// installs while the release itself still succeeds.
func TestReleaseAssetNames(t *testing.T) {
	data, err := os.ReadFile("../../.goreleaser.yml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg goreleaserConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse .goreleaser.yml: %v", err)
	}
	if cfg.ProjectName != "kago" {
		t.Errorf("project_name = %q, want kago (the archive and package name prefix)", cfg.ProjectName)
	}
	if len(cfg.Builds) != 1 {
		t.Fatalf("builds has %d entries, want 1", len(cfg.Builds))
	}
	b := cfg.Builds[0]
	if b.Main != "./cmd/kago" {
		t.Errorf("builds.main = %q, want ./cmd/kago", b.Main)
	}
	if !slices.Equal(b.Goos, []string{"linux", "darwin", "windows"}) || !slices.Equal(b.Goarch, []string{"amd64", "arm64"}) {
		t.Errorf("builds target %v/%v, want [linux darwin windows]/[amd64 arm64]", b.Goos, b.Goarch)
	}
	if !slices.ContainsFunc(b.Ldflags, func(f string) bool {
		return strings.Contains(f, "-X github.com/nao1215/kago/internal/cli.Version=v{{ .Version }}")
	}) {
		t.Errorf("builds.ldflags = %v, want the tag version linked into cli.Version", b.Ldflags)
	}

	if len(cfg.Archives) != 1 {
		t.Fatalf("archives has %d entries, want 1", len(cfg.Archives))
	}
	a := cfg.Archives[0]
	// kago_<version without v>_<os>_<arch>.tar.gz, .zip on Windows
	if want := "{{ .ProjectName }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}"; a.NameTemplate != want {
		t.Errorf("archives.name_template = %q, want %q", a.NameTemplate, want)
	}
	if !slices.Equal(a.Formats, []string{"tar.gz"}) {
		t.Errorf("archives.formats = %v, want [tar.gz]", a.Formats)
	}
	if len(a.FormatOverrides) != 1 || a.FormatOverrides[0].Goos != "windows" || !slices.Equal(a.FormatOverrides[0].Formats, []string{"zip"}) {
		t.Errorf("archives.format_overrides = %+v, want zip for windows", a.FormatOverrides)
	}

	if len(cfg.Nfpms) != 1 || !slices.Equal(cfg.Nfpms[0].Formats, []string{"deb"}) {
		t.Fatalf("nfpms = %+v, want one deb package", cfg.Nfpms)
	}
	for _, dep := range []string{"labwc", "xwayland", "wlr-randr", "mesa-vulkan-drivers"} {
		if !slices.Contains(cfg.Nfpms[0].Dependencies, dep) {
			t.Errorf("the .deb does not depend on %s", dep)
		}
	}

	if cfg.Checksum.NameTemplate != "checksums.txt" {
		t.Errorf("checksum.name_template = %q, want checksums.txt", cfg.Checksum.NameTemplate)
	}
	if len(cfg.Signs) != 1 {
		t.Fatalf("signs has %d entries, want 1", len(cfg.Signs))
	}
	s := cfg.Signs[0]
	if s.Cmd != "cosign" || s.Artifacts != "checksum" {
		t.Errorf("signs = {cmd: %q, artifacts: %q}, want cosign signing the checksum file", s.Cmd, s.Artifacts)
	}
	// ${artifact} is checksums.txt, so the bundle is checksums.txt.sigstore.json.
	if s.Signature != "${artifact}.sigstore.json" || !slices.Contains(s.Args, "--bundle=${signature}") {
		t.Errorf("signs = {signature: %q, args: %v}, want a cosign bundle at ${artifact}.sigstore.json", s.Signature, s.Args)
	}

	wf, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatalf("the release workflow is part of the signer identity and must stay at .github/workflows/release.yml: %v", err)
	}
	var workflow struct {
		On struct {
			Push struct {
				Tags []string `yaml:"tags"`
			} `yaml:"push"`
		} `yaml:"on"`
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				With struct {
					SubjectPath string `yaml:"subject-path"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(wf, &workflow); err != nil {
		t.Fatalf("parse release.yml: %v", err)
	}
	if !slices.Equal(workflow.On.Push.Tags, []string{"v*"}) {
		t.Errorf("release.yml runs on tags %v, want [v*]", workflow.On.Push.Tags)
	}
	// Every archive format gets a GitHub attestation: v0.12.0 left the
	// Windows zips out, so gh attestation verify found nothing for them.
	var subjects []string
	for _, job := range workflow.Jobs {
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/attest-build-provenance@") {
				subjects = append(subjects, strings.Fields(step.With.SubjectPath)...)
			}
		}
	}
	for _, format := range append(slices.Clone(a.Formats), a.FormatOverrides[0].Formats...) {
		if !slices.Contains(subjects, "dist/*."+format) {
			t.Errorf("release.yml attests %v, without dist/*.%s", subjects, format)
		}
	}
}
