# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
go build -o devpulse .        # Go 1.22+, stdlib only (no dependencies)
go vet ./... && go test ./... # what CI runs before a release
go test -run TestClaudeCode . # single test
go run . show                 # preview today's report locally, sends nothing
go run . serve -config x.json # dashboard; needs a "tokens" map in the config
```

Releases: pushing a `v*` tag runs `.github/workflows/release.yml`, which cross-builds six OS/arch binaries with `-X main.version=<tag>` and publishes them plus `checksums.txt`. A tag containing `-` (e.g. `v0.1.0-rc2`) becomes a pre-release. `install.sh` / `install.ps1` download from the latest release by asset name `devpulse-<os>-<arch>[.exe]`, so renaming assets breaks installers.

## Architecture

Single `package main`, one binary for every role; the config file decides whether a machine is a dev (`name`/`server`/`token`/`roots`), the manager (`tokens`/`listen`/`data_dir`/...), or both. `Config` and `Report` are defined in `main.go`.

- `main.go`: CLI dispatch (`setup`, `show`, `send`, `serve`, `version`), config loading, git counting, report formatting. `collect()` builds a `Report` for "today since local midnight": agent stats plus commits/pushes per repo found under `roots` (2 levels deep). Commits use `git log --all` filtered by the repo's `user.email`; pushes come from `update by push` entries in remote-tracking reflogs.
- `agents.go`: one collector per coding agent (OpenCode, Claude Code, Codex, Gemini CLI). Each returns `nil` when the agent isn't installed (used by `setup` to list detected agents) and `*AgentStats` otherwise. Claude Code, Codex and Gemini are parsed from their on-disk session logs (internal formats that can change between agent versions); OpenCode shells out to `opencode stats`, falling back to `opencode api get`. Only counts leave the machine, never prompt text. Token semantics: "in" = input + cache writes, cache reads reported separately.
- `serve.go`: HTTP dashboard. `POST /report` authenticates by bearer token and **names the report after the token's owner**, ignoring the name in the body. PR counts are fetched server-side via the GitHub search API when `github_token` is set. Reports are stored as `<data_dir>/<date>/<name>.json` (same-day resend overwrites). `GET /` renders the `pageHTML` template constant. A UDP responder on port 7777 answers `devpulse?` for LAN discovery, only when listening on all interfaces.
- `setup.go`: interactive setup (prompts with defaults), token generation, UDP discovery client, and OS-specific background jobs via `installBackgroundJob`: systemd user units (Linux), launchd plist (macOS), Task Scheduler (Windows). Empty `dailyAt` means a long-running service (the dashboard); otherwise a weekday timer (the daily send).

## Tests

Agent collector tests write fake session logs into `t.TempDir()` using `NOW`/`EARLIER` timestamp placeholders (see `fill()` in `agents_test.go`). `main_test.go` builds real git repos, so `git` must be on PATH.
