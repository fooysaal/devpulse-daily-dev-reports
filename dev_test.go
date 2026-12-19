package main

import (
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
	if reports := loadReports(team.dataDir, time.Now().Format(time.DateOnly)); len(reports) != 1 || reports[0].Note != "fixed the login" {
		t.Errorf("the manager got %+v", reports)
	}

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
	expectText(t, body, "was saved for")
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
