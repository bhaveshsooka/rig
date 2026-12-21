# Contributing to rig

How work moves through this repository. For using rig see
[README.md](README.md).

## The rule that matters

**`main` is what's released, and it only moves forward.**

People install rig from tags (`go install ...@latest` and the release
archives), but they read the README and `rig guide` on `main`. If `main` gets
ahead of the latest release, the docs describe features the installed rig
doesn't have. So nothing lands on `main` except a finished release, and a
ruleset refuses force pushes, deletions and direct pushes, with no bypass
actors. An agent working here authenticates as the owner, so a bypass for the
owner would be a bypass for everything.

## Branching

```
main ─────────────────────────────────●───────────  releases, tagged vX.Y.Z
                                     ╱
release/0.2.0 ──●────────●──────────●─────────────  one branch per version
               ╱        ╱          ╱
feat/services ●        ╱          ╱                 one branch per change
fix/sync ─────────────●          ╱
docs/contributing ──────────────●
```

- **`main`**: finished releases only.
- **`release/X.Y.Z`**: everything going into one version. Cut it from `main`
  when that version's work starts.
- **Work branches**: cut from the release branch and merged back into it
  through a pull request, never into `main` directly. Name them
  `<type>/<slug>` with the commit types below, one change per branch.

`main` and `release/*` require a pull request with CI passing, and refuse force
pushes. Release tags `v*` can't be moved or deleted.

Dependabot opens its pull requests against `main`. Retarget them to the current
release branch before merging.

## Making a change

```bash
git fetch origin
git switch -c feat/my-change origin/release/0.2.0

# ... work ...

gofmt -l .                     # prints nothing when formatting is right
go vet ./... && go test ./...
```

Open the pull request **against the release branch**. CI runs vet, the tests
and govulncheck on every pull request.

To try a change on your own machine, `go install .` puts a development build
in `~/go/bin`; `rig version` then shows a pseudo-version instead of a tag.
`rig plan` is read-only, so it's the safe first thing to run against your
fleet.

## Commit messages

`type: imperative summary`, with `feat`, `fix`, `docs`, `ci` or `chore`.

The body says **why**: the problem, the constraint, the option you rejected.
The diff already says what.

## Code

- **Small and readable.** The standard library plus one TOML parser. A new
  dependency needs a strong reason.
- **Never root.** rig doesn't run as root and doesn't edit system files. Package
  installs and `chsh` run with the terminal attached, so the user sees and
  approves each prompt.
- **Safe on machines already in use.** Plan before apply, never overwrite
  without `--force`, back up anything replaced.
- **Guards fail open.** The git and Claude Code hooks must never block
  unrelated work: anything they can't parse is allowed.
- **Tests for logic.** New behaviour comes with a test in `rig_test.go`; code
  that shells out goes behind a variable a test can replace (see `systemctl`).

## Releasing

Versions follow semver, pre-1.0: a new setting or command is a minor, a fix is
a patch. Call out any change to the fleet format in the pull request, because
the release notes are built from those.

1. Merge every work branch into `release/X.Y.Z` and check CI is green.
2. Draft the release on GitHub: tag `vX.Y.Z` (it doesn't need to exist yet),
   target `main`, and notes written for someone who already knows rig: what
   changed, not what rig is. The "Generate release notes" button is a starting
   point. A draft is invisible to everyone else until it's published.
3. Open a pull request from `release/X.Y.Z` into `main` and merge it with a
   merge commit.
4. Publish, by pushing the tag:
   ```bash
   git switch main && git pull --ff-only
   git tag -a vX.Y.Z -m "rig vX.Y.Z" && git push origin vX.Y.Z
   ```
   The release workflow runs the tests, builds the archives, attaches them to
   the draft and publishes it, so the release appears complete. Pressing
   Publish on the draft works too: it creates the tag on `main`, and the
   workflow attaches the archives a minute or two later. Without a draft, the
   workflow publishes a release with generated notes.
5. Cut the next `release/X.Y.Z` from `main` when work on it starts.

`scripts/build-release.sh vX.Y.Z` builds the same archives locally in `dist/`.
