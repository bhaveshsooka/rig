package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestParseBranch(t *testing.T) {
	values, ok := parseBranch("{context}-{host}-{os}", "home-desktop-arch")
	if !ok || values["context"] != "home" || values["host"] != "desktop" || values["os"] != "arch" {
		t.Fatalf("got %v %v", values, ok)
	}
	for _, bad := range []string{"main", "home-desktop", "home-my-desktop-arch", "HOME-x-y"} {
		if _, ok := parseBranch("{context}-{host}-{os}", bad); ok {
			t.Errorf("%q should not match", bad)
		}
	}
	if _, ok := parseBranch("host/{host}", "host/pi1"); !ok {
		t.Error("literal parts with regexp characters should match")
	}
}

func TestCheckBranchName(t *testing.T) {
	var c Config
	c.Naming.Branch = "{context}-{host}-{os}"
	c.Naming.Contexts = []string{"home", "work"}
	if _, err := c.checkBranchName("work-laptop-arch"); err != nil {
		t.Error(err)
	}
	if _, err := c.checkBranchName("famy-laptop-windows"); err == nil {
		t.Error("unknown context should be rejected")
	}
}

func TestBlocks(t *testing.T) {
	text := "mine = 1\n"
	once := withBlock("a.conf", text, "rig = 1\n")
	want := "mine = 1\n\n# >>> rig: managed block, edit it in the fleet repo >>>\nrig = 1\n# <<< rig <<<\n"
	if once != want {
		t.Fatalf("append:\n%q\nwant\n%q", once, want)
	}
	if again := withBlock("a.conf", once, "rig = 1\n"); again != once {
		t.Fatal("re-applying the same block must not change the file")
	}
	updated := withBlock("a.conf", once+"after = 1\n", "rig = 2\n")
	if !strings.Contains(updated, "rig = 2") || strings.Contains(updated, "rig = 1") || !strings.HasSuffix(updated, "after = 1\n") {
		t.Fatalf("update kept the wrong parts:\n%s", updated)
	}
	if !strings.HasPrefix(renderBlock("init.lua", "x"), "-- >>>") {
		t.Error("lua files should use -- comments")
	}
}

func TestSecretPatterns(t *testing.T) {
	hit := func(line string) bool { return secretIn(line) != "" }
	for _, s := range []string{`PASSPHRASE="Hunter2Hunter2!"`, `BORG_PASSPHRASE=Hunter2Hunter2`, `"api_key": "abcd1234efgh"`, "token: abcdefgh12345", "-----BEGIN OPENSSH PRIVATE KEY-----", "ghp_" + strings.Repeat("a", 36)} {
		if !hit(s) {
			t.Errorf("should flag %q", s)
		}
	}
	for _, s := range []string{`export GITHUB_TOKEN="$TOKEN"`, "alias tokens='ls'", "password = $BORG_PASS", `API_TOKEN="$X"`, `{ token = "state_text", rules = [] }`, `TOKEN = "active_branch"`} {
		if hit(s) {
			t.Errorf("should not flag %q", s)
		}
	}
}

