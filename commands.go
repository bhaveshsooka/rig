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
	local, err := f.planLocal()
	if err != nil {
		return err
	}
	printLocal(local)
	printServices(f.checkServices())
	printPackages(pkgs)
	setups, err := f.pendingSetups(pkgs)
	if err != nil {
		return err
	}
	printSetups(setups)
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

	changed, skipped, b, err := f.applyFiles(actions, force)
	if err != nil {
		return err
	}
	if path, err := f.installGitHook(); err != nil {
		fmt.Println("  ! git hook:", err)
	} else if path != "" {
		fmt.Println("  + hook     ", path, "(warns if this checkout leaves the machine's branch)")
	}

	local, err := f.planLocal()
	if err != nil {
		return err
	}
	for _, a := range local {
		if err := f.applyLocal(a); err != nil {
			return fmt.Errorf("%s: %w", a.Rel, err)
		}
		switch a.Kind {
		case kindLink, kindRelink:
			fmt.Printf("  + local    %s -> %s\n", a.Rel, a.Source)
			changed++
		case kindMissing:
			fmt.Printf("  ! local    %s: %s\n", a.Rel, a.Detail)
			skipped++
		}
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
	todo, note := f.checkServices()
	if note != "" {
		fmt.Println("  ", note)
	}
	c, s := startServices(todo)
	changed, skipped = changed+c, skipped+s
	printSummary(changed, skipped, b, force)
	return nil
}

// applyFiles carries out planned file actions, printing each change.
func (f *Fleet) applyFiles(actions []Action, force bool) (changed, skipped int, b *backup, err error) {
	b = f.newBackup()
	var seeded []string
	for _, a := range actions {
		// Decide before applying: applying changes what canForce sees.
		skip := a.Kind == kindConflict && !(force && f.canForce(a))
		if err := f.applyAction(a, force, b); err != nil {
			return changed, skipped, b, fmt.Errorf("%s: %w", a.Rel, err)
		}
		if f.mode(a.Rel) == "seed" && !skip {
			seeded = append(seeded, a.Rel)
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
		case a.Kind == kindConflict:
			fmt.Printf("  ~ replaced %s (yours is in the backup)\n", a.Rel)
			changed++
		default:
			fmt.Printf("  %s %-8s %s\n", symbol(a.Kind), a.Kind, a.Rel)
			changed++
		}
	}
	if err := f.recordLinks(); err != nil {
		return changed, skipped, b, err
	}
	return changed, skipped, b, f.markSeeded(seeded)
}

func printSummary(changed, skipped int, b *backup, force bool) {
	fmt.Printf("\n%d changed, %d need your attention.", changed, skipped)
	if b.used {
		fmt.Printf(" Replaced files are backed up in %s", b.dir)
	}
	fmt.Println()
	if skipped > 0 && !force {
		fmt.Println("For a conflict: rig diff <path> shows the difference, rig add --force <path> keeps your file,")
		fmt.Println("rig apply --force takes the fleet's.")
	}
}

// --- rig install ---

func cmdInstall(args []string) error {
	apps, flags, err := parseArgs(args, []string{"force", "ignore-host"}, nil)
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
	if len(apps) == 0 {
		return f.installAll(pkgs)
	}
	for _, name := range apps {
		if err := f.installApp(name, pkgs, flags["force"] == "true"); err != nil {
			return err
		}
	}
	return nil
}

// installAll installs every missing package, then runs the setup commands of
// the apps it just installed and of any app whose setup hasn't run on this
// machine yet, or has changed since (see pendingSetups).
func (f *Fleet) installAll(pkgs []pkgStatus) error {
	if len(pkgs) == 0 {
		fmt.Println("No packages listed in", packageFile)
	}
	var installed []string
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
			installed = append(installed, s.missing...)
		}
	}
	if len(installed) > 0 {
		var err error
		if pkgs, err = f.packageStatus(); err != nil {
			return err
		}
	}
	todo, err := f.pendingSetups(pkgs)
	if err != nil {
		return err
	}
	run := map[string]bool{}
	for _, name := range installed {
		run[name] = true
	}
	for _, c := range todo {
		if c.waiting {
			fmt.Printf("%s setup: skipped, its package isn't installed\n", c.app)
			continue
		}
		run[c.app] = true
	}
	var names []string
	for name := range run {
		if len(f.Config.Apps[name].Setup) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Printf("== %s setup\n", name)
		if err := f.runSetup(name); err != nil {
			return err
		}
	}
	return nil
}

