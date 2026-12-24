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
		return fmt.Errorf("%s is not installed; add it to %s", s.want, packageFile)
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

// installShellFirst installs the configured shell before any other package,
// so setups that need it (oh-my-zsh and the like) and the login-shell change
// can rely on it. The shell's package is the one listed in packages.toml under
// the shell's own name, e.g. zsh. It returns pkgs with the shell taken out of
// the missing lists, and whether it installed it.
func (f *Fleet) installShellFirst(pkgs []pkgStatus) ([]pkgStatus, bool, error) {
	sh := f.Config.Shell
	if sh == "" {
		return pkgs, false, nil
	}
	out := make([]pkgStatus, len(pkgs))
	copy(out, pkgs)
	for i, s := range out {
		if s.bin == "" || !contains(s.missing, sh) {
			continue
		}
		fmt.Printf("%s: installing the shell, %s, first\n", s.manager.name, sh)
		one := s
		one.missing = []string{sh}
		if err := one.installMissing(); err != nil {
			return pkgs, false, err
		}
		var rest []string
		for _, p := range s.missing {
			if p != sh {
				rest = append(rest, p)
			}
		}
		out[i].missing = rest
		return out, true, nil
	}
	return pkgs, false, nil
}

// shellListed reports whether the configured shell is in packages.toml.
func (f *Fleet) shellListed(pkgs []pkgStatus) bool {
	for _, s := range pkgs {
		if contains(s.wanted, f.Config.Shell) {
			return true
		}
	}
	return false
}
