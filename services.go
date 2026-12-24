package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// Services are systemd user units a machine should have enabled and running,
// listed in machine.toml as services = ["name.service", "name.timer"]. rig
// plan shows the ones that aren't; rig apply enables and starts them. Only
// user units: system services need root, and rig never runs as root.
//
// Units are listed rather than found, because tracking a unit file doesn't
// always mean it should run: a service started by a timer or a path unit
// isn't enabled itself, and a unit may be wanted on one machine only.

type serviceCheck struct {
	unit    string
	enabled bool
	active  bool
	found   bool // a unit file exists: in the fleet, or one systemd knows (from a package)
}

func (s serviceCheck) state() string {
	var parts []string
	if !s.enabled {
		parts = append(parts, "not enabled")
	}
	if !s.active {
		parts = append(parts, "not running")
	}
	return strings.Join(parts, ", ")
}

// systemctl runs systemctl --user. It's a variable so tests can stand in for it.
var systemctl = func(args ...string) (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("systemd is Linux only")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return "", fmt.Errorf("systemctl not found")
	}
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// checkServices returns the listed units that aren't enabled and running. On a
// machine without systemd it returns none, and a note saying why.
func (f *Fleet) checkServices() (todo []serviceCheck, note string) {
	if len(f.Config.Services) == 0 {
		return nil, ""
	}
	if _, err := systemctl("--version"); err != nil {
		return nil, fmt.Sprintf("skipping %d service(s): %v", len(f.Config.Services), err)
	}
	for _, unit := range f.Config.Services {
		s := serviceCheck{unit: unit}
		enabled, _ := systemctl("is-enabled", unit) // exits non-zero unless enabled
		s.found = !unitNotFound(enabled) || f.unitInFleet(unit)
		switch enabled {
		case "enabled", "enabled-runtime", "static", "indirect", "alias":
			s.enabled = true // static units have nothing to enable; they only need starting
		}
		active, _ := systemctl("is-active", unit)
		s.active = active == "active"
		if !s.enabled || !s.active {
			todo = append(todo, s)
		}
	}
	return todo, ""
}

// unitNotFound reads systemctl is-enabled output: "not-found" on current
// systemd, an error naming a missing file on older versions.
func unitNotFound(out string) bool {
	return out == "not-found" || strings.Contains(out, "No such file or directory")
}

// unitInFleet reports whether the fleet tracks the unit's file, or for an
// instance like name@arg.service, its template name@.service.
func (f *Fleet) unitInFleet(unit string) bool {
	if f.inFleet(".config/systemd/user/" + unit) {
		return true
	}
	if at := strings.Index(unit, "@"); at > 0 {
		if dot := strings.LastIndex(unit, "."); dot > at {
			return f.inFleet(".config/systemd/user/" + unit[:at+1] + unit[dot:])
		}
	}
	return false
}

// startServices enables and starts units, after reloading systemd so it sees
// unit files rig has just linked or a package has just installed. A unit
// that still has no file anywhere is reported plainly instead of handed to
// systemctl.
func (f *Fleet) startServices(todo []serviceCheck) (changed, skipped int) {
	if len(todo) == 0 {
		return 0, 0
	}
	if out, err := systemctl("daemon-reload"); err != nil {
		fmt.Printf("  ! services: systemctl --user daemon-reload failed: %s\n", lastLine(out, err))
		return 0, len(todo)
	}
	for _, s := range todo {
		if !s.found {
			if enabled, _ := systemctl("is-enabled", s.unit); unitNotFound(enabled) {
				fmt.Printf("  ! service   %s: no unit file, in the fleet or from any package\n", s.unit)
				skipped++
				continue
			}
		}
		if out, err := systemctl("enable", "--now", s.unit); err != nil {
			fmt.Printf("  ! service   %s: %s\n", s.unit, lastLine(out, err))
			skipped++
			continue
		}
		fmt.Printf("  + service   %s enabled and started\n", s.unit)
		changed++
	}
	return changed, skipped
}

func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	return err.Error()
}

func printServices(todo []serviceCheck, note string) {
	if len(todo) == 0 && note == "" {
		return
	}
	fmt.Println("\nServices")
	if note != "" {
		fmt.Println("  ", note)
	}
	for _, s := range todo {
		if !s.found {
			fmt.Printf("  ? enable    %s  (no unit file found yet; fine if a package rig is about to install provides it)\n", s.unit)
			continue
		}
		fmt.Printf("  + enable    %s  (%s)\n", s.unit, s.state())
	}
}
