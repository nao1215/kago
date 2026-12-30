//go:build linux

package linuxhost

import (
	"context"
	"strings"

	"github.com/nao1215/kago/internal/diag"
	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/gui"
	"github.com/nao1215/kago/internal/process"
)

// Requirements are what a Linux driver needs on the host besides Mesa's
// software Vulkan driver, which every one of them needs.
type Requirements struct {
	// Executables are the programs the driver starts, checked in order.
	Executables []string
	// Packages are the Debian and Ubuntu packages that hold them.
	Packages string
}

// Check reports every executable find does not find and a missing Vulkan
// ICD in one diagnostic, with the apt command that installs them.
func (r Requirements) Check(find func(string) error, icd string) error {
	var missing []string
	for _, name := range r.Executables {
		if err := find(name); err != nil {
			missing = append(missing, name)
		}
	}
	if icd == "" {
		missing = append(missing, "Mesa lavapipe ICD (mesa-vulkan-drivers)")
	}
	if len(missing) != 0 {
		return diag.Dependencies.Errorf("missing: %s; Debian/Ubuntu: sudo apt install %s mesa-vulkan-drivers", strings.Join(missing, ", "), r.Packages)
	}
	return nil
}

// Prepare readies h for a session whose output is width by height: it
// checks the size and r, creates the private runtime directory and sets
// the fields a session starts with.
func (h *Host) Prepare(ctx context.Context, width, height int, r Requirements) error {
	if err := gui.CheckSize(width, height); err != nil {
		return err
	}
	icd, err := softwareVulkan()
	if err != nil {
		return err
	}
	if err := r.Check(process.CheckExecutable, icd); err != nil {
		return err
	}
	dir, err := newRuntime()
	if err != nil {
		return err
	}
	h.Runtime, h.Width, h.Height, h.Timeout, h.ICD = dir, width, height, driver.OperationTimeout(ctx), icd
	h.Log, h.AppLog = process.NewLog(), process.NewLog()
	return nil
}

// ExecWith runs app's command with env, the application's environment, in
// a process group of its own.
func (h *Host) ExecWith(ctx context.Context, env []string, app driver.App) ([]byte, error) {
	return process.RunWith(ctx, app.Dir, env, OwnedProcess(), app.Command, app.Args...)
}

// StartApp starts the application with env in a process group of its own,
// writing its output to AppLog. It lives as long as ctx.
func (h *Host) StartApp(ctx context.Context, env []string, app driver.App) error {
	child, err := process.Start(ctx, app.Command, app.Args, env, app.Dir, h.AppLog, OwnedProcess())
	if err != nil {
		return err
	}
	h.App = child
	return nil
}
