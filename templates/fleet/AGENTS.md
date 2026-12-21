# Agent notes

This repo is a **rig fleet**: one git branch per machine, holding that
machine's config files and package lists, applied by
[rig](https://github.com/bhaveshsooka/rig).

**Before changing anything, run `rig guide`** and follow it. It explains how
rig works and how to make changes safely.

## The one rule

On a machine rig has set up, this folder is the **live checkout**: the machine's
config files are links into it. Never run `git switch`, `git checkout <branch>`,
`git stash`, `git reset --hard`, `git clean -f`, `git rebase` or `git bisect`
here. To work on `main` or another machine's branch, use a worktree outside
this folder:

```bash
git worktree add ../<folder> <branch>    # work and commit there
git worktree remove ../<folder>
rig sync                                 # here, if you changed main
```

## This fleet

<!-- Things only this fleet's owner knows: what each context means, where
     local (untracked) files are kept, exceptions to the rules. -->
