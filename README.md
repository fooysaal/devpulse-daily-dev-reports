# devpulse

Daily dev activity in one card per person: sessions, prompts and tokens for each coding agent the dev used today (OpenCode, Claude Code, Codex, Gemini CLI), plus git commits, pushes, PRs and a short note. The manager gets a team dashboard; each dev gets their own page.

## Quick start

**1. Manager:** run this on the computer that will host the dashboard.

```bash
curl -fsSL https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh | sh
```

On Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.ps1 | iex
```

Choose a login name and password. The dashboard starts, keeps running after reboots, and opens in your browser.

**2. Add your team:** log in, open **Team** and add each dev by name. You get a ready-made command for each one, for Linux, macOS and Windows. Send it to them. You can add more managers on the same page.

**3. Each dev:** paste the command into a terminal. There are no questions to answer. It finds your coding agents and git repos, sends your first report, and opens your own dashboard at http://localhost:7778.

Nothing else needs to be installed. The installer downloads the program for your OS from the latest GitHub release, checks its SHA-256 checksum, and puts it in `~/.local/bin` (`%LOCALAPPDATA%\devpulse` on Windows).

## The two dashboards

| | Team dashboard | Dev dashboard |
|---|---|---|
| Address | `http://<manager-ip>:7777` | `http://localhost:7778`, only on the dev's computer |
| Login | login name and password | none |
| Shows | every dev's day, including who hasn't reported | own numbers for today and the last 14 days |
| Can | add and remove devs and managers | write a note for the manager, sync now |
| Settings | team name, your password, GitHub token, reclaim space | git folders, GitHub username |
| Help | how-tos and commands for managers | how-tos and commands for devs |

Reports sync every 30 minutes while the dev's computer is on, and just before midnight. Work done after the last sync is added to the right day the next time the computer is on. If the team dashboard can't be reached, reports are kept and sent later.

On Linux and Windows, a tray icon shows the sync status and has **Open my dashboard** and **Sync now**. On the manager's computer it opens the team dashboard. **Quit** only hides the icon until the next login; syncing carries on. GNOME needs the AppIndicator extension, which Ubuntu includes.

The server names each report after the token that sent it, so one dev can't post as another. Removing a dev stops their reports at once; past reports stay.

**Two computers?** A dev can run the same command on each one. The manager sees one card with both combined. Commits in a repo that is on both computers are counted once, by taking the larger number.

**Forgot the password?** Run `devpulse setup` on the manager's computer, enter the same login name and choose a new one.

**Updating?** When a new version is out, both dashboards show it at the top. On Linux, press **Update now** or run `devpulse update`. On Windows and macOS, or with v0.1.0-rc5 and older, run the install command again. Your team, login and reports stay. See [CHANGELOG.md](CHANGELOG.md) for what changed.

**Tried an older version before?** Devs run the full command from the manager's **Team** page. It replaces the old settings, so there is nothing to remove first. If that computer also has an old team dashboard, setup asks whether to keep it.

**Port already in use?** Setup asks the manager for another port when 7777 is taken. Devs you already added then need their new command from the **Team** page. A dev's own dashboard moves to the next free port by itself; `devpulse setup` and the tray icon show the address.

**Disk filling up?** Open **Settings** on the team dashboard and choose a first and last day under **Reclaim space**. It shows how much those reports use before you delete anything. Deleted reports can't be brought back.

**Uninstalling?** Run `devpulse uninstall`. It stops the background jobs and removes the program. It asks before deleting settings and saved reports, and keeps them unless you say yes.

- **Devs** are asked for an uninstall token. Your manager finds it on the **Team** page, under your name. If you have already been removed from the team, press Enter instead; this needs the team dashboard to be reachable.
- **Managers** don't need a token. Before you uninstall the dashboard, give each dev their uninstall token, because you can't look it up afterwards. On a computer that is both, no token is needed and both parts are removed.
- On Windows, delete `devpulse.exe` yourself at the end; the command prints where it is.

**Devs can't connect?** Allow TCP port 7777, or the port you chose in setup, in the manager's firewall (Ubuntu: `sudo ufw allow 7777/tcp`). Reserve the manager's IP address in your router, because devs need a new command if it changes. Unsent reports are kept until then.

## Commands

You rarely need these: setup starts everything in the background. Both dashboards list them on their **Help** page too.

| Command | Useful for | What it does |
|---|---|---|
| `devpulse setup` | manager | create the team dashboard, or reset your password |
| `devpulse setup -name … -token … -server …` | dev | join a team; the Team page gives you the full command |
| `devpulse serve` | manager | run the team dashboard in the terminal |
| `devpulse show` | dev | preview today's report without sending it |
| `devpulse send` | dev | sync now |
| `devpulse dev` | dev | run your dashboard and automatic sync in the terminal |
| `devpulse tray` | both | show the tray icon (Linux, Windows) |
| `devpulse update` | both | install the newest version (Linux; shows the command elsewhere) |
| `devpulse uninstall` | both | remove devpulse from this computer; devs need a token from their manager |
| `devpulse version` | both | show the installed version |

