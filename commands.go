package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// --- rig plan / apply ---

func cmdPlan(args []string) error {
	_, flags, err := parseArgs(args, []string{"ignore-host"}, nil)
	if err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if err := f.checkMachine(flags["ignore-host"] == "true"); err != nil {
		fmt.Println("warning:", err)
	}
	actions, err := f.planFiles()
	if err != nil {
		return err
	}
	pkgs, err := f.packageStatus()
	if err != nil {
		return err
	}

	fmt.Printf("Machine %s  (fleet: %s)\n", f.Branch, f.Root)
	printFiles(actions)
	if dirs := f.missingDirs(); len(dirs) > 0 {
		fmt.Println("\nDirs")
		for _, d := range dirs {
			fmt.Println("  + mkdir    ", d)
		}
	}
	if path, _ := f.envFile(); f.envNeedsWrite() {
		fmt.Println("\nEnv\n  ~ write    ", path)
	}
	sh, err := f.checkShell()
	if err != nil {
		return err
	}
	if sh.needsChange() {
		fmt.Printf("\nShell\n  ~ login shell %s -> %s", sh.current, sh.want)
		if sh.path == "" {
			fmt.Printf("  (not installed yet; rig install first)")
		}
		fmt.Println()
	}
	printLocal(f.missingLocal())
	printPackages(pkgs)
	return nil
}

func cmdApply(args []string) error {
	_, flags, err := parseArgs(args, []string{"force", "ignore-host"}, nil)
	if err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if err := f.checkMachine(flags["ignore-host"] == "true"); err != nil {
		return err
	}
	force := flags["force"] == "true"
	actions, err := f.planFiles()
	if err != nil {
		return err
	}

	b := f.newBackup()
	changed, skipped := 0, 0
	for _, a := range actions {
		// Decide before applying: applying changes what canForce sees.
		skip := a.Kind == kindConflict && !(force && f.canForce(a))
		if err := f.applyAction(a, force, b); err != nil {
			return fmt.Errorf("%s: %w", a.Rel, err)
		}
		switch {
		case a.Kind == kindOK:
		case a.Kind == kindManual:
			snippet, _ := os.ReadFile(f.src(a.Rel))
			fmt.Printf("\nAdd this to ~/%s yourself:\n%s\n", a.Rel, strings.TrimRight(string(snippet), "\n"))
			skipped++
		case skip:
			fmt.Printf("  ! skipped  %s: %s\n", a.Rel, a.Detail)
			skipped++
		default:
			fmt.Printf("  %s %-8s %s\n", symbol(a.Kind), a.Kind, a.Rel)
			changed++
		}
	}
	if err := f.recordLinks(); err != nil {
		return err
	}

	for _, dir := range f.missingDirs() {
		if err := os.MkdirAll(dir, 0o755); errors.Is(err, fs.ErrPermission) {
			fmt.Printf("  ! cannot create %s; run: sudo mkdir -p %s && sudo chown $USER: %s\n", dir, dir, dir)
		} else if err != nil {
			return err
		} else {
			fmt.Println("  + mkdir   ", dir)
		}
	}
	if f.envNeedsWrite() {
		path, content := f.envFile()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
		fmt.Println("  ~ write   ", path)
	}
	sh, err := f.checkShell()
	if err != nil {
		return err
	}
	if sh.needsChange() {
		if err := sh.changeShell(); err != nil {
			fmt.Println("  !", err)
			skipped++
		} else {
			changed++
		}
	}
	printLocal(f.missingLocal())

	fmt.Printf("\n%d changed, %d need your attention.", changed, skipped)
	if b.used {
		fmt.Printf(" Replaced files are backed up in %s", b.dir)
	}
	fmt.Println()
	if skipped > 0 && !force {
		fmt.Println("For a conflict: rig add --force <path> keeps your file, rig apply --force takes the fleet's.")
	}
	return nil
}

// --- rig install ---

