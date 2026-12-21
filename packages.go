package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// A manager is a package manager rig knows how to drive. packages.toml has one
// list per manager name; lists for managers this machine lacks are skipped.
type manager struct {
	name    string   // key in packages.toml
	bins    []string // the first of these found on PATH is used
	list    []string // prints installed package names, one per line
	check   []string // or: exits 0 if one package (appended) is installed
	install []string // install command; "{bin}" is the binary found, packages are appended
	onePer  bool     // install takes one package per call
}

var managers = []manager{
	{name: "pacman", bins: []string{"pacman"}, list: []string{"pacman", "-Qq"},
		install: []string{"sudo", "{bin}", "-S", "--needed"}},
	{name: "aur", bins: []string{"yay", "paru"}, list: []string{"pacman", "-Qq"},
		install: []string{"{bin}", "-S", "--needed"}},
	{name: "apt", bins: []string{"apt-get"}, list: []string{"dpkg-query", "-W", "-f=${Package} ${Status}\n"},
		install: []string{"sudo", "{bin}", "install", "-y"}},
	{name: "flatpak", bins: []string{"flatpak"}, list: []string{"flatpak", "list", "--app", "--columns=application"},
		install: []string{"{bin}", "install", "-y", "flathub"}},
	{name: "winget", bins: []string{"winget"}, check: []string{"winget", "list", "-e", "--id"},
		install: []string{"{bin}", "install", "-e", "--accept-package-agreements", "--accept-source-agreements", "--id"}, onePer: true},
}

// pkgStatus is what plan and install need to know about one manager's list.
type pkgStatus struct {
	manager *manager
	bin     string   // empty when the manager isn't on this machine
	wanted  []string // from packages.toml
	missing []string
}

func (f *Fleet) loadPackages() (map[string][]string, error) {
	lists := map[string][]string{}
	_, err := toml.DecodeFile(filepath.Join(f.Root, packageFile), &lists)
	if errors.Is(err, fs.ErrNotExist) {
		return lists, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading %s: %w", packageFile, err)
	}
	for name := range lists {
		if findManager(name) == nil {
			return nil, fmt.Errorf("%s: unknown package manager %q (known: %s)", packageFile, name, strings.Join(managerNames(), ", "))
		}
	}
	return lists, nil
}

func (f *Fleet) packageStatus() ([]pkgStatus, error) {
	lists, err := f.loadPackages()
	if err != nil {
		return nil, err
	}
	var out []pkgStatus
	for i := range managers {
		m := &managers[i]
		wanted, ok := lists[m.name]
		if !ok || len(wanted) == 0 {
			continue
		}
		s := pkgStatus{manager: m, wanted: wanted, bin: m.findBin()}
		if s.bin != "" {
			if s.missing, err = m.missingFrom(wanted); err != nil {
				return nil, fmt.Errorf("%s: %w", m.name, err)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (m *manager) findBin() string {
	for _, b := range m.bins {
		if _, err := exec.LookPath(b); err == nil {
			return b
		}
	}
	return ""
}

func (m *manager) missingFrom(wanted []string) ([]string, error) {
	var missing []string
	if m.check != nil {
		for _, p := range wanted {
			if exec.Command(m.check[0], append(m.check[1:], p)...).Run() != nil {
				missing = append(missing, p)
			}
		}
		return missing, nil
	}

	out, err := exec.Command(m.list[0], m.list[1:]...).Output()
	if err != nil {
		return nil, fmt.Errorf("listing installed packages: %w", err)
	}
	installed := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// dpkg also lists removed packages; only "install ok installed" counts.
		if m.name == "apt" && !strings.HasSuffix(line, "install ok installed") {
			continue
		}
		installed[fields[0]] = true
	}
	for _, p := range wanted {
		if !installed[p] {
			missing = append(missing, p)
		}
	}
	return missing, nil
}

// installMissing runs the manager's install command with your terminal
// attached, so sudo and the manager's own prompts work as usual.
func (s pkgStatus) installMissing() error {
	var cmdline []string
	for _, part := range s.manager.install {
		cmdline = append(cmdline, strings.ReplaceAll(part, "{bin}", s.bin))
	}
	batches := [][]string{s.missing}
	if s.manager.onePer {
		batches = nil
		for _, p := range s.missing {
			batches = append(batches, []string{p})
		}
	}
	for _, pkgs := range batches {
		args := append(append([]string{}, cmdline...), pkgs...)
		fmt.Println("$", strings.Join(args, " "))
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s install failed: %w", s.manager.name, err)
		}
	}
	return nil
}

func findManager(name string) *manager {
	for i := range managers {
		if managers[i].name == name {
			return &managers[i]
		}
	}
	return nil
}

func managerNames() []string {
	var names []string
	for _, m := range managers {
		names = append(names, m.name)
	}
	sort.Strings(names)
	return names
}
