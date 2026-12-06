# devpulse

Daily dev activity in one card per person: sessions, prompts and tokens for each coding agent the dev used today (OpenCode, Claude Code, Codex, Gemini CLI), plus git commits, pushes and PRs. Every machine runs the same small binary. Devs send a report; the manager runs the dashboard.

## Quick start

**1. Manager or lead:** run this on the machine that will host the dashboard.

```bash
curl -fsSL https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh | sh
```

Answer **yes** to "Run the team dashboard on this machine?" and add your devs by name. Setup then:
- starts the dashboard and keeps it running after reboots,
- shows the dashboard address and login,
- prints a ready-made setup command for each dev, with their token filled in.

**2. Each dev:** run the command the manager sent you. It looks like this:

```bash
curl -fsSL https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh | sh -s -- -name 'Dev 1' -token <token> -server http://<manager-ip>:7777
```

On Windows (PowerShell):

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.ps1))) -Name 'Dev 1' -Token <token> -Server http://<manager-ip>:7777
```

Setup detects your name, coding agents and repo folders, and finds the dashboard on the office network by itself. It schedules a daily send (weekdays 18:00 by default) and sends a test report. Press Enter to accept each suggested value.

The installer downloads the binary for your OS from the latest GitHub release, checks its SHA-256 checksum, and installs it to `~/.local/bin` (`%LOCALAPPDATA%\devpulse` on Windows). Run `devpulse setup` again at any time to change settings, or on the manager's machine to add devs.

## Commands

```
devpulse setup    interactive setup for a dev, the manager, or both
devpulse show     preview today's report, sends nothing
devpulse send     send today's report to the dashboard
devpulse serve    run the team dashboard
devpulse version  print the version
```

All commands take `-config <file>`. The default is `~/.config/devpulse.json` on Linux, `~/Library/Application Support/devpulse.json` on macOS, and `%AppData%\devpulse.json` on Windows.

## Roles and access

The config decides the role; the binary is the same everywhere.

| | Manager / lead | Dev |
|---|---|---|
| Runs | `devpulse serve` | `devpulse send` (daily, plus by hand) |
| Config holds | a token for each dev, the dashboard login | own name, dashboard address, own token |
| Can | view every dev's report | send their own report only |

The server names each report after the token that sent it, so one dev can't post as another. Remove a dev by deleting their line under `tokens` and restarting the dashboard. A manager who also codes answers yes to both setup questions; their own report goes to `127.0.0.1`.

## Where the numbers come from

An agent shows up in the report when it was used today. Only counts are sent; prompt text never leaves the machine.

| Agent | Source |
|---|---|
| OpenCode | `opencode stats --days 0 --cost --json`, falling back to `opencode api get /api/experimental/session/stats` |
| Claude Code | `~/.claude/projects/**/*.jsonl` and `~/.config/claude/projects` (or `CLAUDE_CONFIG_DIR`). A prompt is a record with `origin.kind = "human"`. Tokens are deduped by message id, and subagent usage is included. |
| Codex | `~/.codex/sessions` and `archived_sessions` (or `CODEX_HOME`). A prompt is an `event_msg` with type `user_message`. Tokens are today's increase in `token_count` → `total_token_usage`. |
| Gemini CLI | `~/.gemini/tmp/*/chats/` (`.jsonl`, plus legacy `.json`). A prompt is a `user` message; tokens come from `gemini` messages. |

In the report, "in" means fresh input (input plus cache writes), and cache reads are shown separately as "cached". Claude Code, Codex and Gemini CLI write internal log formats that may change between versions; if a number looks off after an agent update, compare it with `ccusage` for that agent. Cursor, Copilot and similar tools keep usage on their own servers, so devpulse can't read them.

| Line | Source |
|---|---|
| Commits | `git log --all` since local midnight, author = the repo's `user.email`, across every repo found under `roots` (2 levels deep). |
| Pushes | `update by push` entries in the remote-tracking reflogs since midnight. Only pushes made from that machine are counted. |
| PRs | Counted on the server through the GitHub search API. Needs a `github_token` on the server and a `github` username in the dev's config; shown as `n/a` otherwise. |

## How it runs

- **Dev:** a scheduled job runs `devpulse send`: a systemd user timer on Linux, a launchd agent on macOS, a Task Scheduler task on Windows. The job records your PATH so it can find opencode and git. On Linux, a send missed while the machine was off goes out at the next login.
- **Manager:** a background service runs `devpulse serve`: a systemd user service with lingering on Linux, a launchd agent on macOS, a logon task on Windows. Reports are stored as `<data_dir>/<date>/<name>.json`; sending again the same day replaces that day's report.
- **Discovery:** the dashboard answers a UDP broadcast on port 7777, so devs on the same network don't need to type its address. If the firewall is on, allow TCP and UDP on the port (Ubuntu: `sudo ufw allow 7777`). Discovery is off when the server listens on a single address, such as behind a proxy.

## Config reference

Setup writes this file for you, with owner-only permissions because it holds tokens.

```json
{
  "name": "Dev 1",
  "github": "dev1-github-username",
  "server": "http://<manager-ip>:7777",
  "token": "token-from-the-manager",
  "roots": ["~/projects"],

  "tokens": { "Dev 1": "token-1", "Dev 2": "token-2" },
  "listen": ":7777",
  "data_dir": "~/.local/share/devpulse/reports",
  "github_token": "optional read-only token for PR counts",
  "dashboard_user": "lead",
  "dashboard_password": "leave empty for no login"
}
```

The first block is for sending; the second is for the dashboard. A dev's file has only the first block.

## Going online instead of LAN

Run the dashboard on a small VPS behind a TLS proxy, and give devs the https address. With Caddy:

```
devpulse.example.com {
    reverse_proxy 127.0.0.1:7777
}
```

Set `"listen": "127.0.0.1:7777"` and a `dashboard_password`. Don't send tokens over plain http on the internet.

## Releases

Pushing a tag like `v0.1.0` (or `v0.1.0-rc2` for a pre-release) runs `.github/workflows/release.yml`. It tests the code, builds binaries for Linux, macOS and Windows on amd64 and arm64, and publishes them with `checksums.txt` to a GitHub release. The installers download from there.

To build locally (Go 1.22 or newer):

```bash
go test ./...
go build -o devpulse .
```
