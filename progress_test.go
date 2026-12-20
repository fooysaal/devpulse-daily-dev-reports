package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var progressToday = time.Date(2026, 3, 3, 15, 0, 0, 0, time.Local)

func daysAgo(days int) string {
	return progressToday.AddDate(0, 0, -days).Format(time.DateOnly)
}

func commitsOn(days map[int]int) []Report {
	var reports []Report
	for ago, commits := range days {
		reports = append(reports, Report{Date: daysAgo(ago), Commits: commits})
	}
	return reports
}

func TestStreaks(t *testing.T) {
	cases := map[string]struct {
		commits          map[int]int
		current, longest int
	}{
		"nothing":                        {nil, 0, 0},
		"only empty reports":             {map[int]int{0: 0, 1: 0}, 0, 0},
		"today only":                     {map[int]int{0: 1}, 1, 1},
		"two days off":                   {map[int]int{0: 1, 3: 1, 4: 1}, 3, 3},
		"three days off":                 {map[int]int{0: 1, 4: 1, 5: 1}, 1, 2},
		"today isn't over":               {map[int]int{0: 0, 3: 1, 4: 1}, 2, 2},
		"ended":                          {map[int]int{4: 1, 5: 1}, 0, 2},
		"month end":                      {map[int]int{1: 1, 2: 1, 3: 1, 4: 1}, 4, 4},
		"a report from the future":       {map[int]int{-5: 1, 0: 1}, 1, 1},
		"across the new year":            {map[int]int{60: 1, 61: 1, 62: 1, 63: 1, 64: 1}, 0, 5},
		"empty days count as days off":   {map[int]int{0: 1, 1: 0, 2: 0, 3: 1}, 2, 2},
		"an older streak can be longest": {map[int]int{0: 1, 20: 1, 21: 1, 22: 1}, 1, 3},
	}
	for name, test := range cases {
		current, longest := newHistory(commitsOn(test.commits), progressToday).streaks()
		if current != test.current || longest != test.longest {
			t.Errorf("%s: streak %d, longest %d; want %d, %d", name, current, longest, test.current, test.longest)
		}
	}
}

func TestProgressComparesEqualPeriods(t *testing.T) {
	panel := newProgressPanel(commitsOn(map[int]int{0: 5, 6: 1, 7: 2, 13: 2, 14: 50}), progressToday)
	commits := panel.Rows[1]
	if commits.Week != 6 || commits.WeekChange != "+2" || panel.MissingWeek {
		t.Errorf("week: %+v", commits)
	}
	if commits.Month != 60 || commits.MonthChange != "–" || !panel.MissingMonth {
		t.Errorf("a month without an earlier one to compare with: %+v", commits)
	}
	if panel.BestWeek != 52 || panel.BestWeekDays != "12 Feb to 18 Feb 2026" {
		t.Errorf("best week: %d commits, %s", panel.BestWeek, panel.BestWeekDays)
	}

	if newDev := newProgressPanel(commitsOn(map[int]int{0: 5, 12: 1}), progressToday); newDev.Rows[1].WeekChange != "–" || !newDev.MissingWeek {
		t.Errorf("compared with days before the first report: %+v", newDev)
	}
}

func dev(name string, days, commits, daysBefore, commitsBefore int) performer {
	return performer{Name: name, Comparable: true, Recent: activity{Reports: 7, Days: days, Commits: commits}, Before: activity{Reports: 7, Days: daysBefore, Commits: commitsBefore}}
}

func placesBy(key string, performers []performer) (places []string, top []podiumPlace) {
	by := measures[slices.IndexFunc(measures, func(m measure) bool { return m.Key == key })]
	ranked := rank(performers, by)
	for _, p := range ranked {
		places = append(places, p.Name+" "+countOf(p.Place, "", ""))
	}
	return places, podium(ranked, by)
}

func TestRanking(t *testing.T) {
	withPRs := dev("Dan", 1, 0, 2, 0)
	withPRs.Recent.PRs = new(int)
	*withPRs.Recent.PRs = 4
	started := dev("Eve", 3, 9, 0, 0)
	started.Comparable = false
	team := []performer{{Name: "Away", Comparable: true}, started, withPRs, dev("Cy", 5, 1, 5, 3), dev("Bob", 5, 8, 4, 8), dev("Ann", 5, 8, 5, 2)}

	cases := map[string]struct{ order, first string }{
		"days":        {"Ann 1 ,Bob 1 ,Cy 1 ,Eve 4 ,Dan 5 ,Away 0 ", "Ann, Bob, Cy"},
		"commits":     {"Eve 1 ,Ann 2 ,Bob 2 ,Cy 4 ,Dan 5 ,Away 0 ", "Eve"},
		"prs":         {"Dan 1 ,Ann 0 ,Bob 0 ,Cy 0 ,Eve 0 ,Away 0 ", "Dan"},
		"improvement": {"Bob 1 ,Ann 2 ,Cy 3 ,Dan 4 ,Eve 0 ,Away 0 ", "Bob"},
	}
	for key, want := range cases {
		places, top := placesBy(key, slices.Clone(team))
		if got := strings.Join(places, ","); got != want.order {
			t.Errorf("by %s: %q, want %q", key, got, want.order)
		}
		if len(top) == 0 || top[0].Names != want.first {
			t.Errorf("by %s: the top is %+v, want %s first", key, top, want.first)
		}
	}
	if _, top := placesBy("improvement", []performer{dev("Cy", 5, 1, 5, 3)}); top != nil {
		t.Errorf("celebrated a decline: %+v", top)
	}
	if _, top := placesBy("pushes", slices.Clone(team)); top != nil {
		t.Errorf("celebrated zero pushes: %+v", top)
	}
}

