package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// An app is a package plus its config files, so rig install <app> can set up
// just that one thing. The app's name is its package name; [apps] in
// machine.toml only needs an entry when the defaults don't fit.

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
	for _, c := range f.Config.Apps[name].Setup {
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
	return nil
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
