# rig

Set up your machines from a **fleet**: a private git repo with one branch per
machine, holding that machine's dotfiles and package lists. rig is only the
tool; your setup lives in your own fleet.

- **One branch per machine.** A Windows laptop never sees a Linux box's files.
- **Plan, then apply.** `rig plan` shows every change before anything happens.
- **Safe on machines already in use.** rig never silently overwrites a file,
  and backs up anything it replaces.
- **Your conventions.** Branch names and folder locations are set in your fleet.

## Install

Download the archive for your platform from the
[releases page](https://github.com/bhaveshsooka/rig/releases) (Linux x86-64 and
arm64, Windows; SHA-256 sums in `checksums.txt`), unpack it and put `rig` on
your `PATH`. Or build it with Go 1.26 or newer:

```bash
go install github.com/bhaveshsooka/rig@latest
```

rig also needs git.

Once a day, rig asks GitHub whether there's a newer release and, if there is,
says so after the command, with how to upgrade. It only does this in a
terminal, the request carries nothing but rig's version, and it never slows
rig down or fails it. Set `RIG_NO_UPDATE_CHECK=1` to turn it off.

## Quick start

Start a fleet, then capture the machine you're on:

```bash
rig new ~/fleet && cd ~/fleet     # edit rig.toml, then push to a PRIVATE remote
rig init home-desktop-arch        # this machine's branch: {context}-{hostname}-{os}
rig add ~/.zshrc ~/.config/nvim   # move files into the fleet and link them back
rig save "Add zsh and nvim"       # scan for secrets, commit, push
```

On another machine, or after a reinstall:

```bash
git clone <your fleet> ~/.rig && cd ~/.rig
git switch home-laptop-arch       # or: rig init <branch> --from <similar machine>
rig plan                          # see what would change
rig apply                         # install packages, then put config files in place
```

## How it works

```
main                    shared by every machine
  rig.toml              your conventions: naming, folders, ignore list
<machine branch>        one per machine
  home/                 mirrors your home folder: home/.zshrc is ~/.zshrc
  machine.toml          this machine's settings
  packages.toml         packages to install
  MACHINE.md            notes about the machine
```

`main` and the machine branches never share files, so merging main into a
machine (`rig sync`) can't conflict. A branch name must include the machine's
hostname, which stops rig applying one machine's setup to another.

Each file is applied in one of four modes. Files are linked unless `[files]`
in `machine.toml` lists them under another mode:

| Mode | What rig does | Use it for |
|---|---|---|
| `link` (default) | Symlinks the file to the fleet's copy, so your edits land in the repo | Files only you edit |
| `append` | Manages a marked block in your file and leaves the rest alone | Files other programs also write, like shell rc files |
| `print` | Shows the snippet for you to add yourself | Files where appending isn't safe, like JSON |
| `seed` | Copies the file into place once, then leaves it to the app | An app's starting state, like saved sessions or settings the app rewrites itself |

If your file differs from the fleet's, `rig plan` flags it and `rig apply`
leaves it alone. `rig plan --diff` shows how they differ. Keep yours with
`rig add --force <path>`, or take the fleet's with `rig apply --force`. Anything rig replaces is backed up to
`~/.local/state/rig/backups/` first. On Windows, rig copies files instead of
linking them, because symlinks need admin rights there.

## Configuration

**`rig.toml`**, on `main`:

```toml
ignore = ["*.bak*", "*.log"]          # skipped when rig add adds a folder

[naming]
branch = "{context}-{host}-{os}"      # {host} must be the hostname
contexts = ["home", "work"]

[dirs]                                # created on every machine, exported as RIG_DIR_<NAME>
projects = "~/projects"
secrets = "~/secrets"
```

**`machine.toml`**, on a machine branch. Everything is optional and overrides
`rig.toml`:

