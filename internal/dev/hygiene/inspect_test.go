package hygiene

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestInspectKeys(t *testing.T) { rule(t, "K036") }
func TestInspectKeysGuard(t *testing.T) {
	all := `state := map[string]any{"` + strings.Join(inspectKeys, `": 0, "`) + `": 0}`
	fsys := fstest.MapFS{}
	for _, dir := range inspectDrivers {
		fsys[dir+"/session.go"] = &fstest.MapFile{Data: []byte(all)}
	}
	if issues := CheckInspectKeys(fsys); len(issues) != 0 {
		t.Fatal("rejected drivers that name every key:", issues)
	}
	fsys["internal/driver/macos/session.go"] = &fstest.MapFile{Data: []byte(strings.Replace(all, `"processes"`, `"group_processes"`, 1))}
	fsys["internal/driver/macos/session_test.go"] = &fstest.MapFile{Data: []byte(`"processes"`)}
	issues := CheckInspectKeys(fsys)
	if len(issues) != 1 || issues[0] != "internal/driver/macos: the driver state lacks processes" {
		t.Fatal("accepted a renamed key:", issues)
	}
}
