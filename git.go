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
