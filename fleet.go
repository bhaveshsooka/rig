package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is read from rig.toml (on the fleet's main branch, shared by every
// machine) and then machine.toml (on a machine's branch), whose entries win.
type Config struct {
	// Shell is the login shell this machine should use, e.g. "zsh". Empty
	// means rig leaves the login shell alone.
	Shell string `toml:"shell"`

	Naming struct {
		// Branch is the machine-branch pattern, e.g. "{context}-{host}-{os}".
		// {host} must match the machine's hostname; {context} must be one of
		// Contexts (when Contexts is set). Other placeholders are free text.
		Branch   string   `toml:"branch"`
		Contexts []string `toml:"contexts"`
	} `toml:"naming"`

	// Dirs are folders this machine should have, e.g. projects = "~/projects".
	// Each becomes RIG_DIR_<NAME> in the generated env file.
	Dirs map[string]string `toml:"dirs"`

	// Files sets how a file under home/ is applied: "link" (the default),
	// "append" (managed block inside your existing file), "print" (show the
	// snippet for you to add by hand) or "seed" (copy it into place once, then
	// leave it to the app). Keys are paths relative to home/.
	Files map[string]string `toml:"files"`

	// Local maps untracked files (secrets, employer details, anything that must
	// never be committed) to where they really live, e.g. a backed-up secrets
	// folder: ".ssh/config.local" = "$RIG_DIR_SECRETS/rig/$RIG_MACHINE/ssh-config.local".
	// rig links them into place. An empty source means rig only checks the
	// file exists.
	Local map[string]string `toml:"local"`

	// Ignore lists name patterns rig add skips when walking a folder, such as
	// "*.bak*" or "*.log". A pattern matches any part of the path. .git folders
	// are always skipped.
	Ignore []string `toml:"ignore"`

	// Services are systemd user units to keep enabled and running, such as
	// "backup.timer". rig apply enables and starts any that aren't.
	Services []string `toml:"services"`

	// Apps ties a package to its config files and setup commands, so
	// rig install <app> can do just that app. See App.
	Apps map[string]App `toml:"apps"`
}

// App describes one app for rig install <app>. Both fields are optional.
type App struct {
	// Files are the app's paths under home/. The default is .config/<app>.
	Files []string `toml:"files"`
	// Setup commands, e.g. installing its plugins. rig install runs them once
	// per machine, and again when they change. They should be safe to rerun.
	Setup []string `toml:"setup"`
}

// Fleet is a loaded fleet repo, checked out on this machine's branch.
type Fleet struct {
	Root   string // the fleet repo
	Branch string // checked-out branch: the machine being set up
	Home   string // where home/ is applied, normally $HOME
	Config Config
}

const (
	configFile  = "rig.toml"
	machineFile = "machine.toml"
	packageFile = "packages.toml"
	homeDir     = "home"
	notesFile   = "MACHINE.md" // not README.md: main has that, and branches must never touch main's files
)

func loadFleet() (*Fleet, error) {
	root, err := findFleetRoot()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	branch, err := git(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, err
	}

	var shared, machine Config
	if _, err := toml.DecodeFile(filepath.Join(root, configFile), &shared); err != nil {
		return nil, fmt.Errorf("reading %s: %w", configFile, err)
	}
	if _, err := toml.DecodeFile(filepath.Join(root, machineFile), &machine); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading %s: %w", machineFile, err)
	}

	f := &Fleet{Root: root, Branch: branch, Home: home, Config: merge(shared, machine)}
	for rel, mode := range f.Config.Files {
		if mode != "link" && mode != "append" && mode != "print" && mode != "seed" {
			return nil, fmt.Errorf("%s: %q has mode %q (want link, append, print or seed)", machineFile, rel, mode)
		}
	}
	return f, nil
}

// findFleetRoot looks in the git repo you're standing in (if it's a fleet),
// then $RIG_FLEET, then ~/.rig. The repo you're in comes first because
// RIG_FLEET is exported in every shell and names the live checkout: checking
// it first made rig commands run in a worktree act on the live checkout.
func findFleetRoot() (string, error) {
	if top, err := git(".", "rev-parse", "--show-toplevel"); err == nil {
		if _, err := os.Stat(filepath.Join(top, configFile)); err == nil {
			return checkFleetRoot(top)
		}
	}
	if dir := os.Getenv("RIG_FLEET"); dir != "" {
		return checkFleetRoot(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return checkFleetRoot(filepath.Join(home, ".rig"))
}

func checkFleetRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(abs, configFile)); err != nil {
		return "", fmt.Errorf("no %s in %s: set RIG_FLEET to your fleet repo, or run rig from inside it", configFile, abs)
	}
	// Resolve links (e.g. ~/.rig -> the real repo) so every route to the
	// fleet produces the same link targets.
	return filepath.EvalSymlinks(abs)
}

