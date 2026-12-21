# rig

Set up a machine from a **fleet repo**: a private git repo with one branch per
machine, holding that machine's dotfiles and package lists.

rig is only the tool. Your setup lives in your own fleet repo, so nothing
personal is ever in this one.

- **One branch per machine.** Cloning a machine's branch gives you only that
  machine's files. A Windows laptop never sees a Linux box's configs.
- **Plan, then apply.** `rig plan` shows what would change before anything does.
- **Works on machines that are already set up.** Your existing files are never
  silently overwritten: rig links, appends a managed block, or shows you what
  to add yourself, and backs up anything it replaces.
- **Your conventions, not rig's.** Branch naming, allowed contexts and folder
  locations are set in your fleet's `rig.toml`.

## Requirements

- git
- Go 1.25 or newer, only to build from source (Arch: `sudo pacman -S go`,
  Debian/Raspberry Pi OS: `sudo apt install golang`, Windows: `winget install GoLang.Go`)

## Install

Download the archive for your platform from the
[releases page](https://github.com/bhaveshsooka/rig/releases), unpack it, and
put `rig` (`rig.exe` on Windows) somewhere on your `PATH`. Builds are published
for Linux (x86-64 and arm64, which covers a 64-bit Raspberry Pi) and Windows.
`checksums.txt` lists each archive's SHA-256.

Or build it yourself with Go 1.25 or newer:

```bash
go install github.com/bhaveshsooka/rig@latest
```

That puts `rig` in `$(go env GOPATH)/bin`, usually `~/go/bin`.

## Versioning

rig is pre-1.0: expect the fleet format to change between 0.x releases. Each
release's notes say what changed.

## Releasing

Tag and push. The release workflow tests, builds and publishes:

```bash
git tag v0.1.0
git push origin v0.1.0
```

`scripts/build-release.sh v0.1.0` produces the same archives locally in `dist/`.

## The fleet repo

```
main branch                  shared by every machine
  rig.toml                   your conventions: naming, contexts, folders
  README.md

a machine branch             created from main with `rig init`
  machine.toml               this machine's settings; overrides rig.toml
  packages.toml              packages to install, per package manager
  MACHINE.md                 notes: what this machine is, who uses it
  home/                      mirrors your home folder
    .zshrc                   -> ~/.zshrc
    .config/git/config       -> ~/.config/git/config
```

`main` and the machine branches never contain the same files, so merging
`main` into a machine (`rig sync`) can't conflict.

### Creating one

```bash
rig new ~/fleet             # rig.toml, README, AGENTS.md, CLAUDE.md, first commit
cd ~/fleet && $EDITOR rig.toml
```

Push it to a **private** remote. rig finds the fleet through `$RIG_FLEET`,
then the git repo you're standing in (if it has a `rig.toml`), then `~/.rig`.

### rig.toml

```toml
# Patterns rig add skips when you add a folder. Each is matched against every
# part of the path. .git folders are always skipped.
ignore = ["*.bak*", "*backups*", "*.log"]

[naming]
# Machine branch names. {host} must be the machine's hostname, which stops
# rig applying one machine's setup to another. {context} must be in the list
# below. Each {part} is lowercase letters and digits, no hyphens.
branch = "{context}-{host}-{os}"
contexts = ["home", "work"]

[dirs]
# Folders every machine should have. rig creates them, and exposes each as
# RIG_DIR_<NAME> so configs never hard-code paths.
projects = "~/projects"
secrets = "~/secrets"
```

### machine.toml

Everything is optional. Anything here overrides `rig.toml`.

```toml
# Login shell. If it differs, rig apply runs chsh (which asks for your
# password). Install the shell itself through packages.toml.
shell = "zsh"

[dirs]
projects = "/mnt/c/projects"

# How files under home/ are applied. The default is "link".
[files]
".config/hypr/bindings.conf" = "append"
".config/Code/User/settings.json" = "print"

# Untracked files: secrets, employer details, anything that must never be
# committed. Each lives somewhere you back up, and rig links it into place.
# An empty source means rig only checks the file exists.
[local]
".ssh/config.local" = "$RIG_DIR_SECRETS/rig/$RIG_MACHINE/ssh-config.local"
".gitconfig.local" = ""

# Apps, for rig install <app>. An app's name is its package name, and its
# files default to .config/<app>. Add an entry only to change that, or to run
# setup commands (installing plugins, say) after the app is installed.
[apps.neovim]
files = [".config/nvim"]

[apps.herdr]
setup = ["herdr plugin install owner/plugin"]
```

Paths in `rig.toml` and `machine.toml` can use `~` and `$VARIABLES`,
including rig's own: `$RIG_MACHINE`, `$RIG_FLEET` and `$RIG_DIR_<NAME>`.

### packages.toml

```toml
pacman = ["git", "neovim", "zsh"]
aur = ["visual-studio-code-bin"]
```

Known managers: `pacman`, `aur` (via yay or paru), `apt`, `flatpak`, `winget`.
Lists for managers a machine doesn't have are skipped.

## How files are applied

| Mode | What rig does | Use it for |
|---|---|---|
| `link` (default) | Symlinks `~/<path>` to the fleet's copy, so edits go straight into the repo | Files you own completely |
| `append` | Adds a marked block to your existing file and leaves the rest alone. Re-running updates the block in place | Files another tool also writes, like a desktop's defaults |
| `print` | Shows the snippet for you to add by hand | Formats where appending isn't safe, like JSON |

For each file, `rig plan` reports one of:

- `+ link`: the file is missing; rig will create the link
- `~ relink`: your file is identical to the fleet's; rig swaps it for the link
- `! conflict`: your file differs. `apply` skips it. Use `rig add --force <path>`
  to keep yours or `rig apply --force` to take the fleet's
- `+ append` / `~ update`: rig adds or refreshes its managed block
- `? manual`: print mode; `apply` shows the snippet
- `- remove`: a link rig made earlier whose file has left the fleet

Anything rig replaces or modifies is copied first to
`~/.local/state/rig/backups/<timestamp>/`.

On **Windows**, rig copies files instead of linking them, because symlinks
need admin rights there. After editing a copied file, run
`rig add --force <path>` to take it back into the fleet.

## Commands

```
rig new <folder>                      start a new fleet repo
rig init <branch> [--from <branch>]   create a machine branch (from main, or copy another machine)
rig plan                              show what install and apply would change
rig install [<app>...]                install missing packages, or just these apps
rig apply [--force]                   link/append configs, create dirs, write the env file, set the login shell
rig status                            fleet git state and a drift summary
rig add <path>... [--force]           move files into the fleet and link them back
rig save "message" [--no-scan]        secret-scan, commit, pull --rebase, push
rig sync                              pull this branch and merge main into it
rig guide                             how to work in a fleet safely (for you or your agent)
rig version                           print rig's version
```

`rig install herdr` sets up one app and nothing else: it installs the herdr
package if it's missing, applies only herdr's files, then runs herdr's setup
commands. Plain `rig install` runs the setup commands of every app it installs.

On a new machine, run `rig install` before `rig apply`, so things like the
login shell are installed before rig switches to them.

`apply`, `install` and `add` refuse to run when the branch isn't named for this
machine's hostname. Pass `--ignore-host` if you mean it.

## Secrets

Keep secrets out of the fleet. Put them in an untracked file that a tracked
config includes (for example `~/.ssh/config` with `Include config.local`),
keep the real file somewhere you back up, and list it under `[local]`.
`rig apply` links it into place, and `rig plan` tells you if it's missing.
`rig add` refuses to add a file listed under `[local]`.

Setting up a new machine, or reinstalling one, is then: restore that
backed-up folder, clone the fleet, `rig install`, `rig apply`.

`rig save` scans what you're about to commit for private keys, common token
formats and literal values assigned to names like `password` or `api_key`, and
refuses to commit if it finds any.

## The live checkout

On a machine rig has set up, the fleet folder is the **live checkout**: your
config files are links into it, so whatever is checked out there *is* the
machine's config. Never run `git switch`, `git checkout <branch>`, `git stash`,
`git reset --hard`, `git clean -f`, `git rebase` or `git bisect` in it. Each
one changes or removes the files behind the links, and your configs break
until it's undone.

To work on `main` or another machine's branch, use a worktree outside the live
checkout:

```bash
cd <live checkout>
git worktree add ../fleet-main main     # edit and commit in ../fleet-main
git worktree remove ../fleet-main
rig sync                                # bring main into this machine
```

`rig apply` installs a git `post-checkout` hook in the live checkout that warns
straight away if you switch branches there by accident. Worktrees and other
clones stay quiet.

If you move or rename the live checkout, run `rig apply --force` from the new
location to repoint the links.

## Working with an agent

`rig guide` prints a guide written for agents (and handy for people): the
rules, step-by-step recipes for common jobs, how to check the result, and which
steps need your OK first. It ships with rig, so it's always current.

A fleet made with `rig new` also has:

- `AGENTS.md`: tells any agent it's in a rig fleet, to run `rig guide`, and
  the live-checkout rule, plus a "This fleet" section for your own notes
- `CLAUDE.md`: imports `AGENTS.md` for Claude Code
- `.claude/settings.json`: a Claude Code hook that runs `rig hook claude`,
  which **blocks** the risky git commands above in the live checkout before
  they run and points the agent to a worktree

For an existing fleet, copy those files from
[`templates/fleet`](templates/fleet) onto its `main` branch.

## Shell setup

`rig apply` writes `~/.config/rig/env.sh` (`env.ps1` on Windows) with
`RIG_FLEET`, `RIG_MACHINE` and a `RIG_DIR_<NAME>` for each folder. Source it
from your shell config:

```bash
[ -f ~/.config/rig/env.sh ] && . ~/.config/rig/env.sh
```
