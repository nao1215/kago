package hygiene

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/nao1215/kago/internal/spec"
)

// SincePath is the committed record of the kago release that introduced each
// spec key, in each scope, and each diagnostic code.
const SincePath = "schema/since.json"

// Unreleased marks an entry merged to main and not yet in a release; the
// release pull request replaces it with the new version.
const Unreleased = "unreleased"

// releaseTag matches a release version, vX.Y.Z.
var releaseTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// Since maps entries to the release that introduced them: Keys by Scope.key,
// Diagnostics by code.
type Since struct {
	// Keys maps Scope.key to a release or Unreleased.
	Keys map[string]string `json:"keys"`
	// Diagnostics maps a code to a release or Unreleased.
	Diagnostics map[string]string `json:"diagnostics"`
}

// sinceEntries lists the Scope.key pairs of a vocabulary reference and the
// codes of a diagnostic catalogue.
func sinceEntries(vocabulary, catalog []byte) (keys, codes []string, err error) {
	for _, line := range strings.Split(string(vocabulary), "\n") {
		fields := strings.Split(line, " | ")
		if strings.TrimSpace(line) == "" || len(fields) < 3 {
			continue
		}
		for _, scope := range strings.Split(fields[1], ", ") {
			keys = append(keys, scope+"."+fields[0])
		}
	}
	var entries []struct {
		// Code is the diagnostic code.
		Code string `json:"code"`
	}
	if err := json.Unmarshal(catalog, &entries); err != nil {
		return nil, nil, fmt.Errorf("diagnostic catalogue: %w", err)
	}
	for _, e := range entries {
		codes = append(codes, e.Code)
	}
	return keys, codes, nil
}

// CurrentSinceSources returns the vocabulary reference and diagnostic
// catalogue the spec and diagnostic packages generate now.
func CurrentSinceSources() (vocabulary, catalog []byte, err error) {
	catalog, err = DiagnosticCatalog()
	return spec.VocabularyReference(), catalog, err
}

// ReleasedSince returns, for every entry the release tags hold, the first
// tag in version order whose schema files contain it. read returns a file of
// a tag, or an error when the tag lacks it; such a tag is skipped.
func ReleasedSince(tags []string, read func(tag, file string) ([]byte, error)) Since {
	tags = slices.DeleteFunc(slices.Clone(tags), func(tag string) bool { return !releaseTag.MatchString(tag) })
	slices.SortFunc(tags, compareReleases)
	found := Since{Keys: map[string]string{}, Diagnostics: map[string]string{}}
	for _, tag := range tags {
		vocabulary, err := read(tag, "schema/vocabulary.txt")
		if err != nil {
			continue
		}
		catalog, err := read(tag, DiagnosticsPath)
		if err != nil {
			continue
		}
		keys, codes, err := sinceEntries(vocabulary, catalog)
		if err != nil {
			continue
		}
		firstSeen(found.Keys, keys, tag)
		firstSeen(found.Diagnostics, codes, tag)
	}
	return found
}

// firstSeen records tag for each entry not yet recorded.
func firstSeen(found map[string]string, entries []string, tag string) {
	for _, e := range entries {
		if found[e] == "" {
			found[e] = tag
		}
	}
}

// compareReleases orders two vX.Y.Z versions numerically.
func compareReleases(a, b string) int {
	x, y := releaseTag.FindStringSubmatch(a), releaseTag.FindStringSubmatch(b)
	for i := 1; i < len(x); i++ {
		m, n := strings.TrimLeft(x[i], "0"), strings.TrimLeft(y[i], "0")
		if c := cmp.Or(len(m)-len(n), strings.Compare(m, n)); c != 0 {
			return c
		}
	}
	return 0
}

// SyncSince returns old holding exactly the entries of vocabulary and
// catalog: a released stamp of old is kept, an entry otherwise takes its
// release from released, and an entry in neither is Unreleased.
func SyncSince(old, released Since, vocabulary, catalog []byte) (Since, error) {
	keys, codes, err := sinceEntries(vocabulary, catalog)
	if err != nil {
		return Since{}, err
	}
	return Since{Keys: syncEntries(old.Keys, released.Keys, keys), Diagnostics: syncEntries(old.Diagnostics, released.Diagnostics, codes)}, nil
}

func syncEntries(old, released map[string]string, entries []string) map[string]string {
	out := map[string]string{}
	for _, e := range entries {
		switch {
		case releaseTag.MatchString(old[e]):
			out[e] = old[e]
		case released[e] != "":
			out[e] = released[e]
		default:
			out[e] = Unreleased
		}
	}
	return out
}

// StampSince replaces every Unreleased entry with version.
func StampSince(s Since, version string) error {
	if !releaseTag.MatchString(version) {
		return fmt.Errorf("stamp %q is not a release version vX.Y.Z", version)
	}
	for _, entries := range []map[string]string{s.Keys, s.Diagnostics} {
		for e, v := range entries {
			if v == Unreleased {
				entries[e] = version
			}
		}
	}
	return nil
}

// ParseSince decodes since.json; an empty input is an empty record.
func ParseSince(data []byte) (Since, error) {
	s := Since{Keys: map[string]string{}, Diagnostics: map[string]string{}}
	if len(data) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", SincePath, err)
	}
	return s, nil
}

// MarshalSince encodes s with sorted keys, as since.json is committed.
func MarshalSince(s Since) ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	return append(data, '\n'), err
}

// CheckSince requires since.json to hold exactly the entries of vocabulary
// and catalog, each a release version or Unreleased.
func CheckSince(data, vocabulary, catalog []byte) []string {
	s, err := ParseSince(data)
	if err != nil {
		return []string{err.Error()}
	}
	keys, codes, err := sinceEntries(vocabulary, catalog)
	if err != nil {
		return []string{err.Error()}
	}
	issues := checkSinceEntries("key", s.Keys, keys)
	return append(issues, checkSinceEntries("diagnostic", s.Diagnostics, codes)...)
}

func checkSinceEntries(what string, got map[string]string, want []string) []string {
	var issues []string
	for _, e := range want {
		if _, ok := got[e]; !ok {
			issues = append(issues, fmt.Sprintf("%s: %s %s has no release; run go tool kagodev generate", SincePath, what, e))
		}
	}
	for _, e := range slices.Sorted(maps.Keys(got)) {
		if !slices.Contains(want, e) {
			issues = append(issues, fmt.Sprintf("%s: %s %s no longer exists; run go tool kagodev generate", SincePath, what, e))
		} else if v := got[e]; v != Unreleased && !releaseTag.MatchString(v) {
			issues = append(issues, fmt.Sprintf("%s: %s %s has %q, want vX.Y.Z or %s", SincePath, what, e, v, Unreleased))
		}
	}
	return issues
}
