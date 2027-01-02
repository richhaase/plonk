# Plonk Reference

Complete CLI and configuration reference.

## Migration Notes

- **v0.34**: `track` and `untrack` are removed. Use `add manager:package` (install if missing, then track) and `rm manager:package` (untrack). `rm -f` also uninstalls packages or deletes deployed files.
- **v0.33**: `status` shows actionable items by default; use `--all` for the complete inventory.
- **v0.31**: Templates support macOS Keychain directives (`{{keychain:service/account}}`) and mask Keychain-derived values in `plonk diff`.
- **v0.30**: `dotfiles.rules` can set an explicit deploy mode, such as `"0600"`, for an individual dotfile.
- **v0.27**: Mutating commands (`add`, `rm`, `config edit`) auto-commit by default. Disable with `git.auto_commit: false` in `plonk.yaml`.
- **v0.27**: `plonk push` and `plonk pull` synchronize your dotfiles repository.
- `install`, `uninstall`, and `upgrade` were removed in v0.26; package operations use `add`, `rm`, and `apply`.
- Supported package managers: `brew`, `cargo`, `go`, `pnpm`, `uv`.
- Lock files use `version: 3`; older v2 files are read in memory by inspection and apply, and migrate on the next package `add` or `rm` mutation. Dry runs never persist a migration.

## Output conventions

Actions use compact, labeled results (`added`, `installed`, `would update`,
`failed`) with explanations on the following line. Inventories align the state
before each package or dotfile; package identities include their manager.
`doctor` and clone setup group related checks and steps. Healthy `status` output
confirms that managed items are in sync without listing them.

Color reinforces the text labels when the output stream supports it: green for
completed actions, amber for missing or drifted items and warnings, red for
failures, and blue for information and dry-run plans. Paths stay uncolored.
`NO_COLOR=1` and `TERM=dumb` disable color. Redirected output is plain text;
progress uses stderr and detects its terminal support independently of stdout.
Configuration output remains YAML, and `diff` retains the configured diff
tool's native output.

## Commands

### plonk add

Copy files from `$HOME` into `$PLONK_DIR`, stripping the leading dot. For
`manager:package`, track an installed package or install it first if missing.
Installation failures are not added to the lock file. Already tracked packages
are checked and installed if missing.

```bash
plonk add ~/.vimrc brew:ripgrep  # Files and packages may be mixed
plonk add cargo:bat             # Install if missing, then track
plonk add --dry-run uv:ruff     # Preview without installing or tracking
plonk add -y                   # Sync drifted files back to $PLONK_DIR
```

Recursive adds check every file before copying. Relative file symlinks must stay
inside the selected directory. A link to another part of `$HOME` stops the add,
including in dry runs. An explicitly named file can still be a relative symlink
within `$HOME`.

Hard-linked source files are rejected because their other names can alias rendered secrets or configuration files; use an independent copy when needed. A template-owned target, including a relative symlink to it, is rejected; edit its template instead. The configuration directory and aliases into it are excluded from recursive adds, even when adding `~/.config`. Existing self-copies cannot deploy back into `$PLONK_DIR`.

`--sync-drifted` (`-y`) copies content drift only; configured permission drift is corrected with `apply`. It accepts no file or package arguments. Use explicit file
paths (`./` or `/`) to disambiguate filenames containing a colon. Explicit `./` and `../` paths are relative to the current directory and must identify dotfiles under `$HOME`.

### plonk rm

Remove dotfile sources or package entries from management. By default, deployed
files and installed packages are kept. `--force` (`-f`) also deletes the deployed
file or uninstalls the package before removing it from management. A failed
removal stays managed. Unmanaged items are skipped, including with `-f`.

```bash
plonk rm ~/.vimrc brew:ripgrep          # Keep deployed/installed items
plonk rm -f ~/.vimrc brew:ripgrep       # Delete/uninstall and stop managing
plonk rm --dry-run -f go:golang.org/x/tools/gopls
```

Explicit `./` and `../` paths are relative to the current directory. Bare managed names remain home-relative shorthand. Dry-run output shows the resolved source and deployed target.

Forced file removal accepts individual files, including template targets; it does
not recursively delete directories. An already absent deployed file or package
can still be removed from management. Plain package removal also accepts legacy
manager names in old lock files; forced removal requires a supported manager.
Forced file removal protects Plonk control files even when a template maps to
one of those files.

