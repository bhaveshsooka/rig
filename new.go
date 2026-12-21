package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The templates are built into the binary: the starting files of a new fleet,
// and the guide that rig guide prints.
//
//go:embed all:templates
var templates embed.FS

func cmdGuide(args []string) error {
	if _, _, err := parseArgs(args, nil, nil); err != nil {
		return err
	}
	guide, err := templates.ReadFile("templates/guide.md")
	if err != nil {
		return err
	}
	fmt.Print(string(guide))
	return nil
}

// cmdNew creates a fleet repo: rig.toml, a README, agent notes (AGENTS.md,
// CLAUDE.md) and a Claude Code hook that guards the live checkout.
func cmdNew(args []string) error {
	pos, _, err := parseArgs(args, nil, nil)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: rig new <folder>")
	}
	dir, err := filepath.Abs(pos[0])
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s isn't empty; rig new starts a fleet in a new or empty folder", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	err = fs.WalkDir(templates, "templates/fleet", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(path, "templates/fleet/")))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return os.WriteFile(to, data, 0o644)
	})
	if err != nil {
		return err
	}

	if _, err := git(dir, "init", "-b", "main"); err != nil {
		return err
	}
	if _, err := git(dir, "add", "-A"); err != nil {
		return err
	}
	if _, err := git(dir, "commit", "-m", "Start fleet"); err != nil {
		fmt.Println("Files written, but the first commit failed (is git's user.name/email set?):", err)
	}

	fmt.Printf(`Created a fleet in %s

Next:
  1. Edit rig.toml: your naming contexts and folders. Fill in "This fleet"
     in AGENTS.md if you work with an agent.
  2. Commit, and push to a PRIVATE remote.
  3. On each machine: clone it, then rig init <branch> (or switch to the
     machine's branch), rig plan, rig install, rig apply.

Run rig guide for the rules of working in a fleet.
`, dir)
	return nil
}
