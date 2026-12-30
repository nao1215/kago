//go:build linux

package linuxhost

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// slowResident is readResident as it was before it reused a buffer: the
// reference the faster reader must agree with.
func slowResident(path string) (residentProcess, error) {
	// #nosec G304 -- The path is a process stat file or a fixture of the test.
	data, err := os.ReadFile(path)
	if err != nil {
		return residentProcess{}, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return residentProcess{}, fmt.Errorf("malformed process stat %s", path)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 22 {
		return residentProcess{}, fmt.Errorf("short process stat %s", path)
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return residentProcess{}, err
	}
	pages, err := strconv.ParseUint(fields[21], 10, 64)
	if err != nil {
		return residentProcess{}, err
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return residentProcess{}, err
	}
	return residentProcess{zombie: fields[0] == "Z", parent: parent, group: group, pages: pages, started: fields[19]}, nil
}

// agree fails unless the reader with buf and the reference return the same
// process and the same error text for path.
func agree(t *testing.T, buf *[]byte, path string) {
	t.Helper()
	got, gotErr := readStat(path, buf)
	want, wantErr := slowResident(path)
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || got != want {
		t.Fatalf("%s: got %+v, %v; want %+v, %v", path, got, gotErr, want, wantErr)
	}
	if (gotErr == nil) != (wantErr == nil) || os.IsNotExist(gotErr) != os.IsNotExist(wantErr) {
		t.Fatalf("%s: error kinds differ: %v and %v", path, gotErr, wantErr)
	}
}

// TestReadStatAgreesWithTheReference reads the stat files of every process
// of this machine and written ones, valid and broken, with one buffer, as
// snapshot does, and compares each with the reference reader. A live stat
// file changes between two reads, so each is copied once and both readers
// read the copy.
func TestReadStatAgreesWithTheReference(t *testing.T) {
	var buf []byte
	dir := t.TempDir()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		// #nosec G304 -- The path is the stat file of a process.
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			// The process exited.
			continue
		}
		path := filepath.Join(dir, "proc-"+entry.Name())
		// #nosec G703 -- The copy goes to the test's temporary directory under a numeric name.
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		agree(t, &buf, path)
	}
	fields := "S 1 2 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 123 0 7"
	texts := []string{"", "1 missing fields", "1 (short) S 0", "1 (a) " + fields, "1 (a) b) Z" + fields[1:] + "\n",
		"1 (tab\tname)\t" + strings.ReplaceAll(fields, " ", "\t"), "1 (x) " + strings.Replace(fields, "1", "x", 1),
		"1 (x) " + strings.Replace(fields, " 7", " -7", 1), "1 (x) " + strings.Repeat("9 ", 4000), "1 (x)\u00a0" + fields,
		"1 (" + strings.Repeat("long name ", 300) + ") " + fields}
	for i, text := range texts {
		path := filepath.Join(dir, strconv.Itoa(i))
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		agree(t, &buf, path)
	}
	agree(t, &buf, filepath.Join(dir, "absent"))
	agree(t, &buf, dir)
}

// FuzzReadStat compares the reader with the reference on any stat text.
func FuzzReadStat(f *testing.F) {
	f.Add("1 (a) S 1 2 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 123 0 7")
	f.Fuzz(func(t *testing.T, text string) {
		path := filepath.Join(t.TempDir(), "stat")
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		var buf []byte
		agree(t, &buf, path)
	})
}

// BenchmarkSnapshot reads this machine's proc filesystem once per round.
func BenchmarkSnapshot(b *testing.B) {
	for b.Loop() {
		if _, err := snapshot(b.Context(), "/proc"); err != nil {
			b.Fatal(err)
		}
	}
}