Go removal deletes the binary in `GOBIN` or the first `GOPATH` entry's `bin`
directory (default `~/go/bin`) after verifying that its build metadata matches
the requested import path. Import paths ending in a major version such as `/v2`
use the preceding component as the executable name, matching Go. It leaves
downloaded modules and caches intact.
A failed or canceled package inventory check leaves the package tracked; absence must be established before skipping an uninstall.
Other managers use their normal uninstall commands; `-f` does not bypass the
manager's dependency checks or request extra cleanup.

### plonk apply

Install missing packages and deploy missing/drifted dotfiles.

Deployment and `rm --force` reject symbolic links in parent directories below
`$HOME`, even when the link points elsewhere inside `$HOME`. For a symlink at
the final filename, removal unlinks the link itself and leaves its target alone.

Packages are processed one manager at a time in alphabetical order (`brew`, `cargo`, `go`, `pnpm`, `uv`). Each manager finishes its installations before the next is checked, so a tracked package such as `brew:pnpm` can make `pnpm` available for packages in the same run, provided it becomes available on the current `PATH`. Dry-run only checks the current environment; a manager that would be installed is still reported as unavailable.

```bash
plonk apply [options] [files...]
```

**Options:**
- `--dry-run, -n` - Preview changes
- `--packages` - Packages only
- `--dotfiles` - Dotfiles only

```bash
plonk apply                    # Everything
plonk apply --packages         # Packages only
plonk apply ~/.vimrc           # Specific dotfile
```

### plonk status

Show remote sync status and actionable items: missing packages or dotfiles, drifted dotfiles, and errors. Healthy items and summary counts are hidden by default.

```bash
plonk status
plonk st                       # Alias
plonk status --all              # Include healthy items and summary counts
plonk status -a                 # Short form of --all
```

**States:**
- `managed` - Tracked and present
- `missing` - Tracked but not present
- `drifted` - Deployed contents or explicitly configured permissions differ
- `error` - The item could not be checked

### plonk packages

Show all tracked packages, including healthy items, and remote sync status.

```bash
plonk packages
plonk p                        # Alias
```

### plonk dotfiles

Show all managed dotfiles, including healthy items, and remote sync status.

```bash
plonk dotfiles
plonk d                        # Alias
```

### plonk diff

Show differences for drifted dotfiles.

For Git-backed configurations, Plonk skips existing home files until you approve
their mappings locally. This also applies to existing installations on upgrade.
Review the source and target first. Use `plonk diff --approve ~/.zshrc` to allow
inspection of that one mapping without overwriting either file. Approvals are
local to the configuration directory and include the resolved target path.

A local `add` or successful deployment also records approval. Running `apply`
can replace the existing file. Use `--dry-run` to preview changes. Ignore rules
also match translated home paths, including the leading dot.

```bash
plonk diff                     # All drifted
plonk diff ~/.zshrc            # Specific file
plonk diff --public-env EMAIL  # Show one explicitly public environment value
```

Uses a built-in unified diff renderer. Enforced permission changes are shown separately, including when contents match. Plonk masks environment and Keychain values by default. Use `--public-env NAME` to show a public environment value on the source side for one invocation. The deployed side stays hidden because it may contain older credentials or local edits.

### plonk clone

Clone into `$PLONK_DIR` and apply. An existing directory is not overwritten.
Install required package managers beforehand; clone reports unavailable managers
and applies what it can.

```bash
plonk clone <repo>
plonk clone user/dotfiles              # GitHub shorthand
plonk clone https://github.com/u/r.git # Full URL
plonk clone --dry-run user/dotfiles    # Preview
```

### plonk push

Push committed changes to the remote.

```bash
plonk push
```

- Warns if there are uncommitted changes in the working tree
- Requires a configured remote

### plonk pull

Pull remote changes into your plonk directory.

```bash
plonk pull [options]
```

**Options:**
- `--apply, -a` - Run `plonk apply` after pulling

If there are uncommitted local changes and `auto_commit` is enabled, they are committed first. If `auto_commit` is disabled and there are uncommitted changes, the pull is refused.

