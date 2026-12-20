package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSyncKeepsNoteAndSendsWaitingReports(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	server := startTeamServer(t, Config{Tokens: map[string]string{"Dev": "secret"}})
	dataDir := t.TempDir()
	now := time.Now()
	yesterday := now.AddDate(0, 0, -1)

	offline := Config{Name: "Dev", Token: "secret", Server: "http://127.0.0.1:1"}
	if _, err := syncReports(offline, dataDir, yesterday); err == nil {
		t.Fatal("syncing to an unreachable dashboard succeeded")
	}
	todayPath := myReportPath(dataDir, now.Format(time.DateOnly))
	if err := writeJSON(todayPath, Report{Date: now.Format(time.DateOnly), Note: "blocked on review"}); err != nil {
		t.Fatal(err)
	}

	online := offline
	online.Server = server.URL
	report, err := syncReports(online, dataDir, now)
	if err != nil {
		t.Fatal(err)
	}
	if report.Note != "blocked on review" || report.SyncedAt.IsZero() {
		t.Errorf("today's report = %+v", report)
	}
	for _, day := range []time.Time{yesterday, now} {
		if reports := loadReports(server.dataDir, day.Format(time.DateOnly)); len(reports) != 1 {
			t.Errorf("%s: dashboard has %d reports, want 1", day.Format(time.DateOnly), len(reports))
		}
	}

	online.Token = "removed"
	if _, err := syncReports(online, dataDir, now); err != errAccessRemoved {
		t.Errorf("sync with a removed token = %v", err)
	}
}

func TestDevDashboard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	team := startTeamServer(t, Config{Tokens: map[string]string{"Dev": "secret"}})
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{Name: "Dev", Token: "secret", Server: team.URL}); err != nil {
		t.Fatal(err)
	}
	dashboard := &devDashboard{configPath: configPath, dataDir: t.TempDir()}
	server := httptest.NewServer(dashboard.handler())
	defer server.Close()

	response, err := http.PostForm(server.URL+"/note", url.Values{"note": {"fixed the login"}})
	if err != nil {
		t.Fatal(err)
	}
	_, body := readResponse(t, response)
	expectText(t, body, "fixed the login")
	expectText(t, body, "Synced just now")
	expectText(t, body, "Your update was sent to your manager.")
	expectText(t, body, "last sent at")
	if reports := loadReports(team.dataDir, time.Now().Format(time.DateOnly)); len(reports) != 1 || reports[0].Note != "fixed the login" {
		t.Errorf("the manager got %+v", reports)
	}

	response, err = http.PostForm(server.URL+"/note", url.Values{"note": {""}})
	if err != nil {
		t.Fatal(err)
	}
	_, body = readResponse(t, response)
	expectText(t, body, "The update from this computer was removed.")

	response, err = http.Get(server.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	_, body = readResponse(t, response)
	expectText(t, body, `{"text":"Synced just now","ok":true}`)

	for header, value := range map[string]string{"Host": "evil.example", "Origin": "http://evil.example"} {
		request, _ := http.NewRequest(http.MethodPost, server.URL+"/sync", strings.NewReader(""))
		if header == "Host" {
			request.Host = value
		} else {
			request.Header.Set(header, value)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s answered %d", header, value, response.StatusCode)
		}
	}
}

func TestSyncDue(t *testing.T) {
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 18, hour, minute, 5, 0, time.Local) }
	cases := []struct {
		now, last time.Time
		want      bool
	}{
		{at(10, 29), at(10, 0), false},
		{at(10, 30), at(10, 0), true},
		{at(23, 58), at(23, 45), false},
		{at(23, 59), at(23, 45), true},
		{at(23, 59), at(23, 59), false},
		{at(10, 0), at(16, 0), true},
	}
	for _, c := range cases {
		if got := syncDue(c.now, c.last); got != c.want {
			t.Errorf("syncDue(%s, %s) = %v", c.now.Format("15:04"), c.last.Format("15:04"), got)
		}
	}
}