```toml
shell = "zsh"                         # installed before any other package, then made the login shell
services = ["backup.timer"]           # systemd user units rig apply enables and starts

[files]                               # files that aren't linked; a folder means everything in it
append = [".zshrc"]
seed = [".config/herdr/session.json"]

[local]                               # untracked files rig links into place
".ssh/config.local" = "$RIG_DIR_SECRETS/ssh-config.local"

[apps.neovim]                         # rig install neovim: package and setup; rig apply: files
files = [".config/nvim"]              # default: .config/<app>
setup = ["nvim --headless '+Lazy! sync' +qa"]
```

The `shell` (allowed in `rig.toml` too, for every machine) must be listed in
`packages.toml` under its own name. rig installs it alone, before any other
package or setup, so setups that need it can count on it; `rig apply` then
makes it the login shell. Keeping its rc file right is up to you.

Setup commands run once per machine: `rig install` (and so `rig apply`) runs any that haven't run
here yet, or have changed since, even for an app that came with the OS. rig
remembers each one in its state, and `rig plan` lists the ones still to run.
Write them so running them again does no harm.

**`packages.toml`**: lists for `pacman`, `aur` (via yay or paru), `apt`,
`flatpak` and `winget`. Lists for managers a machine doesn't have are skipped.

```toml
pacman = ["git", "neovim", "zsh"]
aur = ["visual-studio-code-bin"]
```

Paths can use `~` and environment variables, including rig's own
`$RIG_MACHINE`, `$RIG_FLEET` and `$RIG_DIR_<NAME>`. `rig apply` writes those to
`~/.config/rig/env.sh` (`env.ps1` on Windows) for your shell config to source:

```bash
[ -f ~/.config/rig/env.sh ] && . ~/.config/rig/env.sh
```

## Commands

```
rig new <folder>                      start a new fleet repo
rig init <branch> [--from <branch>]   create a machine branch
rig plan [--diff]                     show what install and apply would change
rig install [<app>...]                install missing packages and run pending setups, or just these apps
rig apply [--force]                   install, then put config files in place, create folders, set the shell, start services
rig status                            fleet git state and drift
rig add <path>... [--force]           move files into the fleet and link them back (seed files: copy)
rig save "message" [--no-scan]        scan for secrets, commit, push
rig sync                              pull (fast-forward only), then merge main into this machine
rig guide                             how to work in a fleet safely (for you or your agent)
rig version                           print the version
```

`apply`, `install` and `add` refuse to run on a branch named for another
machine. `--ignore-host` overrides that. Run in a live checkout, `rig init`
creates the new branch in a worktree beside it, so this machine's configs stay
put.

## Secrets

Never commit secrets. Keep them in untracked files somewhere you back up, list
them under `[local]`, and include them from a tracked config (for example
`Include config.local` in `~/.ssh/config`). `rig apply` links them into place,
and `rig plan` tells you if one is missing. As a safety net, `rig save` scans
each commit for keys, tokens and passwords and refuses to commit if it finds
any.

## Don't switch branches in the live checkout

Once a machine is set up, its config files are links into the fleet folder, so
whatever is checked out there *is* the machine's config. Switching branch,
stashing, resetting, cleaning or rebasing there breaks your configs until it's
undone. Work on other branches in a worktree instead:

```bash
git worktree add ../fleet-main main   # edit and commit there
git worktree remove ../fleet-main
rig sync                              # bring main into this machine
```

For the same reason, `rig sync` and `rig save` only fast-forward: if this
machine and the remote have both changed, they stop and show you how to combine
them in a worktree. `rig apply` installs a git hook that warns you if you switch
branches by accident. If you move the fleet folder, run `rig apply --force` from
its new location.

## Working with an agent

`rig guide` prints the rules and recipes for working in a fleet, written for
agents. A fleet made with `rig new` has an `AGENTS.md` that points to it, plus
a Claude Code hook that blocks the risky git commands above. For an older
fleet, copy those files from [`templates/fleet`](templates/fleet).

## Versions and releases

rig is pre-1.0, so the fleet format may still change between releases. Each
release's notes say what changed. `main` always matches the latest release;
work happens on release and feature branches, as described in
[CONTRIBUTING.md](CONTRIBUTING.md).
