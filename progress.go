package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	streakDaysOff = 2
	week          = 7
	month         = 30
)

func (r Report) active() bool {
	return r.Commits > 0 || r.Pushes > 0 || r.TotalPrompts() > 0
}

type history struct {
	byDate       map[string]Report
	firstDay     string
	deletedUntil string
	today        time.Time
}

func newHistory(reports []Report, now time.Time) history {
	past := history{byDate: map[string]Report{}, today: now}
	for _, report := range reports {
		if report.Date > now.Format(time.DateOnly) {
			continue
		}
		past.byDate[report.Date] = report
		if past.firstDay == "" || report.Date < past.firstDay {
			past.firstDay = report.Date
		}
	}
	return past
}

type activity struct {
	Reports int
	Days    int
	Commits int
	Pushes  int
	Prompts int
	PRs     *int
}

func (h history) activityUntil(last time.Time, days int) activity {
	var total activity
	for i := range days {
		report, found := h.byDate[last.AddDate(0, 0, -i).Format(time.DateOnly)]
		if !found {
			continue
		}
		total.Reports++
		if report.active() {
			total.Days++
		}
		total.Commits += report.Commits
		total.Pushes += report.Pushes
		total.Prompts += report.TotalPrompts()
		if report.PRs != nil {
			if total.PRs == nil {
				total.PRs = new(int)
			}
			*total.PRs += *report.PRs
		}
	}
	return total
}

// recentAndBefore compares rolling periods, because the day a week starts on differs between countries.
func (h history) recentAndBefore(days int) (recent, before activity, comparable bool) {
	recent = h.activityUntil(h.today, days)
	before = h.activityUntil(h.today.AddDate(0, 0, -days), days)
	beforeStarts := h.today.AddDate(0, 0, 1-2*days).Format(time.DateOnly)
	return recent, before, h.firstDay != "" && h.firstDay <= beforeStarts && h.deletedUntil < beforeStarts
}

func (h history) streaks() (current, longest int) {
	var activeDays []string
	for date, report := range h.byDate {
		if report.active() {
			activeDays = append(activeDays, date)
		}
	}
	slices.Sort(activeDays)
	previous := ""
	for _, date := range activeDays {
		if previous == "" || daysOffBetween(previous, date) > streakDaysOff {
			current = 0
		}
		current++
		longest = max(longest, current)
		previous = date
	}
	if previous != "" && daysOffBetween(previous, h.today.Format(time.DateOnly)) > streakDaysOff {
		current = 0
	}
	return current, longest
}

func daysOffBetween(earlier, later string) int {
	from, _ := time.Parse(time.DateOnly, earlier)
	to, _ := time.Parse(time.DateOnly, later)
	return int(to.Sub(from).Hours()/24) - 1
}

func (h history) bestWeek() (commits int, lastDay time.Time) {
	for date := range h.byDate {
		day, err := time.Parse(time.DateOnly, date)
		if err != nil {
			continue
		}
		total := h.activityUntil(day, week).Commits
		if total > commits || (total == commits && day.After(lastDay)) {
			commits, lastDay = total, day
		}
	}
	return commits, lastDay
}

func signed(change int) string {
	if change == 0 {
		return "same"
	}
	return fmt.Sprintf("%+d", change)
}

type progressRow struct {
	Label       string
	Week        int
	WeekChange  string
	Month       int
	MonthChange string
}

type progressPanel struct {
	Streak        int
	LongestStreak int
	BestWeek      int
	BestWeekDays  string
	Rows          []progressRow
	MissingWeek   bool
	MissingMonth  bool
}

func newProgressPanel(reports []Report, now time.Time) progressPanel {
	past := newHistory(reports, now)
	var panel progressPanel
	panel.Streak, panel.LongestStreak = past.streaks()
	if commits, lastDay := past.bestWeek(); commits > 0 {
		panel.BestWeek = commits
		panel.BestWeekDays = lastDay.AddDate(0, 0, 1-week).Format("2 Jan") + " to " + lastDay.Format("2 Jan 2006")
	}

	thisWeek, weekBefore, weekComparable := past.recentAndBefore(week)
	thisMonth, monthBefore, monthComparable := past.recentAndBefore(month)
	panel.MissingWeek, panel.MissingMonth = !weekComparable, !monthComparable
	change := func(recent, before int, comparable bool) string {
		if !comparable {
			return "–"
		}
		return signed(recent - before)
	}
	addRow := func(label string, count func(activity) int) {
		panel.Rows = append(panel.Rows, progressRow{
			Label:       label,
			Week:        count(thisWeek),
			WeekChange:  change(count(thisWeek), count(weekBefore), weekComparable),
			Month:       count(thisMonth),
			MonthChange: change(count(thisMonth), count(monthBefore), monthComparable),
		})
	}
	addRow("Active days", func(a activity) int { return a.Days })
	addRow("Commits", func(a activity) int { return a.Commits })
	addRow("Pushes", func(a activity) int { return a.Pushes })
	addRow("Prompts", func(a activity) int { return a.Prompts })
	return panel
}

type performer struct {
	Name       string
	Place      int
	Recent     activity
	Before     activity
	Comparable bool
	Streak     int
}

func (p performer) Change(recent, before int) string {
	if !p.Comparable {
		return ""
	}
	return signed(recent - before)
}

// measure ranks by score, highest first. A nil score means the dev can't be ranked by it.
type measure struct {
	Key    string
	Label  string
	score  func(performer) []int
	result func(performer) string
}

