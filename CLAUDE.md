# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
go build -o devpulse .        # Go 1.25+; the only dependency is fyne.io/systray
go vet ./... && go test ./... # what CI runs before a release
go test -run TestClaudeCode . # single test
go run . show                 # preview today's report locally, sends nothing
go run . serve -config x.json # dashboard; only accepts reports from devs in the config's "tokens" map
```

Releases: pushing a `v*` tag runs `.github/workflows/release.yml`, which cross-builds six OS/arch binaries with `-X main.version=<tag>` and publishes them plus `checksums.txt`. The release notes come from the `## <tag>` section of `CHANGELOG.md`, and the release fails without one. A tag containing `-` (e.g. `v0.1.0-rc2`) becomes a pre-release. `install.sh` / `install.ps1` download from the latest release by asset name `devpulse-<os>-<arch>[.exe]`, so renaming assets breaks installers.

## Architecture

Single `package main`, one binary for every role; the config file decides whether a machine is a dev (`name`/`server`/`token`/`roots`), the manager (`managers`/`tokens`/`listen`/`data_dir`/...), or both. `Config` and `Report` are defined in `main.go`.

- `main.go`: CLI dispatch (`setup`, `show`, `send`, `dev`, `tray`, `serve`, `update`, `uninstall`, `version`), config and JSON file writing (`writeJSON`, atomic), git counting, report formatting. `collect()` builds a `Report` for "today since local midnight": agent stats plus commits/pushes per repo found under `roots` (2 levels deep; detected from the home folder when empty). Commits use `git log --all` filtered by the repo's `user.email`; pushes come from `update by push` entries in remote-tracking reflogs.
- `agents.go`: one collector per coding agent (OpenCode, Claude Code, Codex, Gemini CLI). Each returns `nil` when the agent isn't installed (used by `setup` to list detected agents) and `*AgentStats` otherwise. Claude Code, Codex and Gemini are parsed from their on-disk session logs (internal formats that can change between agent versions); OpenCode shells out to `opencode stats`, falling back to `opencode api get`. Only counts leave the machine, never prompt text. Token semantics: "in" = input + cache writes, cache reads reported separately.
- `serve.go`: team dashboard. `POST /report` authenticates by bearer token and **names the report after the token's owner**, ignoring the name in the body. Managers log in with a form; sessions live in memory and passwords are PBKDF2 hashes in `managers`. The config file is the source of truth: it is read per request, and changed only through `updateConfig`, which locks and re-reads it because setup, `dev` and `serve` are separate processes that can share the file. PR counts are fetched server-side via the GitHub search API when `github_token` is set. Reports are stored as `<data_dir>/<date>/<name>@<machine>.json` (same-day resend overwrites; older clients send no machine) and `loadReports` merges a dev's computers into one.
- `dev.go`: a dev's personal dashboard on `127.0.0.1:7778` and the sync loop. `syncReports()` is the only sending path (timer, button, `send`, setup): it finishes the previous day (collectors take a `period`, so late work lands on the right day), re-collects today, keeps the note, and sends every stored report without a `synced_at`.
- `tray.go`: system tray icon, a separate process that only talks to the local dashboards over HTTP (`/status`, `/sync`, `/health`). Linux and Windows only: on macOS the library needs cgo, which the cross-build doesn't have, so `tray_other.go` stubs it out. It must exit 0 on Quit, or systemd restarts it.
- `progress.go`: streaks and period comparisons, shared by the dev's progress panel and the managers' Performers page. Only activity counts are ranked, never tokens or cost.
- `update.go`: checks the GitHub release list daily and replaces the running program on request. It must leave the old program in place on any failure. `selfUpdateSystems` lists where updating in place has been tried for real.
- `storage.go`: the Reclaim space panel in the team dashboard's Settings. It deletes only `<date>/*.json` files in `data_dir`, because that folder can hold other things; `uninstall.go` uses the same helper.
- `pages.html`: all page templates, embedded.
- `setup.go`: manager setup asks only for a login; dev setup (`-token` and `-server`) asks nothing. `installBackgroundJob` installs always-running jobs: systemd user units (Linux), launchd agents (macOS), hidden Startup-folder scripts (Windows). The flags and asset names appear in commands already sent to devs, so keep them stable.
- `uninstall.go`: undoes `setup.go`, so a new background job or file needs removing here too. A dev's uninstall token is derived from their own token (`uninstallToken`), so changing the derivation breaks tokens already handed out.

## Tests

Agent collector tests write fake session logs into `t.TempDir()` using `NOW`/`EARLIER` timestamp placeholders (see `fill()` in `agents_test.go`). `update_system_test.go` (tag `systemtest`) does a real update on the Windows and macOS CI runners. `main_test.go` builds real git repos, so `git` must be on PATH.