// merge returns shared with machine's settings layered on top.
func merge(shared, machine Config) Config {
	out := shared
	if machine.Shell != "" {
		out.Shell = machine.Shell
	}
	if machine.Naming.Branch != "" {
		out.Naming.Branch = machine.Naming.Branch
	}
	if len(machine.Naming.Contexts) > 0 {
		out.Naming.Contexts = machine.Naming.Contexts
	}
	out.Dirs = mergeMaps(shared.Dirs, machine.Dirs)
	out.Files = mergeMaps(shared.Files, machine.Files)
	out.Local = mergeMaps(shared.Local, machine.Local)
	out.Ignore = append(append([]string{}, shared.Ignore...), machine.Ignore...)
	out.Services = append(append([]string{}, shared.Services...), machine.Services...)
	out.Apps = map[string]App{}
	for k, v := range shared.Apps {
		out.Apps[k] = v
	}
	for k, v := range machine.Apps {
		out.Apps[k] = v
	}
	return out
}

func mergeMaps(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// parseBranch matches a branch name against a naming pattern such as
// "{context}-{host}-{os}" and returns the placeholder values. Placeholders
// match lowercase letters and digits only, so the separators stay unambiguous.
func parseBranch(pattern, branch string) (map[string]string, bool) {
	placeholder := regexp.MustCompile(`\{([a-z]+)\}`)
	var re strings.Builder
	re.WriteString("^")
	last := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(pattern, -1) {
		re.WriteString(regexp.QuoteMeta(pattern[last:m[0]]))
		re.WriteString("(?P<" + pattern[m[2]:m[3]] + ">[a-z0-9]+)")
		last = m[1]
	}
	re.WriteString(regexp.QuoteMeta(pattern[last:]) + "$")

	compiled, err := regexp.Compile(re.String())
	if err != nil {
		return nil, false
	}
	match := compiled.FindStringSubmatch(branch)
	if match == nil {
		return nil, false
	}
	values := map[string]string{}
	for i, name := range compiled.SubexpNames() {
		if name != "" {
			values[name] = match[i]
		}
	}
	return values, true
}

// checkBranchName reports whether branch follows the fleet's naming rules.
func (c Config) checkBranchName(branch string) (map[string]string, error) {
	if c.Naming.Branch == "" {
		return map[string]string{}, nil
	}
	values, ok := parseBranch(c.Naming.Branch, branch)
	if !ok {
		return nil, fmt.Errorf("branch %q does not match the naming pattern %q in %s (each {part} is lowercase letters and digits only, no hyphens)", branch, c.Naming.Branch, configFile)
	}
	if ctx, has := values["context"]; has && len(c.Naming.Contexts) > 0 && !contains(c.Naming.Contexts, ctx) {
		return nil, fmt.Errorf("context %q is not one of %s in %s", ctx, strings.Join(c.Naming.Contexts, ", "), configFile)
	}
	return values, nil
}

// checkMachine stops rig from applying one machine's setup to another: the
// branch must be a machine branch, and its {host} must be this hostname.
func (f *Fleet) checkMachine(ignoreHost bool) error {
	if f.Branch == "main" {
		return errors.New("the fleet is on main, which holds no machine; switch to this machine's branch (or create it with rig init)")
	}
	values, err := f.Config.checkBranchName(f.Branch)
	if err != nil {
		return err
	}
	host, has := values["host"]
	if !has || ignoreHost {
		return nil
	}
	actual, err := os.Hostname()
	if err != nil {
		return err
	}
	if !strings.EqualFold(host, actual) {
		return fmt.Errorf("branch %q is for host %q but this machine is %q; switch branch, rename the host, or pass --ignore-host", f.Branch, host, actual)
	}
	return nil
}

// expand resolves a leading ~ and $VARIABLES in a configured path. rig's own
// variables (RIG_MACHINE, RIG_DIR_SECRETS, ...) work even before your shell
// has loaded the env file.
func (f *Fleet) expand(path string) string {
	vars := f.rigVars()
	return expandWith(f.Home, path, func(name string) string {
		if v, ok := vars[name]; ok {
			return v
		}
		return os.Getenv(name)
	})
}

func expandWith(home, path string, lookup func(string) string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	return os.Expand(path, lookup)
}

// rigVars are the variables rig exposes: in the env file, and in paths
// written in rig.toml and machine.toml.
func (f *Fleet) rigVars() map[string]string {
	vars := map[string]string{"RIG_FLEET": f.Root, "RIG_MACHINE": f.Branch}
	for name, dir := range f.Config.Dirs {
		// Dirs may use ~ and ordinary environment variables, not each other.
		vars["RIG_DIR_"+envName(name)] = expandWith(f.Home, dir, os.Getenv)
	}
	return vars
}

// stateDir holds rig's own bookkeeping: what it linked, and backups.
func (f *Fleet) stateDir() string { return stateDirFor(f.Home) }

func stateDirFor(home string) string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "rig")
	}
	return filepath.Join(home, ".local", "state", "rig")
}

// configDir holds files rig generates for your shell to read.
func (f *Fleet) configDir() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "rig")
	}
	return filepath.Join(f.Home, ".config", "rig")
}
