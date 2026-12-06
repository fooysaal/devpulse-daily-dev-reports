# devpulse

Daily dev activity in one card per person: sessions, prompts and tokens for each coding agent the dev used today (OpenCode, Claude Code, Codex, Gemini CLI), plus git commits, pushes and PRs. Each dev runs one small binary that sends a report; the lead runs the same binary as a server and opens a web page.

```
devpulse show    # preview today's report, sends nothing
devpulse send    # collect and send to the server
devpulse serve   # lead/manager: receive reports, serve the dashboard
```

All commands take `-config <file>` (default: `~/.config/devpulse.json` on Linux, `~/Library/Application Support/devpulse.json` on macOS, `%AppData%\devpulse.json` on Windows).

## Where the numbers come from

Agents are detected automatically. An agent shows up in the report when it was used today. Only counts are sent; prompt text never leaves the machine.

| Agent | Source |
|---|---|
| OpenCode | `opencode stats --days 0 --cost --json`, falling back to `opencode api get /api/experimental/session/stats` |
| Claude Code | `~/.claude/projects/**/*.jsonl` and `~/.config/claude/projects` (or `CLAUDE_CONFIG_DIR`). A prompt is a record with `origin.kind = "human"`. Tokens are deduped by message id, and subagent usage is included. |
| Codex | `~/.codex/sessions` and `archived_sessions` (or `CODEX_HOME`). A prompt is an `event_msg` with type `user_message`. Tokens are today's increase in `token_count` → `total_token_usage`. |
| Gemini CLI | `~/.gemini/tmp/*/chats/` (`.jsonl`, plus legacy `.json`). A prompt is a `user` message; tokens come from `gemini` messages. |

In the report, "in" means fresh input (input plus cache writes), and cache reads are shown separately as "cached". Claude Code, Codex and Gemini CLI write internal log formats that may change between versions; if a number looks off after an agent update, compare it with `ccusage` for that agent.

Other agents (Cursor, Copilot and similar) keep usage on their servers, not on the dev's machine, so devpulse can't read them.

| Line | Source |
|---|---|
| Commits | `git log --all` since local midnight, author = the repo's `user.email`, across every repo found under `roots` (2 levels deep). |
| Pushes | `update by push` entries in the remote-tracking reflogs since midnight. Only pushes made from that machine are counted. |
| PRs | Counted on the server via the GitHub search API (needs `github_token` on the server and `github` in the dev's config). Shown as `n/a` otherwise. |

Nothing extra needs installing on a dev machine: devpulse reads the agents' own log files, uses `git`, and calls `opencode` only if it's installed. If an agent's data can't be read, the report still goes out and names the problem.

## Dev setup

1. Copy the binary for your OS to a folder on your PATH (`~/.local/bin/devpulse` on Linux and macOS).
2. Create the config:

```json
{
  "name": "Dev 1",
  "github": "dev1-github-username",
  "server": "http://192.168.1.10:7777",
  "token": "the-secret-the-lead-gave-you",
  "roots": ["~/projects"]
}
```

3. `devpulse show` to check the numbers, then `devpulse send`.

### Automatic daily send

Timers start with a bare PATH that usually doesn't include opencode, so these steps record your current PATH in the job.

**Linux (systemd user timer):**

```bash
mkdir -p ~/.config/systemd/user
cat > ~/.config/systemd/user/devpulse.service <<EOF
[Service]
Type=oneshot
Environment=PATH=$PATH
ExecStart=%h/.local/bin/devpulse send
EOF
cat > ~/.config/systemd/user/devpulse.timer <<'EOF'
[Timer]
OnCalendar=Mon..Fri 18:00
Persistent=true

[Install]
WantedBy=timers.target
EOF
systemctl --user daemon-reload
systemctl --user enable --now devpulse.timer
systemctl --user list-timers devpulse.timer
```

`Persistent=true` sends a missed report at the next login.

**macOS (launchd):**

```bash
cat > ~/Library/LaunchAgents/local.devpulse.plist <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>local.devpulse</string>
  <key>ProgramArguments</key><array><string>$HOME/.local/bin/devpulse</string><string>send</string></array>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>$PATH</string></dict>
  <key>StartCalendarInterval</key><dict><key>Hour</key><integer>18</integer><key>Minute</key><integer>0</integer></dict>
</dict></plist>
EOF
launchctl load ~/Library/LaunchAgents/local.devpulse.plist
```

**Windows (Task Scheduler, PowerShell):**

```powershell
schtasks /create /tn devpulse /sc daily /st 18:00 /tr "`"$env:LOCALAPPDATA\devpulse\devpulse.exe`" send"
```

## Server setup (lead/manager)

`server.json`. Each dev gets their own token, and the server names the report after the token, so one dev can't post as another:

```json
{
  "tokens": {
    "Dev 1": "long-random-secret-1",
    "Dev 2": "long-random-secret-2"
  },
  "github_token": "optional, fine-grained read-only token for PR counts",
  "dashboard_user": "lead",
  "dashboard_password": "optional; leave empty for no login on the LAN"
}
```

Generate secrets with `openssl rand -hex 24`.

```bash
devpulse serve -config server.json -addr :7777 -data /var/lib/devpulse
```

Open `http://<server-ip>:7777/`. Use `?date=2026-12-06` (or the date picker) to view past days. Reports are stored as `<data>/<date>/<name>.json`; sending again on the same day replaces that day's report.

Keep it running with a systemd unit:

```ini
[Service]
ExecStart=/usr/local/bin/devpulse serve -config /etc/devpulse/server.json -addr :7777 -data /var/lib/devpulse
Restart=always

[Install]
WantedBy=multi-user.target
```

### Going online instead of LAN

Run the same binary on a small VPS behind a TLS proxy, then set each dev's `server` to the https URL. With Caddy:

```
devpulse.example.com {
    reverse_proxy 127.0.0.1:7777
}
```

Start the server with `-addr 127.0.0.1:7777` and set a `dashboard_password`. Don't send tokens over plain http on the internet.

## Build

Needs Go 1.22 or newer.

```bash
go test ./...
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  ext=; [ "${t%/*}" = windows ] && ext=.exe
  CGO_ENABLED=0 GOOS=${t%/*} GOARCH=${t#*/} go build -trimpath -ldflags=-s -o dist/devpulse-${t%/*}-${t#*/}$ext .
done
```
