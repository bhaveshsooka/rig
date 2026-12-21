package main

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// git runs a git command in dir and returns its trimmed output.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// gitLive runs a git command with the terminal attached, for commands that
// talk to the remote and may prompt or show progress.
func gitLive(dir string, args ...string) error {
	fmt.Println("$ git", strings.Join(args, " "))
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s failed; sort it out in %s, then carry on", args[0], dir)
	}
	return nil
}

func hasRemote(dir string) bool {
	out, err := git(dir, "remote")
	return err == nil && strings.Contains("\n"+out+"\n", "\norigin\n")
}

func hasUpstream(dir string) bool {
	_, err := git(dir, "rev-parse", "--abbrev-ref", "@{u}")
	return err == nil
}

// fastForward brings in the upstream's new commits (fetch first), but only as
// a fast-forward. When this machine and the upstream have both moved on, it
// stops: combining them here, by rebasing or merging, rewrites the live config
// files while it runs, and a conflict would leave them half-changed. It
// explains how to combine them in a worktree instead.
func fastForward(dir string) error {
	out, err := git(dir, "rev-list", "--left-right", "--count", "HEAD...@{u}")
	if err != nil {
		return err
	}
	var ahead, behind int
	if _, err := fmt.Sscan(out, &ahead, &behind); err != nil {
		return fmt.Errorf("reading git rev-list output %q: %w", out, err)
	}
	if behind == 0 {
		return nil
	}
	if ahead == 0 {
		return gitLive(dir, "merge", "--ff-only", "@{u}")
	}
	upstream, _ := git(dir, "rev-parse", "--abbrev-ref", "@{u}")
	tmp := strings.TrimRight(dir, `/\`) + "--merge"
	return fmt.Errorf(`this machine and %[1]s have both changed (%[2]d commit(s) here, %[3]d there).
rig won't combine them in the live checkout: a rebase, or a merge with conflicts,
would leave your config files half-changed. Combine them in a worktree, then
fast-forward this folder to the result:

    git -C %[4]s worktree add --detach %[5]s HEAD
    git -C %[5]s merge %[1]s          (resolve any conflicts there)
    git -C %[4]s merge --ff-only $(git -C %[5]s rev-parse HEAD)
    git -C %[4]s worktree remove %[5]s

then run rig again`, upstream, ahead, behind, dir, tmp)
}

// hasUnpushed reports whether the branch has commits its remote lacks: ahead
// of its upstream, or never pushed at all.
func hasUnpushed(dir string) bool {
	if !hasRemote(dir) {
		return false
	}
	if !hasUpstream(dir) {
		return true
	}
	out, err := git(dir, "rev-list", "--count", "@{u}..HEAD")
	return err == nil && out != "0"
}

// mainRef is the ref machine branches merge shared changes from.
func mainRef(dir string) string {
	if _, err := git(dir, "rev-parse", "--verify", "origin/main"); err == nil {
		return "origin/main"
	}
	return "main"
}

// --- secret scan, run by rig save on what is about to be committed ---

// secretPatterns are deliberately narrow: formats that are almost always a
// real credential, plus literal values assigned to secret-sounding names.
// Values that come from a variable ($TOKEN) are fine and don't match.
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	{"AWS access key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{60,}`)},
	{"Slack token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	// Catches BORG_PASSPHRASE="..." and "api_key": "...", but not "$TOKEN".
	// The value is checked further by looksRandom.
	{"secret assignment", regexp.MustCompile(`(?i)(password|passwd|passphrase|secret|token|api[_-]?key)["']?\s*[:=]\s*["']?([^\s"'$]{8,})`)},
}

// looksRandom filters "secret assignment" hits: real secrets mix letters and
// digits, while config values such as token = "state_text" are plain words.
func looksRandom(value string) bool {
	letter, digit := false, false
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letter = true
		}
	}
	return letter && digit
}

// secretIn returns the kind of secret line seems to contain, or "".
func secretIn(line string) string {
	for _, p := range secretPatterns {
		m := p.re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if p.name == "secret assignment" && !looksRandom(m[len(m)-1]) {
			continue
		}
		return p.name
	}
	return ""
}

// scanStaged checks the lines being added in the staged diff.
func scanStaged(dir string) ([]string, error) {
	diff, err := git(dir, "diff", "--cached", "-U0", "--no-color")
	if err != nil {
		return nil, err
	}
	var order []string
	counts := map[string]int{}
	file := ""
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+++ b/") {
			file = strings.TrimPrefix(line, "+++ b/")
			continue
		}
		if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+++") {
			continue
		}
		if kind := secretIn(line); kind != "" {
			key := file + ": " + kind
			if counts[key] == 0 {
				order = append(order, key)
			}
			counts[key]++
		}
	}
	var findings []string
	for _, key := range order {
		if n := counts[key]; n > 1 {
			key += fmt.Sprintf(" (%d lines)", n)
		}
		findings = append(findings, key)
	}
	return findings, nil
}
