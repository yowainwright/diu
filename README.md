# DIU .oO(...)

[![Codecov](https://codecov.io/gh/yowainwright/diu/branch/main/graph/badge.svg)](https://codecov.io/gh/yowainwright/diu)

DIU, Do I Use, is a macOS CLI that tracks global development tool usage in zsh.

## Quick Start

<!-- setup workflow and shell integration from setupProject and installZshShellIntegration -->
```bash
brew install yowainwright/tap/diu
diu setup
```

Run `diu setup` once after installation to enable zsh tracking and start DIU at login.
Open a new zsh terminal to start tracking, or restart the current shell:

```sh
exec zsh -l
```

Subsequent zsh terminals load tracking automatically. Supports Apple Silicon and Intel Macs.

Run `diu` to browse installed packages. Use `diu --help` for command help.

## Why was this built?

We install a lot of tools on a macs every day. But, do we use them? DUI aims to provide a dead simple way to know what we've installed and used  on our macs. 

## Commands

<!-- public commands and subcommands from rootApplicationCommands and internal/dx.Command.handleBuiltIn -->

### `diu setup`

```sh
diu setup
```

Run once after installation to enable zsh tracking and start DIU at login.

Final success output:

```text
[ok] DIU setup completed
Open a new zsh terminal to start tracking, or run:
  exec zsh -l
```

Example `.zshrc` change, using `/Users/you` as the home directory:

```diff
--- ~/.zshrc
+++ ~/.zshrc after diu setup
@@
+# >>> DIU shell integration >>>
+source '/Users/you/.local/share/diu/shell-integration.zsh'
+# <<< DIU shell integration <<<
```

### `diu check`

```sh
diu check --tool homebrew --limit 2
```

```text
1    homebrew        bat                                 18 uses    2026-10-12
2    homebrew        ripgrep                             0 uses     never
```

```sh
diu check --tool homebrew --limit 2 --format csv
```

```csv
tool,name,version,usage_count,last_used,path
homebrew,bat,0.24.0,18,2026-10-12,/opt/homebrew/bin/bat
homebrew,ripgrep,14.1.1,0,never,/opt/homebrew/bin/ripgrep
```

### `diu packages`

```sh
diu packages --tool homebrew
```

```text
Tracked Packages


homebrew
  bat (0.24.0) - used 18 times, last: 2026-10-12
  ripgrep (14.1.1) - used 0 times, last: never
```

```sh
diu packages --unused 90d
```

```text
Tracked Packages


npm
  eslint (9.0.0) - used 7 times, last: 2026-06-20

homebrew
  ripgrep (14.1.1) - used 0 times, last: never
```

### `diu query`

```sh
diu query --limit 2
```

```text
Execution History

2026-10-12 10:30:00 [homebrew] bat
  Packages: bat

2026-06-20 09:15:00 [npm] eslint
  Packages: eslint
```

```sh
diu query --package bat --last 180d --limit 2
```

```text
Execution History

2026-10-12 10:30:00 [homebrew] bat
  Packages: bat

2026-05-01 12:00:00 [homebrew] bat
  Packages: bat
```

### `diu stats`

```sh
diu stats --top 2
```

```text
DIU Statistics

Total executions: 25

Tool usage:
  homebrew: 18
  npm: 7

Top 2 packages:
  1. bat (homebrew) - used 18 times
  2. eslint (npm) - used 7 times
```

```sh
diu stats --daily --top 0
```

```text
DIU Statistics (Last 24 Hours)

Total executions: 4

Tool usage:
  homebrew: 3
  npm: 1
```

```sh
diu stats --weekly --top 0
```

```text
DIU Statistics (Last 7 Days)

Total executions: 12

Tool usage:
  homebrew: 8
  npm: 4
```

### `diu manage`

Bare `diu` and `diu manage` open the same package browser in an interactive terminal.

**All directories** is the default. Run `diu --cwd` or `diu -c` to see what diu recorded here and in subdirectories. Both flags work with `diu manage`. For zsh commands, diu saves the directory you were in when you entered the command.

| Key | Behavior |
| --- | --- |
| ↑ / ↓ | Select a package |
| Page Up / Page Down | Move by one visible page (`p` / `n` also work) |
| Enter | Show the selected package's details |
| / | Filter as you type. Backspace widens the results. Esc restores the previous view. |
| u | Open the uninstall dialog for the highlighted package |
| q | Quit |

While typing a filter, press Enter to open the first match or ↓ to focus it. Use ↑/↓ to select a different match. For example, type `/curl`, press ↓, then `u`. In the `[y/N]` dialog, press `y` to uninstall or `n`, Enter, or Esc to cancel. The same shortcut works in package details. `diu check` opens the browser in read-only mode.

A global package with `0` recorded uses is still installed. Press `y` on **Uninstall global jiti (bun)?** to remove Bun’s copy, then run `type -a jiti` to see any other copies on your PATH.

The list fits the terminal height and width. Resizing keeps the selected package in view. In iTerm2, ⌘-click `↗` beside a description to open the project’s website.

`recorded` counts the uses diu picked up for that copy. `No record` means diu has no last-seen date. `Global` marks a verified global npm, pnpm, or Bun install. `—` means the scope is unknown. An npm script can run its own copy outside the zsh hook.

Press Enter to see the wrapped description and install path.

The browser requires terminal input and stderr, with `CI` unset and `TERM` other than `dumb`.
Outside an interactive terminal, bare `diu` prints usage; explicit `diu manage` retains its table output.

Package details show what a tool needs and which installed tools need it. For example, if Homebrew reports that `jq` needs `oniguruma`, diu blocks removing `oniguruma`. Removing `jq` leaves `oniguruma` installed. “Unknown” means the manager did not provide a dependency list. “None reported” means it returned an empty list.

diu checks again before removal, including tools outside the search results. If the installation changed, run `diu scan` again. If diu cannot check every dependent, the browser shows a warning. If the warning changes, the dialog asks for confirmation again. Only the browser can confirm an incomplete check. Both `--yes` and `--dry-run` stop without printing a runnable command in that case. Scripts and projects outside the inventory may still use the tool.

```sh
diu manage --uninstall ripgrep --tool homebrew --dry-run
```

```text
HOMEBREW_NO_AUTOREMOVE=1 brew uninstall ripgrep
```

```sh
diu manage --uninstall ripgrep --tool homebrew --yes
```

Final success output:

```text
[ok] ripgrep uninstalled
```

### `diu scan`

```sh
diu scan
```

Refresh the installed package list.

Example success output:

```text
[ok] 3 packages scanned
```

### `diu status`

```sh
diu status
```

Show tracking status, usage counts, and local paths.

Example output:

```text
DIU Status

FIELD                VALUE
Daemon               running
Storage health       ready
Executions           25
Tracked packages     3
Last recorded        2026-10-12 03:30:00 PDT
Last tool            homebrew
Last location        none
Fallback contention  none
Storage manifest     ~/.local/share/diu/executions.json
Execution history    ~/.local/share/diu/executions.ndjson
Logs                 ~/.local/share/diu/diu.log
```

### `diu diagnostics`

```sh
diu diagnostics --output ~/diu-report.json
```

```text
[ok] Diagnostic report written to /Users/you/diu-report.json
```

### `diu backup`

```sh
diu backup
```

Back up your package list and usage history.

Success output:

```text
[ok] Backup created
```

### `diu cleanup`

```sh
diu cleanup
```

Trim usage history using your configured retention and storage limits.

Success output:

```text
[ok] Cleanup completed
```

### `diu daemon`

```sh
diu daemon start
```

```text
[ok] DIU daemon started
```

```sh
diu daemon status
```

```text
DIU daemon is running
  PID: 12345
```

```sh
diu daemon restart
```

```text
[ok] DIU daemon stopped
[ok] DIU daemon started
```

```sh
diu daemon stop
```

```text
[ok] DIU daemon stopped
```

### `diu config`

```sh
diu config get storage.max_executions
```

```text
50000
```

```sh
diu config set storage.max_executions 10000
```

```text
[ok] Configuration updated
```

```sh
diu config list
```

Storage excerpt:

```json
{
  "storage": {
    "retention_days": 365,
    "max_executions": 10000,
    "max_storage_bytes": 10485760,
    "max_backups": 7
  }
}
```

Restart the daemon to apply changes.

### `diu uninstall`

```sh
diu uninstall
```

Disable tracking and startup at login. Keep your configuration and history.

Final success output:

```text
[ok] DIU setup removed; configuration and usage data preserved
```

Example `.zshrc` change:

```diff
--- ~/.zshrc
+++ ~/.zshrc after diu uninstall
@@
-# >>> DIU shell integration >>>
-source '/Users/you/.local/share/diu/shell-integration.zsh'
-# <<< DIU shell integration <<<
```

### `diu help`

```sh
diu help query
```

```text
Query execution history

Usage: diu query

Flags:
  -t, --tool             Filter by tool (brew, npm, go, etc.)
  -p, --package          Filter by package name
  -l, --last             Show executions in last duration (e.g., 24h, 7d)
  -n, --limit            Limit number of results
  -f, --format           Output format (table, json, csv)
```

```sh
diu backup --help
```

```text
Create manual backup

Usage: diu backup
```

### `diu --version`

```sh
diu --version
```

Show the installed version and build information.

Output format:

```text
diu <version> (commit <commit>, built <date>)
```

<!-- supported package managers from defaultMonitoringConfig and discoverExecutables -->
## Supported Managers

| Ecosystem | Managers | Inventory |
| --- | --- | --- |
| macOS | homebrew | formulae and casks |
| js | npm, pnpm, Bun | global packages |
| go | go | binaries in `GOBIN` or `GOPATH/bin` |
| rust | cargo | installed CLI crates and their binaries |
| python | pip, uv, pipx | pip packages, uv tools, and pipx applications |
| ruby | rubygems (`gem`) | CLI gems in the active Ruby environment |
| kubectl | krew | plugins installed under `KREW_ROOT` or `~/.krew` |

Krew tracks literal `kubectl <plugin>` commands and direct plugin executables.

For commands submitted in interactive Zsh, diu uses the executable path to credit packages it can identify. Other executables appear with their own path and usage count. For example, a mise-installed `go` can appear alongside a Homebrew `go`. Literal `PATH` overrides work with both `PATH=… command` and `env PATH=… command`. When the path is uncertain, diu records the command name alone. Run `diu scan` after upgrading diu to refresh the shell integration.

RubyGems command tracking supports generated wrappers and direct source links.
Commands exposed through Ruby version-manager shims, such as rbenv, are recorded as generic executable usage.

## Development

See [CONTRIBUTING.md](.github/CONTRIBUTING.md) for development commands and [internal/AGENTS.md](internal/AGENTS.md) for package file conventions. Unit tests sit beside source.

<details>
<summary>Code layout and internal flows</summary>

### CLI

```text
cmd/diu/
├── main.go         Entry point and commands
├── cli.go          Shared flags, output, terminal input
├── cli_darwin.go   macOS input readiness
├── cli_linux.go    Linux input readiness
├── config.go       Settings
├── daemon.go       Daemon control and login service
├── diagnostics.go  Diagnostic reports
├── executables.go  Tool discovery
├── inventory.go    Installed package scans
├── packages.go     Usage browser and uninstall
├── query.go        History and statistics
├── setup.go        Setup, uninstall, backup, cleanup
├── shell.go        Zsh integration
├── status.go       Tracking status
└── record/         Background recording
```

The browser in [packages.go](cmd/diu/packages.go) uses terminal input from [cli.go](cmd/diu/cli.go). It saves terminal settings through system `stty`, reads keys after checking input readiness, and redraws in the alternate screen. The uninstall dialog stays in that screen. The browser restores terminal settings before running the package manager and on exit or handled interruption.

### Internal packages

```text
internal/
├── core/           Configuration and record types
├── daemon/         Events, sockets, HTTP API, scheduled work
├── dx/             Commands, terminal UI, process runner
├── helpers/        Collections, line parsing, cancellable waits
├── monitors/       Package inventory and command parsing
├── observability/  Logs and redaction
├── safefs/         File access and atomic writes
└── storage/        Inventory, history, backups
```

### Setup flow

```mermaid
sequenceDiagram
    actor User
    participant CLI as diu setup
    participant Managers as internal/monitors
    participant Store as internal/storage
    participant Hook as shell-integration.zsh
    participant Zsh as ~/.zshrc
    participant Login as macOS launchd
    User->>CLI: Enable tracking
    CLI->>CLI: Stop existing daemon
    CLI->>Managers: Read installed packages
    Managers-->>CLI: Inventory
    CLI->>Store: Save inventory
    CLI->>Hook: Write zsh integration
    CLI->>Zsh: Add integration source line
    CLI->>Login: Install and start daemon
```

[cmd/diu/daemon.go](cmd/diu/daemon.go) manages the daemon process; [internal/daemon](internal/daemon) runs it.

### Recording flow

```mermaid
sequenceDiagram
    participant Zsh as Interactive zsh
    participant Recorder as cmd/diu/record
    participant Daemon as internal/daemon
    participant Store as internal/storage
    participant CLI as CLI queries
    Zsh->>Recorder: Launch attempt
    Recorder->>Daemon: Send event over Unix socket
    alt Send succeeds
        Daemon->>Store: Save accepted events and update usage
    else Send fails
        Recorder->>Store: Save event and update usage
    end
    CLI->>Store: Query usage
    Store-->>CLI: Results
```

Recording is best effort.

</details>

## License

[MIT](./LICENSE)

## Author

Jeffry Wainwright ([@yowainwright](https://github.com/yowainwright))
