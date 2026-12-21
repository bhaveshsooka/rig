package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	hit := func(line string) bool {
		for _, p := range secretPatterns {
			if p.re.MatchString(line) {
				return true
			}
		}
		return false
	}
	for _, s := range []string{`PASSPHRASE="Hunter2Hunter2!"`, `BORG_PASSPHRASE=Hunter2Hunter2`, `"api_key": "abcdefghij"`, "token: abcdefgh12345", "-----BEGIN OPENSSH PRIVATE KEY-----", "ghp_" + strings.Repeat("a", 36)} {
		if !hit(s) {
			t.Errorf("should flag %q", s)
		}
	}
	for _, s := range []string{`export GITHUB_TOKEN="$TOKEN"`, "alias tokens='ls'", "password = $BORG_PASS", `API_TOKEN="$X"`} {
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
	f.Config.Files = map[string]string{}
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
	f.Config.Files[".config/hypr/b.conf"] = "append"
	f.Config.Files[".config/code.json"] = "print"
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
