# fleet

My machines, one branch each, applied with [rig](https://github.com/bhaveshsooka/rig).

`main` holds only the shared conventions in `rig.toml`. Each machine branch adds
its own `home/`, `packages.toml`, `machine.toml` and `MACHINE.md`.

## Setting up a machine

```bash
git clone <this repo> ~/.rig && cd ~/.rig
git switch <machine-branch>      # or: rig init <branch> [--from <branch>]
rig plan
rig apply        # installs packages first, then puts configs in place
```

## Keep each machine on its own branch

On a machine rig has set up, this folder is the **live checkout**: your config
files are links into it. Switching its branch, stashing, resetting, cleaning or
rebasing changes or removes the files behind those links, and your configs
break until you undo it. (`rig apply` installs a git hook that warns you if
you switch by accident.)

To change `main` or another machine's branch, use a separate worktree:

```bash
git worktree add ../fleet-main main    # edit, commit, push there
git worktree remove ../fleet-main
rig sync                               # back here: bring main into this machine
```

If you move or rename this folder, run `rig apply --force` from its new
location to repoint the links.

## Never in this repo

Secrets, and anything you wouldn't want leaked. Keep those in untracked files
listed under `[local]` in `machine.toml`.