var measures = []measure{
	{"days", "Active days",
		func(p performer) []int { return []int{p.Recent.Days} },
		func(p performer) string { return countOf(p.Recent.Days, "active day", "active days") }},
	{"commits", "Commits",
		func(p performer) []int { return []int{p.Recent.Commits} },
		func(p performer) string { return countOf(p.Recent.Commits, "commit", "commits") }},
	{"pushes", "Pushes",
		func(p performer) []int { return []int{p.Recent.Pushes} },
		func(p performer) string { return countOf(p.Recent.Pushes, "push", "pushes") }},
	{"prs", "Pull requests",
		func(p performer) []int {
			if p.Recent.PRs == nil {
				return nil
			}
			return []int{*p.Recent.PRs}
		},
		func(p performer) string { return countOf(*p.Recent.PRs, "PR", "PRs") }},
	{"improvement", "Improvement",
		func(p performer) []int {
			if !p.Comparable {
				return nil
			}
			return []int{p.Recent.Days - p.Before.Days, p.Recent.Commits - p.Before.Commits}
		},
		func(p performer) string {
			return fmt.Sprintf("Active days: %s, commits: %s", signed(p.Recent.Days-p.Before.Days), signed(p.Recent.Commits-p.Before.Commits))
		}},
}

func rank(performers []performer, by measure) []performer {
	score := func(p performer) []int {
		if p.Recent.Reports == 0 {
			return nil
		}
		return by.score(p)
	}
	group := func(p performer) int {
		switch {
		case p.Recent.Reports == 0:
			return 2
		case score(p) == nil:
			return 1
		}
		return 0
	}
	slices.SortFunc(performers, func(a, b performer) int {
		if order := group(a) - group(b); order != 0 {
			return order
		}
		if order := slices.Compare(score(b), score(a)); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	for i := range performers {
		switch {
		case score(performers[i]) == nil:
			performers[i].Place = 0
		case i > 0 && slices.Equal(score(performers[i]), score(performers[i-1])):
			performers[i].Place = performers[i-1].Place
		default:
			performers[i].Place = i + 1
		}
	}
	return performers
}

type podiumPlace struct {
	Place  int
	Names  string
	Result string
}

// podium shares a place between equal devs, and leaves out results of zero or less, which are nothing to celebrate.
func podium(ranked []performer, by measure) []podiumPlace {
	var places []podiumPlace
	for _, p := range ranked {
		if p.Place == 0 || p.Place > 3 {
			continue
		}
		if score := by.score(p); slices.Compare(score, make([]int, len(score))) <= 0 {
			continue
		}
		if last := len(places) - 1; last >= 0 && places[last].Place == p.Place {
			places[last].Names += ", " + p.Name
			continue
		}
		places = append(places, podiumPlace{Place: p.Place, Names: p.Name, Result: by.result(p)})
	}
	return places
}

func teamPerformers(config Config, dataDir string, days int, now time.Time) []performer {
	reports := map[string][]Report{}
	folders, _ := filepath.Glob(filepath.Join(dataDir, dayPattern))
	for _, folder := range folders {
		for _, report := range loadReports(dataDir, filepath.Base(folder)) {
			reports[report.Name] = append(reports[report.Name], report)
		}
	}
	var performers []performer
	for _, name := range sortedKeys(config.Tokens) {
		past := newHistory(reports[name], now)
		past.deletedUntil = config.ReclaimedUntil
		dev := performer{Name: name}
		dev.Recent, dev.Before, dev.Comparable = past.recentAndBefore(days)
		dev.Streak, _ = past.streaks()
		performers = append(performers, dev)
	}
	return performers
}

type performersPage struct {
	Nav        navBar
	Days       int
	By         measure
	Measures   []measure
	Podium     []podiumPlace
	Performers []performer
	Incomplete bool
}

func (t *teamDashboard) showPerformers(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	days := week
	if r.URL.Query().Get("days") == "30" {
		days = month
	}
	by := measures[0]
	if index := slices.IndexFunc(measures, func(m measure) bool { return m.Key == r.URL.Query().Get("by") }); index >= 0 {
		by = measures[index]
	}
	ranked := rank(teamPerformers(config, t.dataDir, days, time.Now()), by)
	renderPage(w, "performers", performersPage{
		Nav:        teamNav("performers", config, manager),
		Days:       days,
		By:         by,
		Measures:   measures,
		Podium:     podium(ranked, by),
		Performers: ranked,
		Incomplete: slices.ContainsFunc(ranked, func(p performer) bool { return !p.Comparable }),
	})
}

// devVersions maps each dev to the versions in their latest reports, one for each computer that differs.
func devVersions(dataDir string) map[string][]string {
	versions := map[string][]string{}
	latestDay := map[string]string{}
	folders, _ := filepath.Glob(filepath.Join(dataDir, dayPattern))
	slices.Sort(folders)
	// ponytail: looks at the last 30 stored days only; a dev silent for longer shows no version
	for _, folder := range slices.Backward(folders[max(0, len(folders)-month):]) {
		for _, report := range storedReports(dataDir, filepath.Base(folder)) {
			if latestDay[report.Name] == "" {
				latestDay[report.Name] = report.Date
			}
			if latestDay[report.Name] == report.Date && !slices.Contains(versions[report.Name], report.Version) {
				versions[report.Name] = append(versions[report.Name], report.Version)
			}
		}
	}
	return versions
}

func describeVersions(versions []string) string {
	var labels []string
	for _, reported := range versions {
		label := firstNonEmpty(reported, "v0.1.0-rc5 or older")
		if reported == "" || isNewer(version, reported) {
			label += " (needs an update)"
		}
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return strings.Join(labels, ", ")
}
