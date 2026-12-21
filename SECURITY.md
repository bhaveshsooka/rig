# Security

rig applies configuration to your machine and runs your package manager, so
security problems matter. If you find one, please report it privately through
GitHub's [private vulnerability reporting](https://github.com/bhaveshsooka/rig/security/advisories/new)
rather than opening a public issue.

Only the latest release gets fixes while rig is pre-1.0.

## What rig does and doesn't protect

- `rig save` scans changes for common secret formats before committing, but it
  is a safety net, not a guarantee. Keep secrets in untracked `[local]` files.
- Setup commands in `machine.toml` run as shell commands with your user's
  rights. Only apply a fleet you trust: in practice, your own.
- rig never runs anything as root itself. Package installs use `sudo` with your
  terminal attached, so you see and approve each one.