func TestLateWorkIsAddedTheNextDay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", "")
	server := startTeamServer(t, Config{Tokens: map[string]string{"Dev": "secret"}})
	config := Config{Name: "Dev", Token: "secret", Server: server.URL, Machine: "laptop"}
	dataDir := t.TempDir()
	morning := time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local)
	lastSync, lateWork := morning.Add(-15*time.Hour), morning.Add(-14*time.Hour)

	if _, err := syncReports(config, dataDir, lastSync); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"),
		fill(`{"type":"user","timestamp":"NOW","sessionId":"s1","origin":{"kind":"human"},"message":{"content":"late"}}`, lateWork, lateWork),
		fill(`{"type":"user","timestamp":"NOW","sessionId":"s1","origin":{"kind":"human"},"message":{"content":"next day"}}`, morning.Add(-time.Hour), lateWork))
	if _, err := syncReports(config, dataDir, morning); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-12-17", "2026-12-18"} {
		if reports := loadReports(server.dataDir, date); len(reports) != 1 || reports[0].TotalPrompts() != 1 {
			t.Errorf("%s: the manager got %+v, want 1 prompt", date, reports)
		}
	}
}

func TestNoteStaysOnTheDayThePageWasOpened(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{Name: "Dev", Token: "secret", Server: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	dashboard := &devDashboard{configPath: configPath, dataDir: t.TempDir()}
	yesterday := time.Now().AddDate(0, 0, -1)
	path := myReportPath(dashboard.dataDir, yesterday.Format(time.DateOnly))
	if err := writeJSON(path, Report{Date: yesterday.Format(time.DateOnly), SentAt: yesterday, SyncedAt: yesterday}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(dashboard.handler())
	defer server.Close()

	response, err := http.PostForm(server.URL+"/note", url.Values{"note": {"late note"}, "date": {yesterday.Format(time.DateOnly)}})
	if err != nil {
		t.Fatal(err)
	}
	_, body := readResponse(t, response)
	expectText(t, body, "hasn't reached your manager yet")
	expectText(t, body, "It counts for "+yesterday.Format("2 January"))
	expectText(t, body, html.EscapeString("Can't reach the team dashboard"))
	if report, _ := readReport(path); report.Note != "late note" || !report.SyncedAt.IsZero() {
		t.Errorf("yesterday's report = %+v", report)
	}
	if today, _ := readReport(myReportPath(dashboard.dataDir, time.Now().Format(time.DateOnly))); today.Note != "" {
		t.Error("the note was saved for today")
	}
	response, err = http.PostForm(server.URL+"/note", url.Values{"note": {"x"}, "date": {"../../evil"}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("a bad date answered %d", response.StatusCode)
	}
}

func TestDevSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "work", "app")
	git(t, home, "init", "-q", repo)
	t.Setenv("PATH", "")
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{Name: "Dev", Token: "secret", Server: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&devDashboard{configPath: configPath, dataDir: t.TempDir()}).handler())
	defer server.Close()
	save := func(roots, github string) string {
		response, err := http.PostForm(server.URL+"/settings", url.Values{"roots": {roots}, "github": {github}})
		if err != nil {
			t.Fatal(err)
		}
		_, body := readResponse(t, response)
		return body
	}

	expectText(t, save("~/missing", "dev-1"), "no folder called ~/missing")
	expectText(t, save("work", "dev-1"), "Use the full path of work")
	expectText(t, save("~/work", "not a name"), "valid GitHub username")
	if config, _ := loadConfig(configPath); config.GitHub != "" || config.Roots != nil {
		t.Errorf("rejected settings were saved: %+v", config)
	}
	body := save("\r\n ~/work \r\n", "dev-1")
	expectText(t, body, "Your settings were saved.")
	expectText(t, body, repo)
	expectText(t, save(strings.Repeat("~/work\n", maxRequestBytes/7+1), "dev-2"), "That is too large")
	if config, _ := loadConfig(configPath); config.GitHub != "dev-1" || len(config.Roots) != 1 || config.Token != "secret" {
		t.Errorf("config = %+v", config)
	}
	expectText(t, save("~/work", "jane_acme"), "Your settings were saved.")

	response, err := http.Get(server.URL + "/help")
	if err != nil {
		t.Fatal(err)
	}
	_, body = readResponse(t, response)
	expectText(t, body, "devpulse show")
}

