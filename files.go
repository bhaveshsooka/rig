package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// An Action is one change apply would make to a file under $HOME.
type Action struct {
	Rel    string // path relative to home, with forward slashes
	Kind   string // one of the kinds below
	Detail string // why, for the plan output
}

const (
	kindOK       = "ok"       // already in place
	kindLink     = "link"     // create the link (a copy on Windows)
	kindRelink   = "relink"   // your file has the same content; swap it for the link
	kindAppend   = "append"   // add the managed block to your file
	kindUpdate   = "update"   // replace the managed block with the fleet's version
	kindManual   = "manual"   // print mode: you add the snippet yourself
	kindSeed     = "seed"     // seed mode: copy the fleet's file into place, once
	kindConflict = "conflict" // your file differs; apply skips it unless --force
	kindRemove   = "remove"   // a link rig made earlier whose file left the fleet
)

// Windows needs admin rights or developer mode for symlinks, so rig copies
// there instead. Copies don't follow later edits: use rig add --force to take
// a changed copy back into the fleet.
var useCopies = runtime.GOOS == "windows"

// fleetFiles returns every file under home/ in the fleet, relative to home/.
func (f *Fleet) fleetFiles() ([]string, error) {
	base := filepath.Join(f.Root, homeDir)
	var rels []string
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == base {
			return filepath.SkipDir // a new machine with no files yet
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	return rels, err
}

// mode says how a file under home/ is applied: the mode whose list names it,
// or a folder holding it (the most specific entry wins), else "link".
func (f *Fleet) mode(rel string) string {
	mode, best := "link", -1
	for _, m := range f.Config.Files.lists() {
		for _, p := range m.paths {
			p = cleanRel(p)
			if (rel == p || strings.HasPrefix(rel, p+"/")) && len(p) > best {
				mode, best = m.mode, len(p)
			}
		}
	}
	return mode
}

// cleanRel normalises a home-relative path from the config.
func cleanRel(p string) string {
	return strings.TrimSuffix(path.Clean(filepath.ToSlash(p)), "/")
}

func (f *Fleet) src(rel string) string {
	return filepath.Join(f.Root, homeDir, filepath.FromSlash(rel))
}
func (f *Fleet) dst(rel string) string { return filepath.Join(f.Home, filepath.FromSlash(rel)) }

// planFiles works out what apply would do to each file, without changing anything.
func (f *Fleet) planFiles() ([]Action, error) {
	rels, err := f.fleetFiles()
	if err != nil {
		return nil, err
	}
	st, err := f.loadState()
	if err != nil {
		return nil, err
	}
	seeded := map[string]bool{}
	for _, rel := range st.Seeded {
		seeded[rel] = true
	}
	var actions []Action
	linked := map[string]bool{}
	for _, rel := range rels {
		var a Action
		switch f.mode(rel) {
		case "link":
			linked[rel] = true
			a, err = f.planLink(rel)
		case "append":
			a, err = f.planAppend(rel)
		case "print":
			a, err = f.planPrint(rel)
		case "seed":
			// planSeed swaps an old link for a copy, so it isn't removed below.
			linked[rel] = true
			a, err = f.planSeed(rel, seeded[rel])
		}
		if err != nil {
			return nil, err
		}
		actions = append(actions, a)
	}

	// Links rig made on an earlier apply whose file has since left the fleet.
	for _, rel := range st.Links {
		if !linked[rel] && f.pointsIntoFleet(f.dst(rel)) {
			actions = append(actions, Action{rel, kindRemove, "no longer in the fleet"})
		}
	}
	return actions, nil
}

func (f *Fleet) planLink(rel string) (Action, error) {
	src, dst := f.src(rel), f.dst(rel)
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Action{rel, kindLink, ""}, nil
	case err != nil:
		return Action{}, err
	case info.Mode()&fs.ModeSymlink != 0:
		if f.pointsTo(dst, src) {
			return Action{rel, kindOK, ""}, nil
		}
		target, _ := os.Readlink(dst)
		return Action{rel, kindConflict, "is a link to " + target}, nil
	case info.IsDir():
		return Action{rel, kindConflict, "is a directory; move it out of the way yourself"}, nil
	}

	same, err := sameContent(src, dst)
	if err != nil {
		return Action{}, err
	}
	switch {
	case same && useCopies:
		return Action{rel, kindOK, ""}, nil
	case same:
		return Action{rel, kindRelink, "same content as the fleet's copy"}, nil
	default:
		return Action{rel, kindConflict, "differs from the fleet's copy"}, nil
	}
}