// installApp sets up one app: its package if missing, its config files, then
// its setup commands. Nothing else in the fleet is touched.
func (f *Fleet) installApp(name string, pkgs []pkgStatus, force bool) error {
	fmt.Printf("== %s\n", name)
	var pkg *pkgStatus
	for i := range pkgs {
		if contains(pkgs[i].wanted, name) {
			pkg = &pkgs[i]
		}
	}

	all, err := f.planFiles()
	if err != nil {
		return err
	}
	paths := f.appPaths(name)
	var actions []Action
	for _, a := range all {
		if belongsTo(a.Rel, paths) {
			actions = append(actions, a)
		}
	}
	if pkg == nil && len(actions) == 0 {
		return fmt.Errorf("%s is not in %s and has no files under home/%s; add it to [apps] in %s if its files live elsewhere",
			name, packageFile, strings.Join(paths, ", home/"), machineFile)
	}

	switch {
	case pkg == nil:
		fmt.Println("  no package listed; configs only")
	case pkg.bin == "":
		return fmt.Errorf("%s is listed under %s, which isn't on this machine", name, pkg.manager.name)
	case contains(pkg.missing, name):
		one := *pkg
		one.missing = []string{name}
		if err := one.installMissing(); err != nil {
			return err
		}
	default:
		fmt.Println("  package already installed")
	}

	changed, skipped, b, err := f.applyFiles(actions, force)
	if err != nil {
		return err
	}
	if err := f.runSetup(name); err != nil {
		return err
	}
	printSummary(changed, skipped, b, force)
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
	local, err := f.planLocal()
	if err != nil {
		return err
	}
	if n := localMissing(local); n > 0 {
		fmt.Printf("  %d local file(s) need attention; run rig plan\n", n)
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
	var seeded []string
	for _, rel := range rels {
		if err := f.addFile(rel, flags["force"] == "true"); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if f.mode(rel) == "seed" {
			seeded = append(seeded, rel)
			fmt.Println("  + added   ", rel, "(seed: copied, your file stays as it is)")
		} else {
			fmt.Println("  + added   ", rel)
		}
	}
	if err := f.recordLinks(); err != nil {
		return err
	}
	if err := f.markSeeded(seeded); err != nil {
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
		r, err := filepath.Rel(f.Home, p)
		if err != nil {
			return err
		}
		// Inside a folder, skip .git and anything matching the ignore list. A
		// file you name directly is always added.
		if p != abs && ignored(r, f.Config.Ignore) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if _, isLocal := f.Config.Local[filepath.ToSlash(r)]; isLocal && p != abs {
			fmt.Println("  - skipped  ", filepath.ToSlash(r), "(listed under [local])")
			return nil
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
// A seed-mode file is only copied: the app keeps its own.
func (f *Fleet) addFile(rel string, force bool) error {
	if src, isLocal := f.Config.Local[rel]; isLocal {
		return fmt.Errorf("listed under [local], so it must not be committed; keep it at %s", f.expand(src))
	}
	if m := f.mode(rel); m != "link" && m != "seed" {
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
	if useCopies || f.mode(rel) == "seed" {
		return nil // the file stays where it is; the fleet now has a copy
	}
	return replace(src, dst)
}

// --- rig diff ---

// cmdDiff shows, git-style, how files on this machine differ from the fleet's
// copies: every conflict, or just the paths given (for a seed file, how the
// app's copy has moved on from the seed).
func cmdDiff(args []string) error {
	paths, _, err := parseArgs(args, nil, nil)
	if err != nil {
		return err
	}
	f, err := loadFleet()
	if err != nil {
		return err
	}
	var rels []string
	if len(paths) == 0 {
		actions, err := f.planFiles()
		if err != nil {
			return err
		}
		for _, a := range actions {
			if a.Kind == kindConflict {
				rels = append(rels, a.Rel)
			}
		}
	}
	for _, p := range paths {
		rel, err := f.homeRel(p)
		if err != nil {
			return err
		}
		if _, err := os.Stat(f.src(rel)); err != nil {
			return fmt.Errorf("%s is not in the fleet", p)
		}
		rels = append(rels, rel)
	}

	shown := 0
	for _, rel := range rels {
		dst := f.dst(rel)
		info, err := os.Lstat(dst)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fmt.Printf("== %s: not on this machine yet\n", rel)
			continue
		case err != nil:
			return err
		case info.Mode()&fs.ModeSymlink != 0:
			if f.pointsTo(dst, f.src(rel)) {
				continue // the fleet's own file
			}
			target, _ := os.Readlink(dst)
			fmt.Printf("== %s: is a link to %s\n", rel, target)
			continue
		case info.IsDir():
			fmt.Printf("== %s: is a directory\n", rel)
			continue
		}
		if same, err := sameContent(f.src(rel), dst); err != nil {
			return err
		} else if same {
			continue
		}
		fmt.Printf("== %s  (- this machine, + the fleet)\n", rel)
		if err := gitDiff(rel, dst, f.src(rel)); err != nil {
			return err
		}
		shown++
	}
	if shown == 0 && len(paths) == 0 {
		fmt.Println("No conflicts: every file matches the fleet, or is a seed file the app now owns.")
	} else if shown == 0 {
		fmt.Println("No differences.")
	}
	return nil
}

// gitDiff prints a git-style diff of two files, labelled machine/<rel> and
// fleet/<rel> rather than their full paths: git runs on copies in a temp dir.
func gitDiff(rel, machine, fleet string) error {
	tmp, err := os.MkdirTemp("", "rig-diff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	a, b := filepath.Join("machine", filepath.FromSlash(rel)), filepath.Join("fleet", filepath.FromSlash(rel))
	for from, to := range map[string]string{machine: a, fleet: b} {
		if err := os.MkdirAll(filepath.Join(tmp, filepath.Dir(to)), 0o755); err != nil {
			return err
		}
		if err := copyFile(from, filepath.Join(tmp, to)); err != nil {
			return err
		}
	}
	cmd := exec.Command("git", "--no-pager", "diff", "--no-index", "--no-prefix", "--color=auto", "--", a, b)
	cmd.Dir, cmd.Stdout, cmd.Stderr = tmp, os.Stdout, os.Stderr
	// git diff --no-index exits 1 when the files differ.
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return fmt.Errorf("git diff: %w", err)
		}
	}
	return nil
}

// homeRel turns a path under the home folder (absolute, relative or ~/...)
// into the home-relative form the fleet uses.
func (f *Fleet) homeRel(p string) (string, error) {
	if strings.HasPrefix(p, "~/") {
		p = filepath.Join(f.Home, p[2:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(f.Home, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s is not inside your home folder", p)
	}
	return filepath.ToSlash(rel), nil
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
	staged, _ := git(f.Root, "diff", "--cached", "--name-only")
	if staged == "" && !hasUnpushed(f.Root) {
		fmt.Println("Nothing to save.")
		return nil
	}
	notPushed := "not pushed"
	if staged == "" {
		fmt.Println("Nothing new to commit; pushing earlier commits.")
	} else {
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
		notPushed = "committed here, but not pushed"
	}
	if !hasRemote(f.Root) {
		fmt.Println("No remote named origin; not pushing.")
		return nil
	}
	if hasUpstream(f.Root) {
		if err := gitLive(f.Root, "fetch", "origin"); err != nil {
			return err
		}
		if err := fastForward(f.Root); err != nil {
			return fmt.Errorf("%s: %w", notPushed, err)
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
		if err := fastForward(f.Root); err != nil {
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
	if _, err := git(f.Root, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		return fmt.Errorf("branch %s already exists", branch)
	}
	base := from
	if base == "" {
		base = "main"
	}
	if f.isLiveCheckout() {
		return f.initInWorktree(branch, base, from == "")
	}

	// Not set up by rig yet, so this checkout becomes the new branch: you're
	// creating the branch for this machine.
	if dirty, _ := git(f.Root, "status", "--porcelain"); dirty != "" {
		return errors.New("the fleet has uncommitted changes; save or discard them first")
	}
	if _, err := git(f.Root, "switch", "--no-track", "-c", branch, base); err != nil {
		return err
	}
	fmt.Printf("Created %s from %s\n", branch, base)
	if from == "" {
		if err := commitScaffold(f.Root, branch); err != nil {
			return err
		}
	}

	if host, has := values["host"]; has {
		if actual, _ := os.Hostname(); !strings.EqualFold(host, actual) {
			fmt.Printf("Note: this machine's hostname is %q, not %q. If this branch is for this machine, rename it (Linux: sudo hostnamectl hostname %s).\n", actual, host, host)
		}
	}
	fmt.Println("Next: rig add <files>, list packages in", packageFile+", then rig save \"message\".")
	return nil
}

// isLiveCheckout reports whether rig has applied this machine's configs from
// this fleet folder, so that its files are behind live links.
func (f *Fleet) isLiveCheckout() bool {
	st, err := f.loadState()
	return err == nil && st.Fleet != "" && sameDir(st.Fleet, f.Root)
}

// initInWorktree creates a branch for another machine without touching the
// live checkout: switching it would swap this machine's configs for the new
// branch's. The branch gets its own worktree next to the live checkout.
func (f *Fleet) initInWorktree(branch, base string, scaffold bool) error {
	path := f.Root + "--" + branch
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists; remove it or pick another branch name", path)
	}
	if _, err := git(f.Root, "worktree", "add", "--no-track", "-b", branch, path, base); err != nil {
		return err
	}
	fmt.Printf("Created %s from %s in a worktree, so this machine's live checkout stays as it is:\n  %s\n", branch, base, path)
	if scaffold {
		if err := commitScaffold(path, branch); err != nil {
			return err
		}
	}
	fmt.Printf(`
Edit the new machine's files there, and save from inside the worktree with
rig save "message" (it pushes the new branch). When you're done:
  git -C %s worktree remove %s
On the new machine: clone the fleet, git switch %s, rig plan, rig install, rig apply.
`, f.Root, path, branch)
	return nil
}

func commitScaffold(root, branch string) error {
	if err := writeScaffold(root, branch); err != nil {
		return err
	}
	if _, err := git(root, "add", "-A"); err != nil {
		return err
	}
	if _, err := git(root, "commit", "-m", "init "+branch); err != nil {
		return err
	}
	fmt.Printf("Added %s, %s and %s\n", machineFile, packageFile, notesFile)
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
# ".bashrc" = "append"                          # managed block inside your own file
# ".config/Code/User/settings.json" = "print"   # rig shows the snippet; you add it
# ".config/app/state.json" = "seed"             # copied in once, then the app's

# systemd user units to keep enabled and running. rig apply enables and starts
# them; track the unit file under home/.config/systemd/user/.
# services = ["backup.timer"]

# Untracked files (secrets, employer details), linked from where they're backed up.
# An empty source means rig only checks the file exists.
# [local]
# ".ssh/config.local" = "$RIG_DIR_SECRETS/rig/$RIG_MACHINE/ssh-config.local"

# Apps for rig install <app>. Only needed when the config isn't at .config/<app>,
# or the app needs setup commands (plugins and so on). rig install runs each
# app's setup once per machine, and again if the commands change.
# [apps.neovim]
# files = [".config/nvim"]
# [apps.herdr]
# setup = ["herdr plugin install owner/plugin"]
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
	case kindLink, kindAppend, kindSeed:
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
	for _, a := range actions {
		if a.Kind == kindConflict {
			fmt.Println("  rig diff shows how the conflicting files differ.")
			break
		}
	}
}

func printLocal(actions []localAction) {
	var lines []string
	for _, a := range actions {
		switch a.Kind {
		case kindLink, kindRelink:
			lines = append(lines, fmt.Sprintf("  + link     %s  (from %s)", a.Rel, a.Source))
		case kindMissing:
			lines = append(lines, fmt.Sprintf("  ! missing  %s  (%s)", a.Rel, a.Detail))
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Println("\nLocal files (untracked)")
	for _, l := range lines {
		fmt.Println(l)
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
