package hygiene

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	sinceVocabulary = "app | Scenario, Spec | App | required:  | choice:  | Launch.\ncommand | App | string | required:  | choice:  | Program.\n"
	sinceCatalog    = `[{"code": "KGO2001"}, {"code": "KGO3001"}]`
)

func TestSince(t *testing.T) {
	// #nosec G304 -- The release record is inside the repository being checked.
	data, err := os.ReadFile(filepath.Join(repository(t), SincePath))
	if err != nil {
		t.Fatal(err)
	}
	vocabulary, catalog, err := CurrentSinceSources()
	if err != nil {
		t.Fatal(err)
	}
	if issues := CheckSince(data, vocabulary, catalog); len(issues) > 0 {
		t.Fatal(strings.Join(issues, "\n"))
	}
	s, err := ParseSince(data)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := MarshalSince(s); err != nil || string(again) != string(data) {
		t.Fatalf("%s is not in its generated form; run go tool kagodev generate (%v)", SincePath, err)
	}
}

func TestSinceGuard(t *testing.T) {
	complete := `{"keys": {"App.command": "v0.1.0", "Scenario.app": "unreleased", "Spec.app": "v0.2.0"}, "diagnostics": {"KGO2001": "v0.1.0", "KGO3001": "v0.10.0"}}`
	if issues := CheckSince([]byte(complete), []byte(sinceVocabulary), []byte(sinceCatalog)); len(issues) != 0 {
		t.Fatal("rejected a complete record:", issues)
	}
	for name, c := range map[string]struct{ data, want string }{
		"missing key":     {strings.Replace(complete, `"App.command": "v0.1.0", `, "", 1), "key App.command has no release"},
		"removed key":     {strings.Replace(complete, `"Spec.app"`, `"Spec.size": "v0.1.0", "Spec.app"`, 1), "key Spec.size no longer exists"},
		"bad version":     {strings.Replace(complete, `"v0.2.0"`, `"0.2.0"`, 1), `key Spec.app has "0.2.0"`},
		"missing code":    {strings.Replace(complete, `"KGO2001": "v0.1.0", `, "", 1), "diagnostic KGO2001 has no release"},
		"not json":        {"{", SincePath},
		"bad diag stamp":  {strings.Replace(complete, `"v0.10.0"`, `"next"`, 1), `diagnostic KGO3001 has "next"`},
		"empty is absent": {"", "key App.command has no release"},
	} {
		issues := CheckSince([]byte(c.data), []byte(sinceVocabulary), []byte(sinceCatalog))
		if len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), c.want) {
			t.Errorf("%s: want an issue containing %q, got %v", name, c.want, issues)
		}
	}
}

func TestReleasedSinceTakesTheFirstTagInVersionOrder(t *testing.T) {
	files := map[string]map[string]string{
		"v0.10.0": {"schema/vocabulary.txt": sinceVocabulary, DiagnosticsPath: sinceCatalog},
		"v0.2.0":  {"schema/vocabulary.txt": "app | Spec | App | required:  | choice:  | qualifies:  | Launch.\n", DiagnosticsPath: `[{"code": "KGO2001"}]`},
		"v0.1.0":  {"schema/vocabulary.txt": "app | Spec | App | required:  | choice:  | Launch.\n"},
		"next":    {"schema/vocabulary.txt": sinceVocabulary, DiagnosticsPath: sinceCatalog},
	}
	read := func(tag, file string) ([]byte, error) {
		data, ok := files[tag][file]
		if !ok {
			return nil, errors.New("no file")
		}
		return []byte(data), nil
	}
	got := ReleasedSince([]string{"next", "v0.10.0", "v0.1.0", "v0.2.0"}, read)
	want := Since{
		Keys:        map[string]string{"Spec.app": "v0.2.0", "Scenario.app": "v0.10.0", "App.command": "v0.10.0"},
		Diagnostics: map[string]string{"KGO2001": "v0.2.0", "KGO3001": "v0.10.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSyncSinceKeepsStampsAndStampReleases(t *testing.T) {
	old := Since{
		Keys:        map[string]string{"Spec.app": "v0.1.0", "Scenario.app": Unreleased, "Spec.gone": "v0.1.0"},
		Diagnostics: map[string]string{"KGO2001": "v0.1.0"},
	}
	released := Since{Keys: map[string]string{"Spec.app": "v0.3.0", "Scenario.app": "v0.2.0"}, Diagnostics: map[string]string{}}
	got, err := SyncSince(old, released, []byte(sinceVocabulary), []byte(sinceCatalog))
	if err != nil {
		t.Fatal(err)
	}
	want := Since{
		Keys:        map[string]string{"Spec.app": "v0.1.0", "Scenario.app": "v0.2.0", "App.command": Unreleased},
		Diagnostics: map[string]string{"KGO2001": "v0.1.0", "KGO3001": Unreleased},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sync: got %v, want %v", got, want)
	}
	if err := StampSince(got, "0.8.0"); err == nil {
		t.Fatal("stamp accepted a version without v")
	}
	if err := StampSince(got, "v0.8.0"); err != nil {
		t.Fatal(err)
	}
	if got.Keys["App.command"] != "v0.8.0" || got.Diagnostics["KGO3001"] != "v0.8.0" || got.Keys["Spec.app"] != "v0.1.0" {
		t.Fatalf("stamp: %v", got)
	}
}
