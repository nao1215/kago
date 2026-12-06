package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportEscapesContent(t *testing.T) {
	dir := t.TempDir()
	r := Result{Name: "<script>alert(1)</script>", Error: "<img src=x onerror=alert(1)>"}
	if err := WriteReport(dir, []Result{r}); err != nil {
		t.Fatal(err)
	}
	// #nosec G304 -- The caller supplies a local spec, baseline or artifact path to this file operation.
	data, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), r.Name) || !strings.Contains(string(data), "&lt;script&gt;") {
		t.Fatal("report did not escape scenario text")
	}
	if err := WriteReport(filepath.Join(dir, "report.html", "child"), nil); err == nil {
		t.Fatal("write failure hidden")
	}
}
