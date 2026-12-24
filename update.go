package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Upgrade notices: once a day at most, rig asks GitHub for the latest release
// and, if it's newer than this binary, says so on stderr after the command,
// with how to upgrade. The answer is cached in the state dir, and the check
// runs alongside the command with a short timeout, so it never slows rig down
// or fails it, offline included.
//
// It stays quiet for the Claude Code hook, when stderr isn't a terminal
// (scripts, agents), for builds without a release version, and when
// RIG_NO_UPDATE_CHECK is set. The request carries nothing but rig's version.

const (
	latestReleaseAPI = "https://api.github.com/repos/bhaveshsooka/rig/releases/latest"
	releasesPage     = "https://github.com/bhaveshsooka/rig/releases/latest"
	updateEvery      = 24 * time.Hour
	updateWait       = 500 * time.Millisecond // extra wait after the command, at most
)

type updateCache struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest,omitempty"` // e.g. v0.3.1
}

// fetchLatest returns the latest release's tag. A variable so tests can stand in.
var fetchLatest = func() (string, error) {
	req, err := http.NewRequest("GET", latestReleaseAPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rig/"+currentVersion())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return "", err
	}
	return release.Tag, nil
}

// startUpdateCheck begins the check for this run and returns a function to
// call when the command is done: it prints the notice, if there is one.
func startUpdateCheck(cmd string) (finish func()) {
	current := currentVersion()
	if cmd == "hook" || os.Getenv("RIG_NO_UPDATE_CHECK") != "" || !isTerminal(os.Stderr) || parseVersion(current) == nil {
		return func() {}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return func() {}
	}
	return checkForUpdate(filepath.Join(stateDirFor(home), "update-check.json"), current, os.Stderr)
}

// checkForUpdate does the work for startUpdateCheck: path is the cache file,
// and the notice goes to w.
func checkForUpdate(path, current string, w io.Writer) (finish func()) {
	var cache updateCache
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	notice := func(latest string) {
		if newerVersion(latest, current) {
			fmt.Fprintln(w, upgradeNotice(latest, current))
		}
	}
	if time.Since(cache.Checked) < updateEvery {
		return func() { notice(cache.Latest) }
	}

	done := make(chan string, 1)
	go func() {
		latest, err := fetchLatest()
		next := updateCache{Checked: time.Now(), Latest: cache.Latest}
		if err == nil {
			next.Latest = latest
		} // on failure keep the last answer, and try again tomorrow
		if data, err := json.Marshal(next); err == nil {
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, data, 0o644)
		}
		done <- next.Latest
	}()
	return func() {
		select {
		case latest := <-done:
			notice(latest)
		case <-time.After(updateWait):
			notice(cache.Latest) // too slow this time; the answer is cached for next run
		}
	}
}

// upgradeNotice says what's available and how to get it, matching how this
// binary was installed: release builds carry their version from the build
// script; go install builds only have Go's module version.
func upgradeNotice(latest, current string) string {
	how := "download it from " + releasesPage
	if version == "dev" {
		how = "go install github.com/bhaveshsooka/rig@latest  (release notes: " + releasesPage + ")"
	}
	return fmt.Sprintf("\nrig %s is available (you have %s).\nUpgrade: %s",
		strings.TrimPrefix(latest, "v"), strings.TrimPrefix(current, "v"), how)
}

// parseVersion reads vX.Y.Z (the v optional). Anything else, including
// pre-releases and dev builds, gives nil.
func parseVersion(v string) []int {
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return nil
	}
	out := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		out[i] = n
	}
	return out
}

// newerVersion reports whether a is a later release than b.
func newerVersion(a, b string) bool {
	x, y := parseVersion(a), parseVersion(b)
	if x == nil || y == nil {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
