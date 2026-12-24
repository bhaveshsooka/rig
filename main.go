// Command rig sets up a machine from a fleet repo: a private git repo with one
// branch per machine, holding that machine's dotfiles and package lists.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"strings"
)

// version is set at build time by scripts/build-release.sh. For go install
// builds it falls back to the module version Go records in the binary.
var version = "dev"

func currentVersion() string {
	if version == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
	}
	return version
}

const usage = `rig - set up a machine from your fleet repo

Usage:
  rig new <folder>                      start a new fleet repo
  rig init <branch> [--from <branch>]   create a machine branch in the fleet repo
  rig plan [--diff]                     show what install and apply would change
  rig install [<app>...]                install missing packages and run pending setups, or just these apps
  rig apply [--force]                   install, then put configs in place, create dirs, write env file,
                                        set login shell, start services
  rig status                            fleet git state and a drift summary
  rig add <path>... [--force]           move files into the fleet and link them back (seed files: copy)
  rig save <message> [--no-scan]        secret-scan, commit, pull --rebase, push
  rig sync                              pull this branch and merge the fleet's main into it
  rig guide                             how to work in a fleet safely (for you or your agent)
  rig version                           print rig's version

Flags:
  --force         apply: replace conflicting files (backed up first)
                  add:   replace the fleet's copy with yours
  --diff          plan: show how conflicting files differ from the fleet's copies
  --ignore-host   run even if the branch is not named for this machine's hostname

Once a day rig checks GitHub for a newer release and says so after the
command. Set RIG_NO_UPDATE_CHECK=1 to turn that off.

The fleet repo is the git repo you're in (if it has a rig.toml), else
$RIG_FLEET, else ~/.rig. See README.md for the fleet layout.

On a machine rig has set up, the fleet folder is the live checkout: your
configs link into it. Never switch its branch; use a git worktree instead.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, rest := os.Args[1], os.Args[2:]
	finish := startUpdateCheck(cmd)

	var err error
	switch cmd {
	case "new":
		err = cmdNew(rest)
	case "init":
		err = cmdInit(rest)
	case "plan":
		err = cmdPlan(rest)
	case "apply":
		err = cmdApply(rest)
	case "install":
		err = cmdInstall(rest)
	case "status":
		err = cmdStatus(rest)
	case "add":
		err = cmdAdd(rest)
	case "save":
		err = cmdSave(rest)
	case "sync":
		err = cmdSync(rest)
	case "guide":
		err = cmdGuide(rest)
	case "hook":
		err = cmdHook(rest)
	case "version", "--version":
		fmt.Println("rig", currentVersion())
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q (run: rig help)", cmd)
	}
	finish()
	if err != nil {
		fmt.Fprintln(os.Stderr, "rig:", err)
		os.Exit(1)
	}
}

// parseArgs splits raw arguments into positional ones and --flags. Flags may
// appear anywhere, which the standard flag package does not allow. Boolean
// flags map to "true"; flags listed in withValue take the next argument.
func parseArgs(raw []string, allowed []string, withValue []string) (pos []string, flags map[string]string, err error) {
	flags = map[string]string{}
	for i := 0; i < len(raw); i++ {
		a := raw[i]
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimPrefix(a, "--")
		switch {
		case contains(withValue, name):
			if i+1 >= len(raw) {
				return nil, nil, fmt.Errorf("--%s needs a value", name)
			}
			flags[name] = raw[i+1]
			i++
		case contains(allowed, name):
			flags[name] = "true"
		default:
			return nil, nil, fmt.Errorf("unknown flag --%s", name)
		}
	}
	return pos, flags, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