func cmdInstall(args []string) error {
	_, flags, err := parseArgs(args, []string{"ignore-host"}, nil)
	if err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if err := f.checkMachine(flags["ignore-host"] == "true"); err != nil {
		return err
	}
	pkgs, err := f.packageStatus()
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		fmt.Println("No packages listed in", packageFile)
	}
	for _, s := range pkgs {
		switch {
		case s.bin == "":
			fmt.Printf("%s: skipped, not on this machine\n", s.manager.name)
		case len(s.missing) == 0:
			fmt.Printf("%s: all %d installed\n", s.manager.name, len(s.wanted))
		default:
			fmt.Printf("%s: installing %d missing\n", s.manager.name, len(s.missing))
			if err := s.installMissing(); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- rig status ---

func cmdStatus(args []string) error {
	if _, _, err := parseArgs(args, nil, nil); err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	fmt.Printf("Machine %s  (fleet: %s)\n", f.Branch, f.Root)
	if err := f.checkMachine(false); err != nil {
		fmt.Println("  warning:", err)
	}

	if dirty, _ := git(f.Root, "status", "--porcelain"); dirty != "" {
		fmt.Printf("  %d uncommitted change(s) in the fleet; run rig save \"message\"\n", len(strings.Split(dirty, "\n")))
	}
	if hasUpstream(f.Root) {
		if counts, err := git(f.Root, "rev-list", "--left-right", "--count", "@{u}...HEAD"); err == nil {
			var behind, ahead int
			fmt.Sscan(counts, &behind, &ahead)
			if ahead > 0 {
				fmt.Printf("  %d commit(s) not pushed\n", ahead)
			}
			if behind > 0 {
				fmt.Printf("  %d commit(s) on the remote not pulled; run rig sync\n", behind)
			}
		}
	}
	if f.Branch != "main" {
		if n, err := git(f.Root, "rev-list", "--count", "HEAD.."+mainRef(f.Root)); err == nil && n != "0" {
			fmt.Printf("  %s commit(s) on main not merged in; run rig sync\n", n)
		}
	}

	actions, err := f.planFiles()
	if err != nil {
		return err
	}
	pending := 0
	for _, a := range actions {
		if a.Kind != kindOK {
			pending++
		}
	}
	if pending > 0 {
		fmt.Printf("  %d file(s) not in place; run rig plan\n", pending)
	} else {
		fmt.Printf("  all %d file(s) in place\n", len(actions))
	}
	if missing := f.missingLocal(); len(missing) > 0 {
		fmt.Printf("  %d local file(s) missing; run rig plan\n", len(missing))
	}
	return nil
}

// --- rig add ---

func cmdAdd(args []string) error {
	paths, flags, err := parseArgs(args, []string{"force", "ignore-host"}, nil)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return errors.New("usage: rig add <path>... [--force]")
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if err := f.checkMachine(flags["ignore-host"] == "true"); err != nil {
		return err
	}

	var rels []string
	for _, p := range paths {
		found, err := f.filesToAdd(p)
		if err != nil {
			return err
		}
		rels = append(rels, found...)
	}
	for _, rel := range rels {
		if err := f.addFile(rel, flags["force"] == "true"); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		fmt.Println("  + added   ", rel)
	}
	if err := f.recordLinks(); err != nil {
		return err
	}
	fmt.Println("Now commit them with: rig save \"message\"")
	return nil
}

// filesToAdd turns a path (a file, or a folder to walk) into home-relative
// regular files. Links are skipped: they're either rig's own or not real files.
func (f *Fleet) filesToAdd(path string) ([]string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(f.Home, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("%s is not inside your home folder", path)
	}
	var rels []string
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		r, err := filepath.Rel(f.Home, p)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(r))
		return nil
	})
	if err == nil && len(rels) == 0 {
		err = fmt.Errorf("%s has no regular files to add (already managed?)", path)
	}
	return rels, err
}

// addFile copies a file into the fleet's home/ and puts a link in its place.
func (f *Fleet) addFile(rel string, force bool) error {
	if m := f.mode(rel); m != "link" {
		return fmt.Errorf("set to %q in %s; edit the fleet's copy directly", m, machineFile)
	}
	src, dst := f.src(rel), f.dst(rel)
	if _, err := os.Stat(src); err == nil && !force {
		return errors.New("already in the fleet; --force replaces the fleet's copy with yours")
	}
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		return err
	}
	if err := copyFile(dst, src); err != nil {
		return err
	}
	if useCopies {
		return nil // the file stays where it is; the fleet now has a copy
	}
	return replace(src, dst)
}

// --- rig save / sync ---

func cmdSave(args []string) error {
	pos, flags, err := parseArgs(args, []string{"no-scan"}, nil)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New(`usage: rig save "message" (quote the message)`)
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if _, err := git(f.Root, "add", "-A"); err != nil {
		return err
	}
	if staged, _ := git(f.Root, "diff", "--cached", "--name-only"); staged == "" {
		fmt.Println("Nothing to save.")
		return nil
	}
	if flags["no-scan"] != "true" {
		findings, err := scanStaged(f.Root)
		if err != nil {
			return err
		}
		if len(findings) > 0 {
			fmt.Println("Possible secrets in what you're saving:")
			for _, x := range findings {
				fmt.Println("  !", x)
			}
			return errors.New("not committed; move secrets to a local file, or rerun with --no-scan if these are false alarms")
		}
	}
	if _, err := git(f.Root, "commit", "-m", pos[0]); err != nil {
		return err
	}
	fmt.Println("Committed:", pos[0])
	if !hasRemote(f.Root) {
		fmt.Println("No remote named origin; not pushing.")
		return nil
	}
	if hasUpstream(f.Root) {
		if err := gitLive(f.Root, "pull", "--rebase"); err != nil {
			return err
		}
		return gitLive(f.Root, "push")
	}
	return gitLive(f.Root, "push", "-u", "origin", "HEAD")
}