func TestFinishedDayKeepsNumbersWhenLogsAreGone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	dataDir := t.TempDir()
	now := time.Now()
	lastDay := dayOf(now.AddDate(0, 0, -40))
	stored := Report{
		Date: lastDay.start.Format(time.DateOnly), SentAt: lastDay.start.Add(18 * time.Hour), Commits: 14, Pushes: 3,
		Agents: []AgentStats{{Name: "Claude Code", Sessions: 9, Prompts: 120}},
		Repos:  []RepoStats{{Name: "app", Commits: 14, Pushes: 3}},
	}
	path := myReportPath(dataDir, stored.Date)
	if err := writeJSON(path, stored); err != nil {
		t.Fatal(err)
	}
	if err := finishPreviousDay(Config{}, dataDir, now); err != nil {
		t.Fatal(err)
	}
	finished, err := readReport(path)
	if err != nil || finished.TotalPrompts() != 120 || finished.Commits != 14 || finished.Pushes != 3 || !finished.SentAt.Equal(now) {
		t.Errorf("finished day = %+v, %v", finished, err)
	}
}

func TestRecountAddsLateWork(t *testing.T) {
	stored := Report{Agents: []AgentStats{{Name: "Codex", Prompts: 5}}, Repos: []RepoStats{{Name: "app", Commits: 2, Pushes: 1}}}
	recounted := Report{Agents: []AgentStats{{Name: "Codex", Prompts: 8}}, Repos: []RepoStats{{Name: "app", Commits: 3}, {Name: "new", Commits: 1}}}
	got := keepLargerCounts(stored, recounted)
	if got.TotalPrompts() != 8 || got.Commits != 4 || got.Pushes != 1 {
		t.Errorf("got %+v, want 8 prompts, 4 commits, 1 push", got)
	}
}

func TestRecountComparesEachNumber(t *testing.T) {
	stored := Report{
		Agents: []AgentStats{{Name: "Claude Code", Prompts: 10, Tokens: Tokens{Output: 100}}, {Name: "OpenCode", Prompts: 4}},
		Repos:  []RepoStats{{Name: "api", Commits: 2}, {Name: "api", Commits: 5}},
	}
	recounted := Report{
		Agents: []AgentStats{{Name: "Claude Code", Prompts: 9, Tokens: Tokens{Output: 900}}, {Name: "OpenCode", Note: "stats unavailable"}},
		Repos:  []RepoStats{{Name: "api", Commits: 2}, {Name: "api", Commits: 5}},
	}
	got := keepLargerCounts(stored, recounted)
	if claude := got.Agents[0]; claude.Prompts != 10 || claude.Tokens.Output != 900 {
		t.Errorf("Claude Code = %+v, want 10 prompts and 900 output tokens", claude)
	}
	if openCode := got.Agents[1]; openCode.Prompts != 4 || openCode.Note != "" {
		t.Errorf("OpenCode = %+v, want 4 prompts without a note", openCode)
	}
	if got.Commits != 7 {
		t.Errorf("commits = %d, want 7 from two repos with the same folder name", got.Commits)
	}
}

func TestDevDashboardMovesWhenItsPortIsTaken(t *testing.T) {
	configPath := useEmptyHome(t)
	busy := busyAddress(t)
	config := Config{Token: "secret", DevListen: busy}
	if err := saveConfig(configPath, config); err != nil {
		t.Fatal(err)
	}
	address := devAddressAtStart(config, configPath)
	if address == busy || portProblem(address) != nil {
		t.Errorf("starts on %s, which can't be used", address)
	}
	if saved, _ := loadConfig(configPath); saved.DevListen != address || saved.Token != "secret" {
		t.Errorf("saved %+v, want the new address %s", saved, address)
	}
}

func TestNoteResultSurvivesTheNextSync(t *testing.T) {
	dashboard := &devDashboard{configPath: filepath.Join(t.TempDir(), "devpulse.json"), dataDir: t.TempDir()}
	if err := saveConfig(dashboard.configPath, Config{Name: "Dev", Token: "secret", Server: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format(time.DateOnly)
	path := myReportPath(dashboard.dataDir, today)
	save := func(syncedAt time.Time) {
		t.Helper()
		if err := writeJSON(path, Report{Date: today, Note: "done", SyncedAt: syncedAt}); err != nil {
			t.Fatal(err)
		}
	}
	save(time.Now())
	dashboard.rememberNoteResult(path, today)
	save(time.Time{})

	show := func(address string) string {
		recorder := httptest.NewRecorder()
		dashboard.showPage(recorder, httptest.NewRequest(http.MethodGet, address, nil))
		return recorder.Body.String()
	}
	const sent = "Your update was sent to your manager."
	if strings.Contains(show("/"), sent) {
		t.Error("another open page took the result")
	}
	expectText(t, show("/?noted"), sent)
	if strings.Contains(show("/?noted"), sent) {
		t.Error("the result was shown twice")
	}
}
