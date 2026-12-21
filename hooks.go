package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The live checkout is the fleet folder your config links point into. Any git
// command that rewrites its files (switching branch, stashing, resetting,
// cleaning, rebasing) changes or removes the files behind those links, so your
// configs break until it's undone. Work on other branches belongs in a git
// worktree. These guards catch mistakes:
//
//   - rig apply installs a git post-checkout hook that warns straight away when
//     the live checkout leaves the machine's branch.
//   - rig hook claude is a Claude Code PreToolUse hook (wired up in a fleet's
//     .claude/settings.json) that blocks those commands before they run.
//
// Both read the live checkout from rig's state, so they stay silent in
// worktrees, other clones, and on machines rig hasn't applied.

const gitHookMarker = "installed by rig apply"

const gitHookScript = `#!/bin/sh
# Warns when this live checkout leaves the machine's branch (` + gitHookMarker + `).
if command -v rig >/dev/null 2>&1; then
  rig hook post-checkout "$@"
fi
exit 0
`

// installGitHook writes the post-checkout hook into the fleet. It returns the
// path when it wrote something. A hook that isn't rig's is left alone.
func (f *Fleet) installGitHook() (string, error) {
	dir, err := git(f.Root, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(f.Root, dir)
	}
	path := filepath.Join(dir, "post-checkout")
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && string(existing) == gitHookScript:
		return "", nil
	case err == nil && !strings.Contains(string(existing), gitHookMarker):
		return "", fmt.Errorf("%s already exists and isn't rig's; add a call to `rig hook post-checkout \"$@\"` to it yourself", path)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, []byte(gitHookScript), 0o755)
}

func cmdHook(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: rig hook post-checkout|claude (called by git and Claude Code, not by hand)")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	st, err := readState(stateDirFor(home))
	if err != nil || st.Fleet == "" {
		return nil // rig hasn't applied anything here, so there's nothing to guard
	}
	switch args[0] {
	case "post-checkout":
		hookPostCheckout(args[1:], st)
		return nil
	case "claude":
		if reason := hookClaude(os.Stdin, st, home); reason != "" {
			fmt.Fprintln(os.Stderr, reason)
			os.Exit(2) // Claude Code: exit code 2 blocks the tool call and shows stderr
		}
		return nil
	}
	return fmt.Errorf("unknown hook %q", args[0])
}

// hookPostCheckout runs after git checkout/switch. git passes the old and new
// HEAD and a flag that is 1 for a branch checkout, 0 for a file checkout.
func hookPostCheckout(args []string, st state) {
	if len(args) >= 3 && args[2] != "1" {
		return
	}
	top, err := git(".", "rev-parse", "--show-toplevel")
	if err != nil || !sameDir(top, st.Fleet) {
		return // a worktree or another clone: switching there is fine
	}
	branch, _ := git(".", "rev-parse", "--abbrev-ref", "HEAD")
	if branch == st.Branch {
		return
	}
	fmt.Fprintf(os.Stderr, `
rig: WARNING: %s is the live checkout for %s.
rig: Your config files link into it, and it is now on %q, so they point at the
rig: wrong files or at nothing. Switch back now:
rig:
rig:     git switch %s
rig:
rig: To work on another branch, use a worktree outside this folder:
rig:     git worktree add ../<folder> <branch>
`, st.Fleet, st.Branch, branch, st.Branch)
}

// hookClaude reads a Claude Code PreToolUse event and returns a reason to
// block it, or "" to let it run. Anything it can't parse is allowed: a guard
// must never stop unrelated work.
func hookClaude(r io.Reader, st state, home string) string {
	var event struct {
		ToolName  string `json:"tool_name"`
		Cwd       string `json:"cwd"`
		ToolInput struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if err := json.NewDecoder(r).Decode(&event); err != nil || event.ToolName != "Bash" {
		return ""
	}
	what := riskyGit(event.ToolInput.Command, event.Cwd, st.Fleet, home)
	if what == "" {
		return ""
	}
	return fmt.Sprintf(`Blocked by rig: this would %s in %s, the live checkout for %s.
The machine's config files are links into that folder, so this would break them.
Do it in a worktree outside the folder instead:
    git -C %s worktree add <path outside it> <branch>
    (work and commit there, then) git -C %s worktree remove <path>
Run "rig guide" for details.`, what, st.Fleet, st.Branch, st.Fleet, st.Fleet)
}

var commandSeparators = regexp.MustCompile(`&&|\|\||;|\||\n`)

// riskyGit looks through a shell command for git commands that would rewrite
// the files of the live checkout, and describes the first one it finds. It
// follows cd and git -C to know which folder each git command runs in. It's a
// heuristic, not a shell parser: it aims to catch honest mistakes.
func riskyGit(command, cwd, live, home string) string {
	dir := cwd
	for _, segment := range commandSeparators.Split(command, -1) {
		words := strings.Fields(segment)
		for len(words) > 0 && strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "-") {
			words = words[1:] // skip leading VAR=value assignments
		}
		if len(words) == 0 {
			continue
		}
		if words[0] == "cd" && len(words) > 1 {
			dir = resolveDir(dir, words[1], home)
			continue
		}
		if words[0] != "git" {
			continue
		}

		gitDir, i := dir, 1
		for i < len(words) && strings.HasPrefix(words[i], "-") {
			switch words[i] {
			case "-C":
				if i+1 < len(words) {
					gitDir = resolveDir(gitDir, words[i+1], home)
				}
				i += 2
			case "-c", "--git-dir", "--work-tree", "--namespace":
				i += 2
			default:
				i++
			}
		}
		if i >= len(words) || !insideDir(gitDir, live) {
			continue
		}
		if what := riskySubcommand(words[i], words[i+1:]); what != "" {
			return what
		}
	}
	return ""
}

func riskySubcommand(sub string, args []string) string {
	switch sub {
	case "switch":
		return "switch branches"
	case "checkout":
		if contains(args, "--") {
			return "" // git checkout -- <file> restores a file; that's intended
		}
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				return "switch branches (use git checkout -- <file> to restore a file)"
			}
		}
	case "stash":
		if len(args) == 0 || !contains([]string{"list", "show"}, args[0]) {
			return "stash changes (which reverts the live config files)"
		}
	case "reset":
		if contains(args, "--hard") || contains(args, "--merge") || contains(args, "--keep") {
			return "reset files"
		}
	case "clean":
		for _, a := range args {
			shortFlags := strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--")
			if (shortFlags && strings.Contains(a, "f")) || a == "--force" {
				return "delete untracked files"
			}
		}
	case "rebase", "bisect":
		return "run git " + sub
	case "pull":
		for _, a := range args {
			if a == "-r" || (strings.HasPrefix(a, "--rebase") && a != "--rebase=false") {
				return "rebase (use rig sync, or git pull --ff-only)"
			}
		}
	}
	return ""
}

func resolveDir(base, path, home string) string {
	path = strings.Trim(path, `"'`)
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path)
}

// insideDir reports whether dir is root or somewhere under it.
func insideDir(dir, root string) bool {
	rel, err := filepath.Rel(realPath(root), realPath(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func sameDir(a, b string) bool { return realPath(a) == realPath(b) }

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