func (f *Fleet) planAppend(rel string) (Action, error) {
	if f.isSymlink(f.dst(rel)) {
		return Action{rel, kindConflict, "is a link; append mode needs a real file"}, nil
	}
	want, err := os.ReadFile(f.src(rel))
	if err != nil {
		return Action{}, err
	}
	have, err := os.ReadFile(f.dst(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return Action{rel, kindAppend, "new file"}, nil
	} else if err != nil {
		return Action{}, err
	}
	block := renderBlock(rel, string(want))
	current, found := findBlock(rel, string(have))
	switch {
	case !found:
		return Action{rel, kindAppend, ""}, nil
	case current == block:
		return Action{rel, kindOK, ""}, nil
	default:
		return Action{rel, kindUpdate, ""}, nil
	}
}

func (f *Fleet) planPrint(rel string) (Action, error) {
	want, err := os.ReadFile(f.src(rel))
	if err != nil {
		return Action{}, err
	}
	have, err := os.ReadFile(f.dst(rel))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Action{}, err
	}
	if bytes.Contains(have, bytes.TrimSpace(want)) {
		return Action{rel, kindOK, ""}, nil
	}
	return Action{rel, kindManual, "add the snippet below by hand"}, nil
}

// planSeed handles a file rig copies into place once. After that the copy is
// the app's: it may change it freely, so a difference is only a conflict if rig
// has never seeded the file on this machine (say the app made its own on
// install). --force then seeds over it, backing up the app's file.
func (f *Fleet) planSeed(rel string, seeded bool) (Action, error) {
	src, dst := f.src(rel), f.dst(rel)
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Action{rel, kindSeed, ""}, nil
	case err != nil:
		return Action{}, err
	case info.Mode()&fs.ModeSymlink != 0:
		if f.pointsTo(dst, src) {
			return Action{rel, kindSeed, "replaces rig's link with a copy"}, nil
		}
		target, _ := os.Readlink(dst)
		return Action{rel, kindConflict, "is a link to " + target}, nil
	case info.IsDir():
		return Action{rel, kindConflict, "is a directory; move it out of the way yourself"}, nil
	}
	same, err := sameContent(src, dst)
	switch {
	case err != nil:
		return Action{}, err
	case same || seeded:
		return Action{rel, kindOK, ""}, nil
	default:
		return Action{rel, kindConflict, "exists but was never seeded; --force seeds over it"}, nil
	}
}

// applyAction carries out one planned action. Anything it replaces or
// modifies is backed up first.
func (f *Fleet) applyAction(a Action, force bool, b *backup) error {
	src, dst := f.src(a.Rel), f.dst(a.Rel)
	switch a.Kind {
	case kindOK:
		return nil
	case kindLink:
		return place(src, dst)
	case kindRelink:
		if err := b.save(a.Rel, dst); err != nil {
			return err
		}
		return replace(src, dst)
	case kindConflict:
		if !force || !f.canForce(a) {
			return nil // reported by the caller
		}
		if err := b.save(a.Rel, dst); err != nil {
			return err
		}
		if f.mode(a.Rel) == "seed" {
			return seed(src, dst)
		}
		return replace(src, dst)
	case kindSeed:
		if f.isSymlink(dst) {
			if err := os.Remove(dst); err != nil {
				return err
			}
		}
		return seed(src, dst)
	case kindAppend, kindUpdate:
		want, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		have, err := os.ReadFile(dst)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil {
			if err := b.save(a.Rel, dst); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, []byte(withBlock(a.Rel, string(have), string(want))), 0o644)
	case kindManual:
		return nil // printed by the caller
	case kindRemove:
		return os.Remove(dst)
	}
	return fmt.Errorf("unknown action %q", a.Kind)
}

// canForce reports whether --force may replace a conflicting file. Folders
// are never replaced, and append/print files are never swapped for links.
func (f *Fleet) canForce(a Action) bool {
	if m := f.mode(a.Rel); m != "link" && m != "seed" {
		return false
	}
	info, err := os.Lstat(f.dst(a.Rel))
	return err == nil && !info.IsDir()
}

// place creates dst as a link to src (or a copy on Windows).
func place(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if useCopies {
		return copyFile(src, dst)
	}
	return os.Symlink(src, dst)
}

// seed writes a copy of src at dst, replacing any file there.
func seed(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return copyFile(src, dst)
}

// replace removes dst and places the fleet's file there instead.
func replace(src, dst string) error {
	if err := os.Remove(dst); err != nil {
		return err
	}
	return place(src, dst)
}

func (f *Fleet) isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// pointsTo reports whether link is a symlink resolving to target.
func (f *Fleet) pointsTo(link, target string) bool {
	dest, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(link), dest)
	}
	return filepath.Clean(dest) == filepath.Clean(target)
}

// pointsIntoFleet reports whether path is a symlink into the fleet's home/.
func (f *Fleet) pointsIntoFleet(path string) bool {
	dest, err := os.Readlink(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(filepath.Clean(dest), filepath.Join(f.Root, homeDir)+string(filepath.Separator))
}

func sameContent(a, b string) (bool, error) {
	x, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	y, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode().Perm())
}

// --- managed blocks (append mode) ---

// commentPrefix picks the line-comment syntax for a file, so the block
// markers don't break it. Anything unknown gets "#".
func commentPrefix(rel string) string {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".lua", ".sql", ".hs":
		return "--"
	case ".js", ".jsonc", ".ts", ".go", ".rs", ".c", ".cpp", ".java", ".kdl":
		return "//"
	case ".ini", ".el", ".lisp":
		return ";"
	case ".vim":
		return `"`
	}
	return "#"
}