```bash
plonk pull                    # Pull remote changes
plonk pull --apply            # Pull and apply
```

### plonk doctor

Check system health.

```bash
plonk doctor
```

Checks the config directory, permissions, package managers and template variables.
For a missing Keychain item, `doctor` displays the service and account separately.
Verify both names and use Keychain Access to add the item. Plonk never inserts
those names into a suggested shell command.

### plonk config

View and edit configuration.

```bash
plonk config show              # View current config
plonk config edit              # Edit, validate, and save non-default settings
```

### plonk completion

Generate shell completions.

```bash
plonk completion bash
plonk completion zsh
plonk completion fish
plonk completion powershell
```

## Package Managers

| Manager | Prefix | Install Command |
|---------|--------|-----------------|
| Homebrew | `brew:` | `brew install <pkg>` |
| Cargo | `cargo:` | `cargo install <pkg>` |
| Go | `go:` | `go install -- <pkg>@latest` |
| PNPM | `pnpm:` | `pnpm add -g <pkg>` |
| UV | `uv:` | `uv tool install <pkg>` |

Plonk tracks one executable per Go entry. Use a full command import path, such as
`go:golang.org/x/tools/cmd/stringer`. An explicit version replaces `@latest`.
Go patterns such as `go:example.com/tools/cmd/...` are unsupported. To migrate
an existing pattern, run `plonk rm go:example.com/tools/cmd/...` to untrack it
without uninstalling anything, then use `plonk add` for each command you want.

## Configuration

Configuration file: `$PLONK_DIR/plonk.yaml` (default: `~/.config/plonk/plonk.yaml`)

Repository control files must be regular files directly in `$PLONK_DIR`.
Plonk rejects symlinks for `plonk.yaml`, `plonk.lock` and `.plonk.mutlock`.
The configuration is limited to 1 MiB and the package lock file to 16 MiB.
Replace linked files with independent copies before using them.

All settings are optional. A missing configuration uses defaults. An invalid or unreadable existing configuration blocks add, rm, apply, clone setup, pull, and auto-commit instead of discarding configured safeguards. `doctor`, `config show`, and `config edit` remain available for diagnosis and repair.

### Settings

```yaml
# Git integration
git:
  auto_commit: true        # Auto-commit after mutations (default: true)

# Timeouts (seconds)
operation_timeout: 300     # Doctor health checks
dotfile_timeout: 60        # Dotfile apply context
# Note: package installs use a fixed 10-minute per-package timeout.

# Files to ignore
ignore_patterns:
  - "*.swp"
  - "*.tmp"
  - ".DS_Store"
  - ".git"

# Per-dotfile deploy permissions (optional)
dotfiles:
  rules:
    - name: "pi/agent/auth.json.tmpl"   # Source path relative to $PLONK_DIR
      mode: "0600"                       # Octal permissions for the deployed file
```

#### Per-dotfile deploy mode (`dotfiles.rules`)

Optionally assign explicit permissions to specific dotfiles on deploy, overriding
the source/git file permissions. Files rendered from recognized environment or
Keychain directives are always capped at `0600`, so a repository rule cannot
grant group or world access. A rule may still select a stricter mode such as
`0400`.

- `name` - Dotfile source path relative to `$PLONK_DIR` (e.g. `pi/agent/auth.json.tmpl`). Required.
- `mode` - Octal file permissions applied during deployment. Must be in the range `0000`-`0777` (digits `0`-`7` only). Invalid values produce a configuration validation error.

`plonk apply` updates a target whose permissions differ from its effective mode,
even when its contents already match. This includes explicit rules and the
automatic `0600` cap for rendered values, including selective apply. `--dry-run`
reports the update without changing the target contents or permissions.

For ordinary files and templates without directives, a missing mode rule retains
the source permissions and permission-only changes do not trigger an update.

### Environment Variables

| Variable | Purpose |
|----------|---------|
| `PLONK_DIR` | Config directory (default: `~/.config/plonk`) |
| `VISUAL` | Editor for `config edit` |
| `EDITOR` | Fallback editor |
| `NO_COLOR` | Disable colored output when nonempty |
| `TERM` | `dumb` disables colored output |

### Defaults and tool commands