// testFleet makes a fleet and a home folder in a temp dir. No git needed:
// planning and applying only look at files.
func testFleet(t *testing.T, files map[string]string) *Fleet {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	f := &Fleet{Root: filepath.Join(dir, "fleet"), Home: filepath.Join(dir, "home"), Branch: "home-test-linux"}
	for rel, content := range files {
		write(t, f.src(rel), content)
	}
	if err := os.MkdirAll(f.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func plan(t *testing.T, f *Fleet) map[string]Action {
	t.Helper()
	actions, err := f.planFiles()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Action{}
	for _, a := range actions {
		out[a.Rel] = a
	}
	return out
}

func applyAll(t *testing.T, f *Fleet, force bool) {
	t.Helper()
	actions, err := f.planFiles()
	if err != nil {
		t.Fatal(err)
	}
	b := f.newBackup()
	for _, a := range actions {
		if err := f.applyAction(a, force, b); err != nil {
			t.Fatalf("%s: %v", a.Rel, err)
		}
	}
	if err := f.recordLinks(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanAndApply(t *testing.T) {
	f := testFleet(t, map[string]string{
		".zshrc":              "fleet zshrc\n",
		".config/git/config":  "same\n",
		".config/foo/foo.ini": "fleet foo\n",
		".config/hypr/b.conf": "bind = SUPER, X\n",
		".config/code.json":   `"a": 1`,
	})
	f.Config.Files.Append = []string{".config/hypr/b.conf"}
	f.Config.Files.Print = []string{".config/code.json"}
	write(t, f.dst(".config/git/config"), "same\n")
	write(t, f.dst(".config/foo/foo.ini"), "my own foo\n")
	write(t, f.dst(".config/hypr/b.conf"), "# omarchy's stuff\n")

	p := plan(t, f)
	for rel, kind := range map[string]string{
		".zshrc":              kindLink,
		".config/git/config":  kindRelink,
		".config/foo/foo.ini": kindConflict,
		".config/hypr/b.conf": kindAppend,
		".config/code.json":   kindManual,
	} {
		if p[rel].Kind != kind {
			t.Errorf("%s: planned %s, want %s", rel, p[rel].Kind, kind)
		}
	}

	applyAll(t, f, false)
	p = plan(t, f)
	for _, rel := range []string{".zshrc", ".config/git/config", ".config/hypr/b.conf"} {
		if p[rel].Kind != kindOK {
			t.Errorf("%s: after apply planned %s, want ok", rel, p[rel].Kind)
		}
	}
	if p[".config/foo/foo.ini"].Kind != kindConflict {
		t.Error("a conflict must be left alone without --force")
	}
	if data, _ := os.ReadFile(f.dst(".config/hypr/b.conf")); !strings.HasPrefix(string(data), "# omarchy's stuff\n") {
		t.Errorf("append must keep the existing content, got:\n%s", data)
	}

	applyAll(t, f, true)
	if p := plan(t, f); p[".config/foo/foo.ini"].Kind != kindOK {
		t.Error("--force should replace the conflict with the link")
	}
	backups, _ := filepath.Glob(filepath.Join(f.stateDir(), "backups", "*", ".config", "foo", "foo.ini"))
	if len(backups) == 0 {
		t.Error("the replaced file should be backed up")
	}

	// A file leaving the fleet gets its link removed on the next apply.
	os.Remove(f.src(".zshrc"))
	if p := plan(t, f); p[".zshrc"].Kind != kindRemove {
		t.Fatalf("planned %q, want remove", p[".zshrc"].Kind)
	}
	applyAll(t, f, false)
	if _, err := os.Lstat(f.dst(".zshrc")); !os.IsNotExist(err) {
		t.Error("stale link should be gone")
	}
}

func TestAddFile(t *testing.T) {
	f := testFleet(t, nil)
	write(t, f.dst(".config/nvim/init.lua"), "vim.o.number = true\n")
	rels, err := f.filesToAdd(filepath.Join(f.Home, ".config/nvim"))
	if err != nil || len(rels) != 1 || rels[0] != ".config/nvim/init.lua" {
		t.Fatalf("got %v %v", rels, err)
	}
	if err := f.addFile(rels[0], false); err != nil {
		t.Fatal(err)
	}
	if !f.pointsTo(f.dst(rels[0]), f.src(rels[0])) {
		t.Error("the original should now be a link into the fleet")
	}
	if err := f.addFile(rels[0], false); err == nil {
		t.Error("adding again without --force should fail")
	}
	if _, err := f.filesToAdd("/etc/hosts"); err == nil {
		t.Error("files outside home must be refused")
	}
}

func TestShellCheck(t *testing.T) {
	cases := []struct {
		s    shellCheck
		want bool
	}{
		{shellCheck{want: "", current: "/bin/bash"}, false},
		{shellCheck{want: "zsh", current: "/usr/bin/zsh"}, false},
		{shellCheck{want: "zsh", current: "/bin/bash"}, true},
	}
	for _, c := range cases {
		if got := c.s.needsChange(); got != c.want {
			t.Errorf("%+v: needsChange = %v, want %v", c.s, got, c.want)
		}
	}
	if err := (shellCheck{want: "zsh"}).changeShell(); err == nil {
		t.Error("changing to a shell that isn't installed should fail before running chsh")
	}
}

func TestIgnored(t *testing.T) {
	patterns := []string{"*.bak*", "*backups*", "*.log", "session*"}
	for rel, want := range map[string]bool{
		".config/herdr/config.toml":               false,
		".config/herdr/config.toml.bak.20261123":  true,
		".config/fastfetch/fastfetch_backups/x":   true,
		".config/herdr/herdr-server.log":          true,
		".config/herdr/session-snapshots/s1.json": true,
		".config/logiops/.git/HEAD":               true,
		".config/nvim/lua/plugins/example.lua":    false,
	} {
		if got := ignored(rel, patterns); got != want {
			t.Errorf("ignored(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestBelongsTo(t *testing.T) {
	paths := []string{".config/herdr", ".zshrc"}
	for rel, want := range map[string]bool{
		".config/herdr/config.toml": true,
		".config/herdr":             true,
		".config/herdr-other/x":     false,
		".zshrc":                    true,
		".zshrc.local":              false,
	} {
		if got := belongsTo(rel, paths); got != want {
			t.Errorf("belongsTo(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestLocalFiles(t *testing.T) {
	f := testFleet(t, nil)
	secrets := filepath.Join(filepath.Dir(f.Home), "secrets")
	f.Config.Dirs = map[string]string{"secrets": secrets}
	f.Config.Local = map[string]string{
		".ssh/config.local":   "$RIG_DIR_SECRETS/rig/$RIG_MACHINE/ssh-config.local",
		".gitconfig.local":    "",
		".config/x/token":     "$RIG_DIR_SECRETS/token",
		".config/y/only-here": "$RIG_DIR_SECRETS/only-here",
	}
	write(t, filepath.Join(secrets, "rig", f.Branch, "ssh-config.local"), "Host work\n")
	write(t, f.dst(".config/y/only-here"), "x")

	kinds := func() map[string]string {
		actions, err := f.planLocal()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, a := range actions {
			out[a.Rel] = a.Kind
			if err := f.applyLocal(a); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	got := kinds()
	for rel, want := range map[string]string{
		".ssh/config.local":   kindLink,    // source exists, so it gets linked
		".gitconfig.local":    kindMissing, // check-only and absent
		".config/x/token":     kindMissing, // nowhere at all
		".config/y/only-here": kindMissing, // exists, but not backed up yet
	} {
		if got[rel] != want {
			t.Errorf("%s: %s, want %s", rel, got[rel], want)
		}
	}
	if got := kinds(); got[".ssh/config.local"] != kindOK {
		t.Errorf("after applying, the link should be ok, got %s", got[".ssh/config.local"])
	}
	if err := f.addFile(".ssh/config.local", false); err == nil {
		t.Error("rig add must refuse files listed under [local]")
	}
}

func TestRiskyGit(t *testing.T) {
	live := t.TempDir()
	home := t.TempDir()
	other := t.TempDir()
	for _, c := range []struct {
		cwd, command string
		risky        bool
	}{
		{live, "git switch main", true},
		{live, "git checkout main", true},
		{live, "git checkout -- home/.zshrc", false},
		{live, "git status && git stash", true},
		{live, "git stash list", false},
		{live, "git reset --hard HEAD", true},
		{live, "git reset HEAD~1", false},
		{live, "git clean -fd", true},
		{live, "git clean -n", false},
		{live, "git rebase -i HEAD~3", true},
		{live, "git worktree add ../fleet-main main", false},
		{live, "git commit -m 'switch stuff'", false},
		{live, "GIT_PAGER=cat git -c color.ui=never switch main", true},
		{live + "/home/.config", "git switch main", true},
		{live, "git -C " + other + " switch main", false},
		{live, "cd " + other + " && git switch main", false},
		{other, "git -C " + live + " stash", true},
		{other, "cd " + live + "; git rebase main", true},
		{other, "git switch main", false},
		{live, "rig sync && git push", false},
		{live, "git pull --rebase", true},
		{live, "git pull -r origin main", true},
		{live, "git pull --ff-only", false},
	} {
		got := riskyGit(c.command, c.cwd, live, home) != ""
		if got != c.risky {
			t.Errorf("riskyGit(%q in %s) = %v, want %v", c.command, c.cwd, got, c.risky)
		}
	}
}

func TestHookClaude(t *testing.T) {
	live := t.TempDir()
	st := state{Fleet: live, Branch: "home-desktop-arch"}
	event := func(tool, cmd string) *strings.Reader {
		return strings.NewReader(fmt.Sprintf(`{"tool_name":%q,"cwd":%q,"tool_input":{"command":%q}}`, tool, live, cmd))
	}
	if reason := hookClaude(event("Bash", "git switch main"), st, t.TempDir()); !strings.Contains(reason, "worktree") {
		t.Errorf("switching the live checkout should be blocked with advice, got %q", reason)
	}
	if reason := hookClaude(event("Bash", "git status"), st, t.TempDir()); reason != "" {
		t.Errorf("harmless command blocked: %q", reason)
	}
	if reason := hookClaude(event("Edit", "git switch main"), st, t.TempDir()); reason != "" {
		t.Error("only Bash commands are checked")
	}
	if reason := hookClaude(strings.NewReader("not json"), st, t.TempDir()); reason != "" {
		t.Error("unparseable input must be allowed")
	}
}

func gitIdentity(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
}

func TestInstallGitHook(t *testing.T) {
	gitIdentity(t)
	f := &Fleet{Root: t.TempDir()}
	if _, err := git(f.Root, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	path, err := f.installGitHook()
	if err != nil || path == "" {
		t.Fatalf("first install: %q %v", path, err)
	}
	if path, err := f.installGitHook(); err != nil || path != "" {
		t.Errorf("reinstalling an unchanged hook should do nothing, got %q %v", path, err)
	}
	write(t, path, "#!/bin/sh\necho mine\n")
	if _, err := f.installGitHook(); err == nil {
		t.Error("someone else's hook must not be overwritten")
	}
}

func TestNewFleet(t *testing.T) {
	gitIdentity(t)
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := cmdNew([]string{dir}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"rig.toml", "README.md", "AGENTS.md", "CLAUDE.md", ".claude/settings.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("missing %s", name)
		}
	}
	if log, err := git(dir, "log", "--oneline"); err != nil || !strings.Contains(log, "Start fleet") {
		t.Errorf("expected a first commit, got %q %v", log, err)
	}
	if err := cmdNew([]string{dir}); err == nil {
		t.Error("rig new must refuse a folder that isn't empty")
	}
	var c Config
	if _, err := toml.DecodeFile(filepath.Join(dir, "rig.toml"), &c); err != nil || c.Naming.Branch == "" {
		t.Errorf("template rig.toml should parse: %v", err)
	}
}

func TestFastForward(t *testing.T) {
	gitIdentity(t)
	base := t.TempDir()
	remote, here, there := filepath.Join(base, "remote.git"), filepath.Join(base, "here"), filepath.Join(base, "there")
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(dir, file string) {
		t.Helper()
		write(t, filepath.Join(dir, file), file)
		run(dir, "add", "-A")
		run(dir, "commit", "-qm", file)
	}
	run(base, "init", "-q", "--bare", "-b", "main", remote)
	run(base, "clone", "-q", remote, here)
	commit(here, "first")
	run(here, "push", "-q", "-u", "origin", "main")
	run(base, "clone", "-q", remote, there)

	if err := fastForward(here); err != nil {
		t.Errorf("nothing new upstream: %v", err)
	}

	commit(there, "from-there")
	run(there, "push", "-q")
	run(here, "fetch", "-q")
	if err := fastForward(here); err != nil {
		t.Fatalf("behind only should fast-forward: %v", err)
	}
	if _, err := os.Stat(filepath.Join(here, "from-there")); err != nil {
		t.Error("fast-forward didn't bring in the new file")
	}

	commit(there, "second-there")
	run(there, "push", "-q")
	commit(here, "local")
	run(here, "fetch", "-q")
	before, _ := git(here, "rev-parse", "HEAD")
	err := fastForward(here)
	if err == nil || !strings.Contains(err.Error(), "worktree add --detach") {
		t.Fatalf("diverged branches must stop with worktree steps, got %v", err)
	}
	if after, _ := git(here, "rev-parse", "HEAD"); after != before {
		t.Error("a refused fast-forward must leave the checkout untouched")
	}
}

func TestServices(t *testing.T) {
	states := map[string][2]string{ // unit -> is-enabled, is-active
		"ok.service":      {"enabled", "active"},
		"stopped.service": {"enabled", "inactive"},
		"off.timer":       {"disabled", "inactive"},
		"static.service":  {"static", "active"},
		"missing.service": {"not-found", "inactive"},
		"broken.service":  {"disabled", "inactive"},
	}
	var calls []string
	saved := systemctl
	defer func() { systemctl = saved }()
	systemctl = func(args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "--version", "daemon-reload":
			return "", nil
		case "is-enabled":
			return states[args[1]][0], nil
		case "is-active":
			return states[args[1]][1], nil
		case "enable":
			if args[2] == "broken.service" {
				return "Failed to enable unit: bad unit file", fmt.Errorf("exit status 1")
			}
			return "", nil
		}
		return "", fmt.Errorf("unexpected call %v", args)
	}

	f := testFleet(t, map[string]string{
		".config/systemd/user/off.timer":     "[Timer]\n",
		".config/systemd/user/sync@.service": "[Service]\n",
	})
	states["sync@docs.service"] = [2]string{"not-found", "inactive"} // tracked template, not linked yet
	f.Config.Services = []string{"ok.service", "stopped.service", "off.timer", "static.service", "missing.service", "broken.service", "sync@docs.service"}
	todo, note := f.checkServices()
	var units []string
	for _, s := range todo {
		units = append(units, s.unit)
	}
	if note != "" || strings.Join(units, " ") != "stopped.service off.timer missing.service broken.service sync@docs.service" {
		t.Fatalf("todo = %v, note %q", units, note)
	}
	for _, s := range todo {
		if s.found != (s.unit != "missing.service") {
			t.Errorf("%s: found = %v", s.unit, s.found)
		}
	}

	calls = nil
	changed, skipped := f.startServices(todo)
	if changed != 3 || skipped != 2 { // missing.service: no unit file; broken.service: enable fails
		t.Errorf("changed %d, skipped %d; want 3 and 2", changed, skipped)
	}
	if calls[0] != "daemon-reload" || calls[1] != "enable --now stopped.service" {
		t.Errorf("calls = %v", calls)
	}
	for _, c := range calls {
		if c == "enable --now missing.service" {
			t.Error("a unit with no file anywhere must not be handed to systemctl enable")
		}
	}

	systemctl = func(args ...string) (string, error) { return "", fmt.Errorf("systemctl not found") }
	if todo, note := f.checkServices(); len(todo) != 0 || !strings.Contains(note, "not found") {
		t.Errorf("without systemd: todo %v, note %q", todo, note)
	}
}

func TestSetupRunsOnce(t *testing.T) {
	f := testFleet(t, map[string]string{".bashrc": "x"})
	log := filepath.Join(t.TempDir(), "ran")
	f.Config.Apps = map[string]App{
		"tool":    {Setup: []string{"echo tool >> " + log}},
		"gui":     {Setup: []string{"echo gui >> " + log}},
		"configs": {Files: []string{".bashrc"}},
	}
	ran := func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
	pending := func(pkgs []pkgStatus) string {
		todo, err := f.pendingSetups(pkgs)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range todo {
			out = append(out, fmt.Sprintf("%s changed=%v waiting=%v", c.app, c.changed, c.waiting))
		}
		return strings.Join(out, "; ")
	}

	if got, want := pending(nil), "gui changed=false waiting=false; tool changed=false waiting=false"; got != want {
		t.Fatalf("pending on a new machine = %q, want %q", got, want)
	}
	notYet := []pkgStatus{{manager: &managers[0], bin: "x", wanted: []string{"gui"}, missing: []string{"gui"}}}
	if got := pending(notYet); !strings.Contains(got, "gui changed=false waiting=true") {
		t.Fatalf("an app whose package is missing should wait: %q", got)
	}

	if err := f.installAll(nil); err != nil {
		t.Fatal(err)
	}
	if err := f.installAll(nil); err != nil {
		t.Fatal(err)
	}
	if got := ran(); got != "gui\ntool\n" {
		t.Fatalf("two rig installs ran %q, want each setup once", got)
	}

	// rig apply rewrites the state; the setup record must survive it.
	if err := f.recordLinks(); err != nil {
		t.Fatal(err)
	}
	if got := pending(nil); got != "" {
		t.Fatalf("pending after apply = %q, want none", got)
	}

	f.Config.Apps["tool"] = App{Setup: []string{"echo tool2 >> " + log}}
	if got := pending(nil); got != "tool changed=true waiting=false" {
		t.Fatalf("pending after a command changed = %q", got)
	}
	if err := f.installAll(nil); err != nil {
		t.Fatal(err)
	}
	if got := ran(); got != "gui\ntool\ntool2\n" {
		t.Fatalf("changed setup ran %q", got)
	}

	f.Config.Apps["broken"] = App{Setup: []string{"false"}}
	if err := f.installAll(nil); err == nil {
		t.Fatal("a failing setup should fail rig install")
	}
	if got := pending(nil); got != "broken changed=false waiting=false" {
		t.Fatalf("a failed setup should stay pending: %q", got)
	}
}

func TestInitInLiveCheckout(t *testing.T) {
	gitIdentity(t)
	dir := t.TempDir()
	fleet := filepath.Join(dir, "fleet")
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("RIG_FLEET", "")
	if err := cmdNew([]string{fleet}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(fleet)
	branchOf := func(path string) string {
		b, _ := git(path, "branch", "--show-current")
		return b
	}

	// Nothing applied yet: the branch is for this machine, so the checkout becomes it.
	if err := cmdInit([]string{"home-desk-arch"}); err != nil {
		t.Fatal(err)
	}
	if b := branchOf(fleet); b != "home-desk-arch" {
		t.Fatalf("first init should switch to the new branch, on %q", b)
	}

	// rig apply has run from here: it's the live checkout.
	write(t, filepath.Join(dir, "state", "rig", "state.json"), fmt.Sprintf(`{"links":[],"fleet":%q,"branch":"home-desk-arch"}`, fleet))

	if err := cmdInit([]string{"home-laptop-arch"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdInit([]string{"work-laptop-arch", "--from", "home-desk-arch"}); err != nil {
		t.Fatal(err)
	}
	if b := branchOf(fleet); b != "home-desk-arch" {
		t.Errorf("the live checkout must stay on its branch, on %q", b)
	}
	for branch, scaffolded := range map[string]bool{"home-laptop-arch": true, "work-laptop-arch": false} {
		wt := fleet + "--" + branch
		if b := branchOf(wt); b != branch {
			t.Errorf("worktree %s is on %q, want %s", wt, b, branch)
		}
		subject, _ := git(wt, "log", "-1", "--format=%s")
		if got := subject == "init "+branch; got != scaffolded {
			t.Errorf("%s: last commit %q, scaffold commit expected: %v", branch, subject, scaffolded)
		}
		if up, err := git(wt, "rev-parse", "--abbrev-ref", branch+"@{u}"); err == nil {
			t.Errorf("%s must not track another branch, tracks %s", branch, up)
		}
	}
	if err := cmdInit([]string{"home-laptop-arch"}); err == nil {
		t.Error("an existing branch must be refused")
	}
}

func TestFindFleetRoot(t *testing.T) {
	gitIdentity(t)
	live, worktree, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{live, worktree} {
		if _, err := git(dir, "init", "-q"); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, configFile), "")
	}
	t.Setenv("RIG_FLEET", live)

	t.Chdir(filepath.Join(worktree))
	if got, err := findFleetRoot(); err != nil || !sameDir(got, worktree) {
		t.Errorf("inside another checkout of the fleet: got %q %v, want %s", got, err, worktree)
	}
	t.Chdir(elsewhere)
	if got, err := findFleetRoot(); err != nil || !sameDir(got, live) {
		t.Errorf("outside any fleet: got %q %v, want RIG_FLEET %s", got, err, live)
	}
}

func TestSeedFiles(t *testing.T) {
	f := testFleet(t, map[string]string{
		".config/app/state.json":  "seed\n",
		".config/app/preset.json": "fleet preset\n",
		".config/old/state.json":  "was linked\n",
	})
	f.Config.Files.Seed = []string{".config/app/state.json", ".config/app/preset.json", ".config/old/state.json"}
	// The app made its own preset on install; old/state.json was a link before.
	write(t, f.dst(".config/app/preset.json"), "app's own preset\n")
	if err := place(f.src(".config/old/state.json"), f.dst(".config/old/state.json")); err != nil {
		t.Fatal(err)
	}
	st, _ := f.loadState()
	st.Links = []string{".config/old/state.json"}
	if err := f.saveState(st); err != nil {
		t.Fatal(err)
	}

	p := plan(t, f)
	if p[".config/app/state.json"].Kind != kindSeed {
		t.Errorf("missing seed file: got %+v", p[".config/app/state.json"])
	}
	if p[".config/app/preset.json"].Kind != kindConflict {
		t.Errorf("a file the app made itself should be a conflict: got %+v", p[".config/app/preset.json"])
	}
	if a := p[".config/old/state.json"]; a.Kind != kindSeed {
		t.Errorf("rig's old link should become a copy: got %+v", a)
	}
	actions, _ := f.planFiles()
	for _, a := range actions {
		if a.Kind == kindRemove {
			t.Errorf("seed files must not be removed as stale links: %+v", a)
		}
	}

	// Without --force: seeded, the old link becomes a copy, the app's preset stays.
	if _, _, _, err := f.applyFiles(actions, false); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".config/app/state.json", ".config/old/state.json"} {
		if f.isSymlink(f.dst(rel)) {
			t.Errorf("%s should be a copy, not a link", rel)
		}
		if same, _ := sameContent(f.src(rel), f.dst(rel)); !same {
			t.Errorf("%s should match the fleet's copy", rel)
		}
	}
	if got, _ := os.ReadFile(f.dst(".config/app/preset.json")); string(got) != "app's own preset\n" {
		t.Errorf("apply without --force changed the app's preset: %q", got)
	}

	// The app changes its seeded state: that's not a conflict, and the fleet is untouched.
	write(t, f.dst(".config/app/state.json"), "the app moved on\n")
	if a := plan(t, f)[".config/app/state.json"]; a.Kind != kindOK {
		t.Errorf("a seeded file the app changed should be ok: got %+v", a)
	}
	if got, _ := os.ReadFile(f.src(".config/app/state.json")); string(got) != "seed\n" {
		t.Errorf("the fleet's copy changed: %q", got)
	}

	// --force seeds over the app's preset, backing it up.
	actions, _ = f.planFiles()
	_, _, b, err := f.applyFiles(actions, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.dst(".config/app/preset.json")); string(got) != "fleet preset\n" || f.isSymlink(f.dst(".config/app/preset.json")) {
		t.Errorf("--force should copy the fleet's preset in: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(b.dir, ".config/app/preset.json")); string(got) != "app's own preset\n" {
		t.Errorf("the app's preset should be backed up: %q", got)
	}
	if got, _ := os.ReadFile(f.dst(".config/app/state.json")); string(got) != "the app moved on\n" {
		t.Errorf("--force must not reseed a file the app owns: %q", got)
	}

	// rig add copies a seed file into the fleet and leaves the app's file alone.
	if err := f.addFile(".config/app/state.json", true); err != nil {
		t.Fatal(err)
	}
	if f.isSymlink(f.dst(".config/app/state.json")) {
		t.Error("rig add must not link a seed file")
	}
	if got, _ := os.ReadFile(f.src(".config/app/state.json")); string(got) != "the app moved on\n" {
		t.Errorf("rig add --force should refresh the fleet's copy: %q", got)
	}
}

func TestFileModes(t *testing.T) {
	f := testFleet(t, map[string]string{
		".zshrc":                "z\n",
		".config/app/a.json":    "a\n",
		".config/app/keep.conf": "k\n",
		".config/nvim/init.lua": "n\n",
	})
	f.Config.Files.Append = []string{".zshrc"}
	f.Config.Files.Seed = []string{".config/app/"}           // a folder: everything in it
	f.Config.Files.Print = []string{".config/app/keep.conf"} // more specific than the folder
	for rel, want := range map[string]string{
		".zshrc": "append", ".config/app/a.json": "seed", ".config/app/keep.conf": "print",
		".config/nvim/init.lua": "link", ".config/application/x": "link",
	} {
		if got := f.mode(rel); got != want {
			t.Errorf("mode(%s) = %s, want %s", rel, got, want)
		}
	}
	if p := f.configProblems(); len(p) != 0 {
		t.Errorf("unexpected problems: %v", p)
	}

	f.Config.Files.Append = append(f.Config.Files.Append, ".config/gone.conf", ".config/app/keep.conf")
	f.Config.Apps = map[string]App{"tool": {Files: []string{".config/tool"}}}
	got := strings.Join(f.configProblems(), "\n")
	for _, want := range []string{"append lists .config/gone.conf", "keep.conf under both append and print", "[apps.tool] files lists .config/tool"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems should mention %q:\n%s", want, got)
		}
	}
	if err := f.checkConfig(); err == nil {
		t.Error("checkConfig should fail when there are problems")
	}
}

func TestOldFilesFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.toml")
	write(t, path, "[files]\n\".zshrc\" = \"append\"\n")
	var c Config
	err := decodeConfig(path, &c)
	if err == nil || !strings.Contains(err.Error(), `append = [".zshrc"]`) {
		t.Fatalf("the old [files] form should fail with the new form shown, got %v", err)
	}
	write(t, path, "[files]\nappend = [\".zshrc\"]\nseed = [\".config/x\"]\n")
	c = Config{}
	if err := decodeConfig(path, &c); err != nil || c.Files.Append[0] != ".zshrc" || c.Files.Seed[0] != ".config/x" {
		t.Fatalf("new form: %v %+v", err, c.Files)
	}
}

func TestInstallLeavesConfigToApply(t *testing.T) {
	f := testFleet(t, map[string]string{".config/tool/conf": "tracked\n"})
	log := filepath.Join(t.TempDir(), "ran")
	f.Config.Apps = map[string]App{
		"tool":   {Setup: []string{"echo tool >> " + log}},
		"broken": {Setup: []string{"false"}},
		"after":  {Setup: []string{"echo after >> " + log}},
	}

	// rig install <app>: the setup runs, the tracked config stays put.
	if err := f.installApp("tool", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f.dst(".config/tool/conf")); err == nil {
		t.Error("rig install <app> must not put config files in place")
	}
	if err := f.installApp("nothing", nil); err == nil {
		t.Error("an app with no package and no setup should be an error")
	}

	// One failing setup doesn't stop the others, and the failure is returned.
	err := f.installAll(nil)
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("installAll should report the broken setup, got %v", err)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "after") {
		t.Errorf("setups after a failure should still run, log: %q", data)
	}
}

func TestShellInstallsFirst(t *testing.T) {
	f := testFleet(t, nil)
	f.Config.Shell = "zsh"
	log := filepath.Join(t.TempDir(), "installed")
	fake := &manager{name: "fake", install: []string{"sh", "-c", `echo "$@" >> ` + log, "sh"}}
	pkgs := []pkgStatus{
		{manager: fake, bin: "fake", wanted: []string{"git", "zsh", "fzf"}, missing: []string{"git", "zsh", "fzf"}},
	}
	if !f.shellListed(pkgs) {
		t.Fatal("zsh is listed")
	}
	if err := f.installAll(pkgs); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	if got := string(data); got != "zsh\ngit fzf\n" {
		t.Fatalf("install order = %q, want zsh alone first, then the rest", got)
	}
	if pkgs[0].missing[1] != "zsh" {
		t.Error("installShellFirst must not change the caller's lists")
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"v0.3.1", "v0.3.0", true}, {"v0.10.0", "v0.9.9", true}, {"v1.0.0", "0.9.0", true},
		{"v0.3.0", "v0.3.0", false}, {"v0.2.9", "v0.3.0", false},
		{"v0.4.0-rc1", "v0.3.0", false}, {"v0.4.0", "dev", false}, {"", "v0.3.0", false},
	} {
		if got := newerVersion(c.a, c.b); got != c.newer {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestUpdateCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-check.json")
	calls := 0
	saved := fetchLatest
	defer func() { fetchLatest = saved }()
	fetchLatest = func() (string, error) { calls++; return "v0.4.0", nil }

	var out strings.Builder
	checkForUpdate(path, "v0.3.0", &out)()
	if calls != 1 || !strings.Contains(out.String(), "rig 0.4.0 is available (you have 0.3.0)") {
		t.Fatalf("first run: calls %d, notice %q", calls, out.String())
	}

	// Within a day: no request, the cached answer still gives the notice.
	out.Reset()
	checkForUpdate(path, "v0.3.0", &out)()
	if calls != 1 || !strings.Contains(out.String(), "0.4.0 is available") {
		t.Fatalf("cached run: calls %d, notice %q", calls, out.String())
	}

	// Up to date: nothing printed.
	out.Reset()
	checkForUpdate(path, "v0.4.0", &out)()
	if out.String() != "" {
		t.Errorf("up to date, but printed %q", out.String())
	}

	// A day later and offline: one try, the last answer kept, nothing fails.
	write(t, path, `{"checked":"2000-01-01T00:00:00Z","latest":"v0.4.0"}`)
	fetchLatest = func() (string, error) { calls++; return "", fmt.Errorf("offline") }
	out.Reset()
	checkForUpdate(path, "v0.3.0", &out)()
	if calls != 2 || !strings.Contains(out.String(), "0.4.0 is available") {
		t.Errorf("offline run: calls %d, notice %q", calls, out.String())
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "2000-01-01") {
		t.Error("a failed check should still record the time, so rig doesn't retry every run")
	}
}

func TestApplyOrder(t *testing.T) {
	f := testFleet(t, map[string]string{
		".ssh/config": "Include config.local\n",
		".zshrc":      "alias ll='ls -l'\n",
	})
	secret := filepath.Join(t.TempDir(), "ssh-config.local")
	write(t, secret, "Host github-work\n")
	log := filepath.Join(t.TempDir(), "seen")
	f.Config.Files.Append = []string{".zshrc"}
	f.Config.Local = map[string]string{".ssh/config.local": secret}
	f.Config.Apps = map[string]App{"ohmy": {Setup: []string{
		// What the setup can see, then an installer writing its own .zshrc.
		`[ -e ~/.ssh/config ] && echo config >> ` + log,
		`[ -e ~/.ssh/config.local ] && echo local >> ` + log,
		`grep -q 'rig: managed block' ~/.zshrc 2>/dev/null && echo block-too-early >> ` + log + `; true`,
		`echo '# written by the installer' > ~/.zshrc`,
	}}}
	t.Setenv("HOME", f.Home)

	if err := f.applyAll(false); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(log); string(data) != "config\nlocal\n" {
		t.Errorf("setup saw %q; want the linked and local SSH files in place, and no .zshrc block yet", data)
	}
	zshrc, _ := os.ReadFile(f.dst(".zshrc"))
	if !strings.HasPrefix(string(zshrc), "# written by the installer\n") || !strings.Contains(string(zshrc), "alias ll='ls -l'") {
		t.Errorf("the block should go into the installer's .zshrc:\n%s", zshrc)
	}
}