func cmdSync(args []string) error {
	if _, _, err := parseArgs(args, nil, nil); err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	if hasRemote(f.Root) {
		if err := gitLive(f.Root, "fetch", "origin"); err != nil {
			return err
		}
	}
	if hasUpstream(f.Root) {
		if err := gitLive(f.Root, "pull", "--rebase"); err != nil {
			return err
		}
	}
	if f.Branch != "main" {
		if err := gitLive(f.Root, "merge", "--no-edit", mainRef(f.Root)); err != nil {
			return err
		}
	}
	fmt.Println("Synced. Run rig plan to see what changed for this machine.")
	return nil
}

// --- rig init ---

func cmdInit(args []string) error {
	pos, flags, err := parseArgs(args, nil, []string{"from"})
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: rig init <branch> [--from <branch>]")
	}
	branch, from := pos[0], flags["from"]
	f, err := loadFleet()
	if err != nil {
		return err
	}
	values, err := f.Config.checkBranchName(branch)
	if err != nil {
		return err
	}
	if dirty, _ := git(f.Root, "status", "--porcelain"); dirty != "" {
		return errors.New("the fleet has uncommitted changes; save or discard them first")
	}
	if _, err := git(f.Root, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		return fmt.Errorf("branch %s already exists", branch)
	}

	base := from
	if base == "" {
		base = "main"
	}
	if _, err := git(f.Root, "switch", "-c", branch, base); err != nil {
		return err
	}
	fmt.Printf("Created %s from %s\n", branch, base)

	if from == "" {
		if err := writeScaffold(f.Root, branch); err != nil {
			return err
		}
		if _, err := git(f.Root, "add", "-A"); err != nil {
			return err
		}
		if _, err := git(f.Root, "commit", "-m", "init "+branch); err != nil {
			return err
		}
		fmt.Printf("Added %s, %s and %s\n", machineFile, packageFile, notesFile)
	}

	if host, has := values["host"]; has {
		if actual, _ := os.Hostname(); !strings.EqualFold(host, actual) {
			fmt.Printf("Note: this machine's hostname is %q, not %q. If this branch is for this machine, rename it (Linux: sudo hostnamectl hostname %s).\n", actual, host, host)
		}
	}
	fmt.Println("Next: rig add <files>, list packages in", packageFile+", then rig save \"message\".")
	return nil
}

func writeScaffold(root, branch string) error {
	files := map[string]string{
		machineFile: `# Settings for this machine. Anything here overrides rig.toml.

# Login shell for this machine. rig apply runs chsh if it differs.
# Install the shell through packages.toml.
# shell = "zsh"

# [dirs]
# data = "/mnt/c/0-data"

# How files under home/ are applied. The default is "link".
# [files]
# ".config/hypr/bindings.conf" = "append"   # managed block inside your own file
# ".config/Code/User/settings.json" = "print" # rig shows the snippet; you add it

# Untracked files this machine needs (secrets, employer details). rig checks they exist.
# [local]
# required = [".ssh/config.local", ".gitconfig.local"]
`,
		packageFile: `# Packages for this machine, one list per package manager.
# Known managers: ` + strings.Join(managerNames(), ", ") + `

# pacman = ["git", "neovim"]
# aur = []
`,
		notesFile: "# " + branch + "\n\nWhat this machine is, who uses it, and anything unusual about it.\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// --- output ---

func symbol(kind string) string {
	switch kind {
	case kindLink, kindAppend:
		return "+"
	case kindRelink, kindUpdate:
		return "~"
	case kindConflict:
		return "!"
	case kindManual:
		return "?"
	case kindRemove:
		return "-"
	}
	return " "
}

func printFiles(actions []Action) {
	ok := 0
	var lines []string
	for _, a := range actions {
		if a.Kind == kindOK {
			ok++
			continue
		}
		line := fmt.Sprintf("  %s %-8s %s", symbol(a.Kind), a.Kind, a.Rel)
		if a.Detail != "" {
			line += "  (" + a.Detail + ")"
		}
		lines = append(lines, line)
	}
	fmt.Printf("\nFiles: %d in place, %d to change\n", ok, len(lines))
	for _, l := range lines {
		fmt.Println(l)
	}
}

func printLocal(missing []string) {
	if len(missing) == 0 {
		return
	}
	fmt.Println("\nLocal files (untracked; create them yourself)")
	for _, rel := range missing {
		fmt.Println("  ! missing  ", rel)
	}
}

func printPackages(pkgs []pkgStatus) {
	if len(pkgs) == 0 {
		return
	}
	fmt.Println("\nPackages")
	for _, s := range pkgs {
		switch {
		case s.bin == "":
			fmt.Printf("  - %-8s skipped, not on this machine\n", s.manager.name)
		case len(s.missing) == 0:
			fmt.Printf("    %-8s all %d installed\n", s.manager.name, len(s.wanted))
		default:
			fmt.Printf("  + %-8s %d missing: %s  (run rig install)\n", s.manager.name, len(s.missing), strings.Join(s.missing, " "))
		}
	}
}
