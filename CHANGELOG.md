# Changelog

## v1.0.1 (2026-12-20)

### Fixed
- After a dev presses **Send update**, the page says whether the update reached the manager. The text stays in the box so it can be changed, and a line below shows when it was last sent.
- Adding or removing a dev or manager, and every change in Settings, now says what happened.
- If a dashboard isn't running when a form is sent, the page says so and keeps what was typed, instead of showing the browser's error page.
- If a manager's login has ended, the login page says so, and whether the last change was lost.
- A GitHub token that GitHub doesn't accept is no longer saved.
- Errors such as an unknown page, a wrong day or an update that is too long are shown on a normal page with a way back. The team dashboard no longer shows where its settings file is stored.
- In Reclaim space, a problem with the dates is shown next to the dates.

## v1.0.0 (2026-12-20)

The first full release. It includes the security fixes from v0.1.0-rc5, so anyone on an older version should update soon.

### Updating from v0.1.0-rc5 or older
Run the install command from the README one more time and press Enter at any question. Your settings, team and reports stay. After that, devpulse tells you about new versions.

### New
- **Update now.** Both dashboards show when a new version is out. One click installs it and restarts devpulse; `devpulse update` does the same in a terminal.
- **Your progress** on each dev's dashboard: streaks, the best 7 days, and the last 7 and 30 days compared with the days before.
- **Performers** page for managers: compare devs and rank them by active days, commits, pushes, pull requests or improvement.
- The Team page shows which version each dev uses.

### Fixed
- Setup works again on computers where rc3 was set up with a listen address like `7000`, without the colon. Before, the dashboard never started and setup reported "connection refused" on port 7777.
- When port 7777 is taken, setup says so and asks for another port instead of failing.
- When another program has taken a dev's dashboard port, for example after a restart, the dashboard moves to the next free port. Before, syncing stopped.
- An old team dashboard that can't start no longer stops a dev from joining a team.

### Changed
- The dev's command asks whether to keep a team dashboard that an earlier setup left on that computer. Press Enter to keep it.
- Setup says when it is updating an existing dashboard, and what to do when the settings on a computer are from an earlier setup.

### Known limits
- On Windows and macOS, setup and updating are tested automatically on GitHub's computers, but not yet on people's own.
- There is no tray icon on macOS.
- Traffic between devs and the dashboard isn't encrypted unless you set up https as described in the README. Use it only on a network you trust.

## v0.1.0-rc5 (2026-12-19)

### New
- **Help page** on both dashboards, with short how-tos and the commands that are useful for a manager or a dev.
- **Settings page** on both dashboards. Managers can set a team name, change their own password and add a GitHub token. Devs can choose their git folders and GitHub username.
- **Reclaim space** in the team dashboard's Settings: choose a date range, see how much its reports use, then delete them.
- **Uninstall** with `devpulse uninstall`. Devs enter an uninstall token, which the manager finds on the Team page.

### Fixed
- Updating a computer that is both the manager's and a dev's now restarts both parts on the new version.
- GitHub usernames with an underscore are accepted.
- A program left running by a coding agent's command can no longer block syncing.
- The last working day keeps its numbers when you come back after a long break and your agents have deleted their old logs.
- A sync no longer leaves OpenCode's background server running.

### Security
- Both dashboards now cut off large uploads and stalled connections. Before, someone on the network could fill the memory or disk of the manager's computer without logging in.
- A downloaded folder that contains a `.git` folder can no longer start programs when devpulse counts its commits.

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