All commands take `-config <file>`. The default is `~/.config/devpulse.json` on Linux, `~/Library/Application Support/devpulse.json` on macOS, and `%AppData%\devpulse.json` on Windows.

## Where the numbers come from

An agent shows up in the report when it was used today. Only counts and your note are sent; prompt text never leaves the machine.

| Agent | Source |
|---|---|
| OpenCode | `opencode stats --days 0 --cost --json --standalone`, falling back to `opencode api get /api/experimental/session/stats` |
| Claude Code | `~/.claude/projects/**/*.jsonl` and `~/.config/claude/projects` (or `CLAUDE_CONFIG_DIR`). A prompt is a record with `origin.kind = "human"`; summaries Claude Code writes itself are not counted. Tokens are deduped by message id, and subagent usage is included. |
| Codex | `~/.codex/sessions` and `archived_sessions` (or `CODEX_HOME`). A prompt is an `event_msg` with type `user_message`. Tokens are today's increase in `token_count` → `total_token_usage`. |
| Gemini CLI | `~/.gemini/tmp/*/chats/` (`.jsonl`, plus legacy `.json`). A prompt is a `user` message; tokens come from `gemini` messages. |

In the report, "in" means fresh input (input plus cache writes), and cache reads are shown separately as "cached". Claude Code, Codex and Gemini CLI write internal log formats that may change between versions; if a number looks off after an agent update, compare it with `ccusage` for that agent. Cursor, Copilot and similar tools keep usage on their own servers, so devpulse can't read them.

| Line | Source |
|---|---|
| Commits | `git log --all` for the day, from local midnight, author = the repo's `user.email`, across every repo found under `roots` (2 levels deep). |
| Pushes | `update by push` entries in the remote-tracking reflogs for the day. Only pushes made from that machine are counted. |
| PRs | Counted on the server through the GitHub search API. Needs a GitHub token in the team dashboard's Settings and a GitHub username in the dev's settings, filled in automatically when the `gh` tool is logged in; shown as `n/a` otherwise. |

## Streaks and ranking

A day is active when it has a commit, a push or a prompt. A streak counts active days, and up to 2 days off in a row don't end it. Changes compare the last 7 or 30 days with the same number of days before. Managers rank devs by one measure at a time on the **Performers** page. Tokens and cost are never ranked, because using more isn't better work. The counts come from each dev's own computer, so treat them as a hint, not proof.

## How it runs

`devpulse serve` and `devpulse dev` run in the background: systemd user services on Linux, launchd agents on macOS, hidden Startup scripts on Windows. One computer can run both. `devpulse tray` is started the same way with your desktop. The job records your PATH so it can find opencode and git; run setup again if that changes.

Team reports are stored as `<data_dir>/<date>/<name>@<computer>.json`, and a dev's own copies in `~/.local/share/devpulse/my-reports`.

Both dashboards ask GitHub's public release list for a new version when they start and once a day. Nothing about you or your team is sent. An update is installed only when you ask for it. It is downloaded from this repo's releases over https and checked against the release's checksums, and the old version stays if anything fails.

## Config reference

Setup and the dashboards write this file for you, with owner-only permissions because it holds tokens.

```json
{
  "name": "Dev 1",
  "github": "dev1-github-username",
  "server": "http://<manager-ip>:7777",
  "token": "token-from-the-manager",
  "roots": ["~/projects"],
  "machine": "set by setup, tells a dev's computers apart",
  "dev_listen": "127.0.0.1:7778",

  "team_name": "shown at the top of the team dashboard",
  "managers": { "admin": "password hash, set by setup or the Team page" },
  "tokens": { "Dev 1": "token-1", "Dev 2": "token-2" },
  "listen": ":7777",
  "data_dir": "~/.local/share/devpulse/reports",
  "reclaimed_until": "last day deleted with Reclaim space, set by the dashboard",
  "github_token": "optional read-only token for PR counts"
}
```

The first block is for a dev; the second is for the team dashboard. Leave out `roots` to look for repos in the folders of your home directory.

## Use it on a network you trust

On a LAN the dashboard uses plain http, so anyone who can watch the network traffic can read passwords and dev tokens. Use it only on a private network you trust, not on public or guest Wi-Fi, and choose a password you don't use anywhere else. For anything else, use https as described below.

## Going online instead of LAN

Run the dashboard on a small VPS behind a TLS proxy, and give devs the https address. With Caddy:

```
devpulse.example.com {
    reverse_proxy 127.0.0.1:7777
}
```

Set `"listen": "127.0.0.1:7777"`, restart the dashboard, and open it at the https address so the commands on the Team page use it. Don't send tokens over plain http on the internet.

## Releases

Pushing a tag like `v0.1.0` (or `v0.1.0-rc2` for a pre-release) runs `.github/workflows/release.yml`. It tests the code, builds binaries for Linux, macOS and Windows on amd64 and arm64, and publishes them with `checksums.txt` to a GitHub release. The release notes are that version's section in `CHANGELOG.md`, so add it before tagging. The installers download from there.

To build locally (Go 1.25 or newer):

```bash
go test ./...
go build -o devpulse .
```
