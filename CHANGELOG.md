# Changelog

## v0.1.0-rc4 (2026-12-19)

Set up once, then manage everything from the dashboard.

### New
- **Simple setup.** The manager only chooses a login name and password. Devs paste one command and answer no questions.
- **Team page.** Add and remove devs and managers in the browser. Each dev gets a ready-made command with a Copy button.
- **Login page** instead of the browser's popup, with clear messages when a login is wrong.
- **A dashboard for each dev** at http://localhost:7778: today's numbers, the last 14 days, a note for the manager and **Sync now**.
- **Automatic sync** every 30 minutes and just before midnight. Reports are kept while the team dashboard can't be reached, and sent later.
- **Tray icon** on Linux and Windows with the sync status and shortcuts.
- The team dashboard shows devs who haven't reported yet.
- A dev can use several computers; the manager sees one combined card.

### Fixed
- Setup no longer says the dashboard is running when it failed to start, and the dashboard starts without any devs.
- Work done after the day's last sync is added to the right day instead of being lost.
- Conversation summaries written by Claude Code are no longer counted as prompts.
- Names with non-English letters no longer share a report file.
- A failed GitHub lookup no longer erases an earlier pull request count.

### Security
- Passwords are stored as hashes. An existing password is converted on the first start.
- Repeated wrong logins are paused for a minute, and removed managers are logged out.
- A dashboard without a password used to be open to everyone. It now needs a login, created with `devpulse setup`.

### Changed
- The daily 18:00 send is replaced by automatic sync.
- Finding the dashboard by network broadcast is gone; the dev's command already has the address.
- Building from source needs Go 1.25.

### Updating from rc3
1. **Manager:** run the install command from the README again and press Enter to keep your login. Your team and reports stay.
2. **Devs:** run the setup command from the Team page again.

### Known limits
- Windows and macOS builds haven't been tried on real computers yet.
- There is no tray icon on macOS.
- Codex and Gemini CLI counts have only been checked against sample logs.

## v0.1.0-rc3 and earlier

Early pre-releases: daily reports from OpenCode, Claude Code, Codex and Gemini CLI plus git activity, a team dashboard, and one-line installers.