func TestPerformersPage(t *testing.T) {
	dataDir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{Tokens: map[string]string{"Ann": "a", "Bob": "b"}}); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format(time.DateOnly)
	for file, report := range map[string]Report{
		"Ann@laptop":  {Name: "Ann", Date: today, Repos: []RepoStats{{Name: "api", Commits: 2}}, Commits: 2, Version: "v0.1.0-rc6"},
		"Ann@desktop": {Name: "Ann", Date: today, Repos: []RepoStats{{Name: "web", Commits: 3}}, Commits: 3, Machine: "desktop"},
		"Removed":     {Name: "Removed", Date: today, Commits: 99},
	} {
		if err := writeJSON(filepath.Join(dataDir, today, file+".json"), report); err != nil {
			t.Fatal(err)
		}
	}

	performers := teamPerformers(Config{Tokens: map[string]string{"Ann": "a", "Bob": "b"}}, dataDir, week, time.Now())
	if len(performers) != 2 || performers[0].Recent.Commits != 5 || performers[0].Recent.Days != 1 || performers[1].Recent.Reports != 0 {
		t.Errorf("performers: %+v", performers)
	}

	team := newTeamDashboard(configPath, dataDir)
	for _, path := range []string{"/performers", "/performers?days=30&by=improvement"} {
		answer := httptest.NewRecorder()
		team.handler().ServeHTTP(answer, httptest.NewRequest(http.MethodGet, path, nil))
		if answer.Code != http.StatusSeeOther || answer.Header().Get("Location") != "/login" {
			t.Errorf("%s is open without logging in: %d", path, answer.Code)
		}
	}
	config, _ := loadConfig(configPath)
	answer := httptest.NewRecorder()
	team.showPerformers(answer, httptest.NewRequest(http.MethodGet, "/performers?by=commits", nil), config, "boss")
	body := answer.Body.String()
	expectText(t, body, "5 commits")
	expectText(t, body, "No reports")
	expectText(t, body, "</html>")
	if strings.Contains(body, "Removed") {
		t.Error("a removed dev is still ranked")
	}
}

func TestDevVersions(t *testing.T) {
	original := version
	version = "v0.1.0-rc7"
	defer func() { version = original }()
	dataDir := t.TempDir()
	for file, report := range map[string]Report{
		"2026-03-01/Ann@a": {Name: "Ann", Date: "2026-03-01", Version: "v0.1.0-rc6", Machine: "a"},
		"2026-03-02/Ann@a": {Name: "Ann", Date: "2026-03-02", Version: "v0.1.0-rc7", Machine: "a"},
		"2026-03-02/Ann@b": {Name: "Ann", Date: "2026-03-02", Version: "v0.1.0-rc6", Machine: "b"},
		"2026-03-01/Bob":   {Name: "Bob", Date: "2026-03-01"},
	} {
		if err := writeJSON(filepath.Join(dataDir, file+".json"), report); err != nil {
			t.Fatal(err)
		}
	}
	versions := devVersions(dataDir)
	for name, want := range map[string]string{
		"Ann":    "v0.1.0-rc6 (needs an update), v0.1.0-rc7",
		"Bob":    "v0.1.0-rc5 or older (needs an update)",
		"Nobody": "",
	} {
		if got := describeVersions(versions[name]); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestDeletedDaysAreNotComparedWith(t *testing.T) {
	dataDir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{Tokens: map[string]string{"Ann": "a"}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format(time.DateOnly) }
	for ago := range 100 {
		if err := writeJSON(filepath.Join(dataDir, day(ago), "Ann.json"), Report{Name: "Ann", Date: day(ago), Commits: 1}); err != nil {
			t.Fatal(err)
		}
	}
	comparable := func(days int, at time.Time) bool {
		config, _ := loadConfig(configPath)
		return teamPerformers(config, dataDir, days, at)[0].Comparable
	}
	if !comparable(week, now) || !comparable(month, now) {
		t.Fatal("a full history can't be compared")
	}

	team := newTeamDashboard(configPath, dataDir)
	form := url.Values{"from": {day(13)}, "to": {day(8)}}
	request := httptest.NewRequest(http.MethodPost, "/settings/reclaim", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answer := httptest.NewRecorder()
	team.reclaimSpace(answer, request, Config{}, "boss")
	if answer.Code != http.StatusSeeOther {
		t.Fatalf("reclaim answered %d: %s", answer.Code, answer.Body)
	}
	if comparable(week, now) || comparable(month, now) {
		t.Error("deleted days still count as days without activity")
	}
	if !comparable(week, now.AddDate(0, 0, 6)) {
		t.Error("periods after the deleted days can't be compared")
	}
}