Missing settings use built-in defaults. Nonempty `ignore_patterns` replaces the
default list; `plonk config show` displays the effective configuration.
`default_manager` (default `brew`), `expand_directories` (default `[.config]`), and
`dotfiles.unmanaged_filters` are retained configuration fields, but do not control
current tracking or file discovery. Tracking always requires `manager:package`.

The editor is selected from `VISUAL`, then `EDITOR`, then `vim`. Editor commands
are split on whitespace, without shell expansion or quoting. Diffs are rendered
in-process; synchronized configuration cannot select an executable. Legacy
`diff_tool` settings are ignored and can be removed. When either side contains
binary data or terminal controls, Plonk reports that the files differ without
printing their contents.

## Templates

Dotfiles with a `.tmpl` extension are rendered before deployment. A template may use an environment variable or, on macOS, a generic-password item from Keychain.

### Syntax

#### Environment variables

Legacy `{{VAR_NAME}}` and explicit `{{env:VAR_NAME}}` both resolve environment variables:

```ini
# gitconfig.tmpl
[user]
    email = {{EMAIL}}
    name = {{env:GIT_USER_NAME}}
```

#### macOS Keychain secrets

Use `{{keychain:service/account}}` for a generic-password item. If `/account` is omitted, Plonk uses the current macOS username as the account.

For `pi/agent/auth.json.tmpl`:

```json
{
  "openrouter": {
    "type": "api_key",
    "key": "{{keychain:plonk/openrouter}}"
  }
}
```

Create the item interactively so its value is not exposed through shell history or a command argument:

```bash
security add-generic-password -s plonk -a openrouter -w
```

Plonk reads Keychain items; it never stores or changes them.

### How It Works

1. Place a `.tmpl` file in `$PLONK_DIR` (e.g., `gitconfig.tmpl`)
2. On `plonk apply`, Plonk resolves each directive in memory
3. The rendered output is deployed to `$HOME` with `.tmpl` stripped (e.g., `~/.gitconfig`)
4. Plonk caps output containing a recognized directive at mode `0600`; a rule may make it stricter

### Behavior and Security

- Missing, locked, inaccessible, malformed, or unavailable providers fail the affected apply without printing a secret value.
- Rendered environment and Keychain values are owner-only on disk, even when repository permissions are broader.
- `plonk doctor` checks directives and reports their locator plus a provider-specific remediation hint; it never reports a resolved value.
- A plain file and a `.tmpl` file must not target the same destination (e.g., `gitconfig` and `gitconfig.tmpl` cannot coexist).
- `plonk status` compares rendered content in memory.
- `plonk diff` treats environment and Keychain directives as secret by default, masks their source values, and replaces the entire deployed side with `[REDACTED_SECRET]` before rendering the diff in memory. This deliberately hides deployed non-secret context too, because edited layouts and rotated secrets cannot be mapped safely back to template positions. Use `--public-env NAME` to allowlist a genuinely public environment variable for the current invocation.
- `plonk rm gitconfig` recognizes and removes the `gitconfig.tmpl` source file.
- Keychain directives are supported only on macOS. On other operating systems Plonk reports the provider as unavailable.

### Limitations (By Design)

- No conditionals, loops, or template functions
- No default/fallback values
- No Keychain writes from Plonk
- No Linux Secret Service or Windows Credential Manager provider yet

## Lock File

`plonk.lock` is auto-managed. Format:

```yaml
version: 3
packages:
  brew:
    - fd
    - ripgrep
  cargo:
    - bat
  go:
    - golang.org/x/tools/gopls
```

Lock-file mutations (package add/rm) are serialized across concurrent plonk processes with an advisory file lock, and the lock file is written atomically via a unique same-directory temporary file.

## Exit Codes

- `0` - Command completed; skipped mutations do not count as failures
- `1` - Error: any requested item failed, even if others succeeded (partial failure)

`status`, `packages`, `dotfiles`, and `doctor` may report unhealthy items while
returning `0`; inspect their output for health information.

The mutation failure policy is consistent across all batch commands (`apply`, `add`, `rm`): a non-zero exit means at least one requested mutation did not complete.

SIGINT/SIGTERM cancels the current operation and its child processes (Git and package managers) promptly.

Template-provider failures are reported with a specific cause in the error message: secret not found, provider unavailable, Keychain locked, access denied, or invalid directive syntax.
