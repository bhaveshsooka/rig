# rig guide

For you, or the agent working for you, before changing a rig fleet. The README
explains rig for people; this explains how to work in a fleet without breaking
the machine you're on. Full docs: https://github.com/bhaveshsooka/rig

## What rig is

rig sets up machines from a **fleet**: a private git repo with one branch per
machine. Each machine branch has:

- `home/`: files mirrored into the home folder (`home/.zshrc` is `~/.zshrc`)
- `machine.toml`: settings for that machine (file modes, local files, apps, shell)
- `packages.toml`: packages per package manager
- `MACHINE.md`: notes about the machine

`main` holds only what every machine shares: `rig.toml` (naming, folders,
ignore list), the README, `AGENTS.md`, and harness settings. Machine branches
never edit `main`'s files, so `rig sync` (merging main in) can't conflict.

## The live checkout: the rule that matters most

On a machine rig has set up, the fleet folder is the **live checkout**: most
config files in the home folder are symlinks into it. Whatever is checked out
there *is* the machine's config, right now.

**Never run these in the live checkout:**

- `git switch` / `git checkout <branch>`: the configs vanish or become another machine's
- `git stash`: reverts uncommitted config edits on the live machine
- `git reset --hard`, `git clean -f`: throw away or delete live config files
- `git rebase`, `git bisect`: rewrite the files while they run

`git checkout -- <file>` (restoring one file) is fine. So are `git commit`,
`git push`, `git pull --ff-only` and `rig sync`. A plain `git pull` can rebase,
depending on git settings: use `rig sync` instead. `rig sync` and `rig save` only
fast-forward. If this machine and the remote have both changed, they stop and
print the steps to combine them in a worktree; follow those.

**To work on any other branch (main, or another machine), use a worktree
outside the live checkout:**

```bash
git -C <live checkout> worktree add <path outside it> <branch>
# edit and commit in <path>, push if the fleet has a remote
git -C <live checkout> worktree remove <path>
rig sync          # in the live checkout, if you changed main
```

Put worktrees next to the live checkout, not inside it. Remove them when done:
git won't check out a branch anywhere else while a worktree holds it.

rig works on the fleet folder you're standing in, so in a worktree it works on
that branch: `rig save` commits and pushes it (with the secret scan), `rig plan`
warns that the branch isn't this machine's, and `rig apply`, `install` and `add`
refuse to run. That's expected.

Moving or renaming the live checkout also breaks the links. Afterwards, run
`rig apply --force` from its new location.

## Common jobs

Run them from the live checkout unless the job is about another branch.

**Track a config file or folder:** `rig add <path>`. It moves the file into
`home/` and leaves a link. For a folder, it skips `.git` and the `ignore`
patterns in `rig.toml`. Check that nothing unwanted came along (state files,
caches, logs) before saving.

**Choose how a file is applied** (`[files]` in `machine.toml`, e.g.
`append = [".zshrc"]`; anything not listed is linked):

- `link`, the default: only the user edits the file
- `append`: another program also writes it (shell rc files, files an installer
  edits); rig manages a marked block and leaves the rest alone
- `print`: another program rewrites it whole, or appending would break it
  (JSON); rig only shows the snippet
- `seed`: an app's starting state (saved sessions, settings the app rewrites
  itself). rig copies it into place when it's missing and then leaves it to
  the app: later changes are not drift. If the app already made its own, it's
  a conflict until `rig apply --force` seeds over it (backed up). Set the mode
  before `rig add`, which then copies the file instead of linking it; rerun
  `rig add --force <path>` to refresh the fleet's copy

**Secrets and employer or client details** never go in the fleet. Keep the real
file where the user backs things up and list it under `[local]`; rig links it
into place. Tracked configs include it, e.g. `Include config.local` in
`~/.ssh/config`, `[include] path = ~/.config/git/config.local` in git.

**Add a package:** put it in `packages.toml` under the right manager
(`pacman`, `aur`, `apt`, `flatpak`, `winget`), then `rig install`. For one app
(its package and setup commands): `rig install <app>`. Install never touches
config files. `rig apply` does everything, so on a new machine it's the one
command. Its order: dirs and the env file; linked, seeded and `[local]` files
(so setups can use the SSH and git config, e.g. to clone private repos);
install (the shell, packages, setups); then append and print files, which go
into what installers wrote; then the login shell and services. Add an
`[apps.<app>]` entry only if its config isn't at `.config/<app>`, or it needs
setup commands (plugins and so on). Plain `rig install` runs each app's setup
once per machine, and again whenever its commands change, so an app that came
with the OS still gets its plugins; `rig plan` lists setups still to run. Setup
commands must be safe to re-run: guard slow or one-time steps, e.g.
`[ -d ~/.oh-my-zsh ] || <installer>`.

**Run a background service** (systemd user unit): `rig add` the unit file
(`~/.config/systemd/user/<name>.service`) and any script it runs, then list the
unit under `services` in `machine.toml`. `rig apply` enables and starts it.
List only units meant to be enabled: a service started by a timer or path unit
is enabled through that timer or path unit, not itself. To turn one off, take it
out of `services`, then `systemctl --user disable --now <unit>`. systemd also
deletes the link to the unit file when it disables it; the next `rig apply`
puts the link back, without enabling it.

**Save changes:** `rig save "message"`. It scans for secrets before committing.
If it flags something, look at it: move real secrets to a local file. Only
use `--no-scan` when you've confirmed they're false alarms.

**Check your work:** `rig plan` shows what `install` and `apply` would change.
`rig plan --diff` adds how conflicting files differ from the fleet's copies.
`rig status` shows fleet git state and drift. Both are read-only.

**New machine:** `rig init <branch>`, or `rig init <branch> --from <existing>`
to start as a copy of a similar machine. Branch names follow `[naming]` in
`rig.toml`; the `{host}` part must be the new machine's hostname. Run on the
new machine itself (a fresh clone), the checkout switches to the new branch.
Run in a live checkout (preparing a branch for another machine), rig creates the
branch in a worktree next to it instead, and says where; edit and `rig save`
there, then remove the worktree.

## Ask the user first

- before `rig apply --force` (it replaces files; backups go to
  `~/.local/state/rig/backups/`)
- before deleting anything in the home folder or the fleet
- before pushing, or creating remotes
- before changing `rig.toml` on `main`: it affects every machine
- when a file might hold a secret and you aren't sure

## Fleet-specific notes

The fleet's own `AGENTS.md` describes things particular to that fleet: what its
contexts mean, where local files are kept, and any exceptions to the rules.
Read it too.
