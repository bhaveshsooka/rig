package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// shellCheck compares the configured login shell with the current one.
type shellCheck struct {
	want    string // from config, e.g. "zsh"
	path    string // where the wanted shell is installed; empty if it isn't
	current string // the login shell now, e.g. "/bin/bash"
}

// needsChange reports whether apply should switch the login shell.
func (s shellCheck) needsChange() bool {
	return s.want != "" && filepath.Base(s.current) != s.want
}

// checkShell looks up the login shell. It only works where getent exists
// (Linux); elsewhere it reports nothing to do rather than guessing.
func (f *Fleet) checkShell() (shellCheck, error) {
	s := shellCheck{want: f.Config.Shell}
	if s.want == "" || runtime.GOOS != "linux" {
		return shellCheck{}, nil
	}
	u, err := user.Current()
	if err != nil {
		return s, err
	}
	out, err := exec.Command("getent", "passwd", u.Username).Output()
	if err != nil {
		return s, fmt.Errorf("looking up your login shell: %w", err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(fields) < 7 {
		return s, fmt.Errorf("unexpected getent output %q", out)
	}
	s.current = fields[6]
	s.path, _ = exec.LookPath(s.want)
	return s, nil
}

// changeShell runs chsh with the terminal attached, so it can ask for your
// password the way it always does. rig never edits /etc/passwd itself.
func (s shellCheck) changeShell() error {
	if s.path == "" {
		return fmt.Errorf("%s is not installed; add it to %s and run rig install first", s.want, packageFile)
	}
	fmt.Println("$ chsh -s", s.path)
	cmd := exec.Command("chsh", "-s", s.path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("chsh failed: %w", err)
	}
	fmt.Println("  Login shell changed; it takes effect from your next login.")
	return nil
}
