package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// An app is a package plus its setup commands and config files. rig install
// <app> installs the package and runs the setup; rig apply puts the files in
// place. The app's name is its package name; [apps] in machine.toml only needs
// an entry when the defaults don't fit.

// appPaths returns the app's paths under home/: from [apps], or .config/<app>.
func (f *Fleet) appPaths(name string) []string {
	if app, ok := f.Config.Apps[name]; ok && len(app.Files) > 0 {
		return app.Files
	}
	return []string{".config/" + name}
}

// belongsTo reports whether a home-relative file is one of paths, or inside one.
func belongsTo(rel string, paths []string) bool {
	for _, p := range paths {
		p = strings.TrimSuffix(path.Clean(filepath.ToSlash(p)), "/")
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

// runSetup runs an app's setup commands with the terminal attached.
func (f *Fleet) runSetup(name string) error {
	setup := f.Config.Apps[name].Setup
	if len(setup) == 0 {
		return nil
	}
	for _, c := range setup {
		fmt.Println("$", c)
		cmd := exec.Command("sh", "-c", c)
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/C", c)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s setup %q failed: %w", name, c, err)
		}
	}
	st, err := f.loadState()
	if err != nil {
		return err
	}
	if st.Setup == nil {
		st.Setup = map[string]string{}
	}
	st.Setup[name] = setupPrint(setup)
	return f.saveState(st)
}

// setupPrint fingerprints an app's setup commands, so a changed command
// counts as a setup that hasn't run yet.
func setupPrint(setup []string) string {
	sum := sha256.Sum256([]byte(strings.Join(setup, "\n")))
	return hex.EncodeToString(sum[:8])
}

type setupCheck struct {
	app      string
	commands int
	changed  bool // ran before, with different commands
	waiting  bool // its package isn't installed yet
}

// pendingSetups lists the apps whose setup hasn't run on this machine, or
// has changed since it last ran. Plain rig install runs them, so an app that
// comes with the OS (and so is never installed by rig) still gets its setup.
func (f *Fleet) pendingSetups(pkgs []pkgStatus) ([]setupCheck, error) {
	st, err := f.loadState()
	if err != nil {
		return nil, err
	}
	var out []setupCheck
	for name, app := range f.Config.Apps {
		last, ran := st.Setup[name]
		if len(app.Setup) == 0 || last == setupPrint(app.Setup) {
			continue
		}
		out = append(out, setupCheck{app: name, commands: len(app.Setup), changed: ran, waiting: !packageReady(name, pkgs)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].app < out[j].app })
	return out, nil
}

// packageReady reports whether an app's package is installed, or isn't listed.
func packageReady(name string, pkgs []pkgStatus) bool {
	for _, s := range pkgs {
		if contains(s.wanted, name) && (s.bin == "" || contains(s.missing, name)) {
			return false
		}
	}
	return true
}

func printSetups(todo []setupCheck) {
	if len(todo) == 0 {
		return
	}
	fmt.Println("\nSetup  (rig install runs these)")
	for _, c := range todo {
		why := "not run on this machine yet"
		switch {
		case c.waiting:
			why = "after its package is installed"
		case c.changed:
			why = "commands changed since it last ran"
		}
		fmt.Printf("  + run      %s  (%d command(s), %s)\n", c.app, c.commands, why)
	}
}

// ignored reports whether a path relative to home matches one of the ignore
// patterns. Each pattern is tried against every part of the path, so "*.log"
// and "*backups*" work at any depth. .git folders are always ignored.
func ignored(rel string, patterns []string) bool {
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == ".git" {
			return true
		}
		for _, p := range patterns {
			if ok, _ := filepath.Match(p, part); ok {
				return true
			}
		}
	}
	return false
}