func blockMarkers(rel string) (start, end string) {
	c := commentPrefix(rel)
	return c + " >>> rig: managed block, edit it in the fleet repo >>>", c + " <<< rig <<<"
}

func renderBlock(rel, content string) string {
	start, end := blockMarkers(rel)
	return start + "\n" + strings.TrimRight(content, "\n") + "\n" + end
}

// findBlock returns the managed block in text, markers included.
func findBlock(rel, text string) (string, bool) {
	start, end := blockMarkers(rel)
	i := strings.Index(text, start)
	if i < 0 {
		return "", false
	}
	j := strings.Index(text[i:], end)
	if j < 0 {
		return "", false
	}
	return text[i : i+j+len(end)], true
}

// withBlock returns text with the managed block added or replaced. Everything
// outside the block is left exactly as it was.
func withBlock(rel, text, content string) string {
	block := renderBlock(rel, content)
	if current, found := findBlock(rel, text); found {
		return strings.Replace(text, current, block, 1)
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if text != "" {
		text += "\n"
	}
	return text + block + "\n"
}

// --- backups ---

// backup copies files aside before rig changes them, into one timestamped
// folder per run under the state dir.
type backup struct {
	dir  string
	used bool
}

func (f *Fleet) newBackup() *backup {
	return &backup{dir: filepath.Join(f.stateDir(), "backups", time.Now().Format("20060102-150405"))}
}

func (b *backup) save(rel, path string) error {
	to := filepath.Join(b.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	b.used = true
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	}
	return copyFile(path, to)
}

// --- state: which links rig created, so removed files get unlinked ---

type state struct {
	Links []string `json:"links"`
	// Fleet and Branch record the live checkout: the fleet folder (and its
	// branch) that this home's links point into. The guards in hooks.go use
	// them to spot risky git commands there.
	Fleet  string `json:"fleet,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Setup records, per app, a fingerprint of the setup commands that last
	// ran to the end on this machine, so rig install runs each setup once and
	// again only when its commands change. See pendingSetups.
	Setup map[string]string `json:"setup,omitempty"`
	// Seeded lists seed-mode files rig has put in place on this machine (or
	// found already matching). From then on the app owns them, and a
	// difference from the fleet's copy is not a conflict.
	Seeded []string `json:"seeded,omitempty"`
}

func (f *Fleet) loadState() (state, error) { return readState(f.stateDir()) }

func readState(dir string) (state, error) {
	var st state
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	} else if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// recordLinks saves the fleet's current link-mode files as rig's links.
// Files skipped as conflicts are included too: removal later checks the path
// is really a link into the fleet before touching it.
func (f *Fleet) recordLinks() error {
	rels, err := f.fleetFiles()
	if err != nil {
		return err
	}
	st, err := f.loadState()
	if err != nil {
		return err
	}
	st.Links, st.Fleet, st.Branch = []string{}, f.Root, f.Branch
	for _, rel := range rels {
		if f.mode(rel) == "link" {
			st.Links = append(st.Links, rel)
		}
	}
	return f.saveState(st)
}

// markSeeded adds files to the state's seeded list.
func (f *Fleet) markSeeded(rels []string) error {
	if len(rels) == 0 {
		return nil
	}
	st, err := f.loadState()
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, rel := range st.Seeded {
		have[rel] = true
	}
	for _, rel := range rels {
		if !have[rel] {
			st.Seeded = append(st.Seeded, rel)
			have[rel] = true
		}
	}
	sort.Strings(st.Seeded)
	return f.saveState(st)
}

func (f *Fleet) saveState(st state) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.stateDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.stateDir(), "state.json"), append(data, '\n'), 0o644)
}

// --- env file, dirs and local files ---

// envFile is the generated file your shell sources, exposing the fleet's
// dirs as RIG_DIR_<NAME> so configs never hard-code paths.
func (f *Fleet) envFile() (path, content string) {
	all := f.rigVars()
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	var vars [][2]string
	for _, name := range names {
		vars = append(vars, [2]string{name, all[name]})
	}

	var b strings.Builder
	if useCopies {
		path = filepath.Join(f.configDir(), "env.ps1")
		b.WriteString("# Generated by rig apply. Change rig.toml or machine.toml instead.\n")
		for _, v := range vars {
			fmt.Fprintf(&b, "$env:%s = '%s'\n", v[0], strings.ReplaceAll(v[1], "'", "''"))
		}
	} else {
		path = filepath.Join(f.configDir(), "env.sh")
		b.WriteString("# Generated by rig apply. Change rig.toml or machine.toml instead.\n")
		for _, v := range vars {
			fmt.Fprintf(&b, "export %s='%s'\n", v[0], strings.ReplaceAll(v[1], "'", `'\''`))
		}
	}
	return path, b.String()
}

func envName(key string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(key) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

func (f *Fleet) envNeedsWrite() bool {
	path, content := f.envFile()
	have, err := os.ReadFile(path)
	return err != nil || string(have) != content
}

func (f *Fleet) missingDirs() []string {
	var missing []string
	for _, dir := range f.Config.Dirs {
		if _, err := os.Stat(f.expand(dir)); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, f.expand(dir))
		}
	}
	sort.Strings(missing)
	return missing
}
