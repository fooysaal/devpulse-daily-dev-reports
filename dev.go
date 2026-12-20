package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	devAddress   = "127.0.0.1:7778"
	syncInterval = 30 * time.Minute
	historyDays  = 14
	maxNoteChars = 2000
)

func myReportPath(dataDir, date string) string {
	return filepath.Join(dataDir, date+".json")
}

// syncReports refreshes today's report, then sends every stored report the team dashboard hasn't accepted yet.
func syncReports(config Config, dataDir string, now time.Time) (Report, error) {
	if err := finishPreviousDay(config, dataDir, now); err != nil {
		return Report{}, err
	}
	today := collect(config, now)
	path := myReportPath(dataDir, today.Date)
	if previous, err := readReport(path); err == nil {
		today.Note = previous.Note
	}
	if err := writeJSON(path, today); err != nil {
		return today, err
	}

	var firstError error
	for _, report := range slices.Backward(loadMyReports(dataDir)) {
		if !report.SyncedAt.IsZero() {
			continue
		}
		err := send(config, report)
		if err == nil {
			report.SyncedAt = now
			err = writeJSON(myReportPath(dataDir, report.Date), report)
		}
		if err != nil && firstError == nil {
			firstError = err
		}
		if err != nil && !errors.Is(err, errReportRejected) {
			break
		}
	}
	if stored, err := readReport(path); err == nil {
		today = stored
	}
	return today, firstError
}

// finishPreviousDay adds the work done after that day's last sync, which the computer may have been off for.
func finishPreviousDay(config Config, dataDir string, now time.Time) error {
	today := dayOf(now)
	for _, report := range slices.Backward(loadMyReports(dataDir)) {
		date, err := time.ParseInLocation(time.DateOnly, report.Date, now.Location())
		day := dayOf(date)
		if err != nil || !day.start.Before(today.start) {
			continue
		}
		if !report.SentAt.Before(day.end) {
			return nil
		}
		finished := keepLargerCounts(report, collectDay(config, day, now))
		finished.Note = report.Note
		return writeJSON(myReportPath(dataDir, finished.Date), finished)
	}
	return nil
}

// keepLargerCounts protects a day's numbers from a recount after agents deleted old logs or branches were pruned.
func keepLargerCounts(stored, recounted Report) Report {
	for _, agent := range stored.Agents {
		index := slices.IndexFunc(recounted.Agents, func(other AgentStats) bool { return other.Name == agent.Name })
		if index < 0 {
			recounted.Agents = append(recounted.Agents, agent)
		} else {
			recounted.Agents[index] = largerCounts(agent, recounted.Agents[index])
		}
	}
	recounted.Repos = addUpSameNames(recounted.Repos)
	for _, repo := range addUpSameNames(stored.Repos) {
		index := slices.IndexFunc(recounted.Repos, func(other RepoStats) bool { return other.Name == repo.Name })
		if index < 0 {
			recounted.Repos = append(recounted.Repos, repo)
			continue
		}
		recounted.Repos[index].Commits = max(recounted.Repos[index].Commits, repo.Commits)
		recounted.Repos[index].Pushes = max(recounted.Repos[index].Pushes, repo.Pushes)
	}
	recounted.addUpRepos()
	return recounted
}

func loadMyReports(dataDir string) []Report {
	paths, _ := filepath.Glob(filepath.Join(dataDir, "*.json"))
	slices.Sort(paths)
	var reports []Report
	for _, path := range paths {
		if report, err := readReport(path); err == nil {
			reports = append(reports, report)
		}
	}
	return reports
}

type devDashboard struct {
	configPath string
	dataDir    string

	syncing sync.Mutex

	statusLock  sync.Mutex
	lastAttempt time.Time
	lastError   error
	lastNote    *noteResult
}

// devAddressAtStart moves to a free port when another program took the usual one, so that reports keep syncing.
func devAddressAtStart(config Config, configPath string) string {
	address := chooseDevAddress(config.DevListen, configPath)
	if usual := firstNonEmpty(config.DevListen, devAddress); address != usual {
		log.Printf("%s is already in use, moving to %s", usual, address)
		err := updateConfig(configPath, func(current *Config) error {
			current.DevListen = address
			return nil
		})
		if err != nil {
			log.Printf("could not save the new address: %v", err)
		}
	}
	return address
}

func serveDev(configPath, addr, dataDir string) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	dashboard := &devDashboard{configPath: configPath, dataDir: dataDir}
	go dashboard.syncForever()
	go updates.checkForever()
	log.Printf("devpulse %s personal dashboard on http://%s", version, addr)
	return newServer(dashboard.handler()).Serve(listener)
}

func (d *devDashboard) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", answerHealth(d.configPath))
	mux.HandleFunc("GET /", showNotFound)
	mux.HandleFunc("GET /{$}", d.showPage)
	mux.HandleFunc("GET /status", d.showStatus)
	mux.HandleFunc("POST /sync", func(w http.ResponseWriter, r *http.Request) {
		d.sync()
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("POST /note", d.saveNote)
	mux.HandleFunc("GET /settings", d.showSettings)
	mux.HandleFunc("POST /settings", d.saveSettings)
	mux.HandleFunc("GET /help", d.showHelp)
	mux.HandleFunc("POST /update", installUpdateFromPage("dev"))
	return onlyFromThisComputer(protect(mux))
}

// onlyFromThisComputer rejects other host names so a website can't reach this page by pointing its own domain at 127.0.0.1.
func onlyFromThisComputer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(hostName(r.Host)) {
			http.Error(w, "open this page at http://localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func hostName(hostPort string) string {
	if host, _, err := net.SplitHostPort(hostPort); err == nil {
		return host
	}
	return strings.Trim(hostPort, "[]")
}

func (d *devDashboard) syncForever() {
	d.sync()
	for range time.Tick(time.Minute) {
		if lastAttempt, _ := d.status(); syncDue(time.Now(), lastAttempt) {
			d.sync()
		}
	}
}

func syncDue(now, last time.Time) bool {
	// Round(0) drops the monotonic clock, which stops while a laptop sleeps.
	now, last = now.Round(0), last.Round(0)
	lastMinuteOfDay := now.Hour() == 23 && now.Minute() == 59
	clockMovedBack := now.Before(last)
	return clockMovedBack || now.Sub(last) >= syncInterval || (lastMinuteOfDay && now.Sub(last) >= 30*time.Second)
}

func (d *devDashboard) status() (time.Time, error) {
	d.statusLock.Lock()
	defer d.statusLock.Unlock()
	return d.lastAttempt, d.lastError
}

func (d *devDashboard) sync() {
	d.syncing.Lock()
	defer d.syncing.Unlock()
	d.syncLocked()
}

func (d *devDashboard) syncLocked() {
	startedAt := time.Now()
	config, err := loadConfig(d.configPath)
	if err == nil {
		_, err = syncReports(config, d.dataDir, startedAt)
	}
	d.statusLock.Lock()
	d.lastAttempt, d.lastError = startedAt, err
	d.statusLock.Unlock()
	if err != nil {
		log.Printf("sync: %v", err)
	}
}

func (d *devDashboard) saveNote(w http.ResponseWriter, r *http.Request) {
	note := strings.TrimSpace(strings.ReplaceAll(r.FormValue("note"), "\r\n", "\n"))
	if utf8.RuneCountInString(note) > maxNoteChars {
		showProblem(w, http.StatusBadRequest, fmt.Sprintf("An update can have up to %d characters, so yours wasn't saved. Go back and shorten it.", maxNoteChars))
		return
	}
	d.syncing.Lock()
	defer d.syncing.Unlock()
	today := time.Now().Format(time.DateOnly)
	date := firstNonEmpty(r.FormValue("date"), today)
	path := myReportPath(d.dataDir, filepath.Base(date))
	report, err := readReport(path)
	if err != nil && date != today {
		showProblem(w, http.StatusBadRequest, "There is no report for that day, so your update wasn't saved.")
		return
	}
	report.Date = date
	report.Note = note
	report.SyncedAt = time.Time{}
	if err := writeJSON(path, report); err != nil {
		showProblem(w, http.StatusInternalServerError, "Your update couldn't be saved on this computer: "+err.Error())
		return
	}
	d.syncLocked()
	d.rememberNoteResult(path, today)
	http.Redirect(w, r, "/?noted#update", http.StatusSeeOther)
}

// rememberNoteResult runs while syncing is locked, because the next sync marks today's report as not sent until it is done.
func (d *devDashboard) rememberNoteResult(path, today string) {
	report, err := readReport(path)
	if err != nil {
		log.Printf("read the saved update: %v", err)
		return
	}
	_, lastError := d.status()
	problem, _ := syncStatus(report.SyncedAt, lastError, time.Now())
	result := noteResult{Sent: !report.SyncedAt.IsZero(), Removed: report.Note == "", Problem: problem}
	if day, err := time.Parse(time.DateOnly, report.Date); err == nil && report.Date != today {
		result.PastDay = day.Format("2 January")
	}
	d.statusLock.Lock()
	defer d.statusLock.Unlock()
	d.lastNote = &result
}

func (d *devDashboard) takeNoteResult() *noteResult {
	d.statusLock.Lock()
	defer d.statusLock.Unlock()
	result := d.lastNote
	d.lastNote = nil
	return result
}

func showUnreadableDevSettings(w http.ResponseWriter, err error) {
	showProblem(w, http.StatusInternalServerError, "devpulse can't read its settings file. Correct the file, then try again. "+err.Error())
}

type devSettingsPage struct {
	Nav    navBar
	GitHub string
	Roots  string
	Repos  []string
	Server string
	Error  string
	Done   string
}

func devNav(page string, config Config) navBar {
	return navBar{Page: page, Title: "devpulse", Username: config.Name, Update: newUpdateNotice()}
}

func (d *devDashboard) showSettings(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(d.configPath)
	if err != nil {
		showUnreadableDevSettings(w, err)
		return
	}
	renderPage(w, "dev-settings", devSettingsPage{
		Nav:    devNav("settings", config),
		GitHub: config.GitHub,
		Roots:  strings.Join(config.Roots, "\n"),
		Repos:  findRepos(config.Roots),
		Server: config.Server,
		Done:   doneMessages[r.URL.Query().Get("done")],
	})
}

func (d *devDashboard) saveSettings(w http.ResponseWriter, r *http.Request) {
	github, rootsText := strings.TrimSpace(r.FormValue("github")), r.FormValue("roots")
	roots, err := checkDevSettings(github, rootsText)
	if err == nil {
		err = updateConfig(d.configPath, func(config *Config) error {
			config.GitHub, config.Roots = github, roots
			return nil
		})
	}
	if err != nil {
		config, _ := loadConfig(d.configPath)
		w.WriteHeader(http.StatusBadRequest)
		renderPage(w, "dev-settings", devSettingsPage{
			Nav:    devNav("settings", config),
			GitHub: github,
			Roots:  rootsText,
			Repos:  findRepos(config.Roots),
			Server: config.Server,
			Error:  err.Error(),
		})
		return
	}
	d.sync()
	http.Redirect(w, r, "/settings?done=dev-settings", http.StatusSeeOther)
}

func checkDevSettings(github, rootsText string) (roots []string, err error) {
	if github != "" && !githubUsername.MatchString(github) {
		return nil, errors.New("That isn't a valid GitHub username.")
	}
	for line := range strings.Lines(rootsText) {
		root := strings.TrimSpace(line)
		if root == "" {
			continue
		}
		if !filepath.IsAbs(expandHome(root)) {
			return nil, fmt.Errorf("Use the full path of %s, or start it with ~/.", root)
		}
		if !isDir(expandHome(root)) {
			return nil, fmt.Errorf("There is no folder called %s on this computer.", root)
		}
		roots = append(roots, root)
	}
	return roots, nil
}

func (d *devDashboard) showHelp(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(d.configPath)
	if err != nil {
		showUnreadableDevSettings(w, err)
		return
	}
	renderPage(w, "dev-help", newHelpPage(devNav("help", config)))
}

type syncState struct {
	Text string `json:"text"`
	OK   bool   `json:"ok"`
}

func (d *devDashboard) showStatus(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	today, _ := readReport(myReportPath(d.dataDir, now.Format(time.DateOnly)))
	_, lastError := d.status()
	var state syncState
	state.Text, state.OK = syncStatus(today.SyncedAt, lastError, now)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}

type historyBar struct {
	Label  string
	Value  int
	Height int
}

type historyChart struct {
	Title string
	Unit  string
	Bars  []historyBar
}

type noteResult struct {
	Sent    bool
	Removed bool
	Problem string
	PastDay string
}

type devPage struct {
	Nav          navBar
	Today        Report
	Days         []Report
	Charts       []historyChart
	Progress     progressPanel
	Status       string
	StatusOK     bool
	Waiting      int
	MaxNoteChars int
	NoteResult   *noteResult
	NoteSentAt   string
}

func (d *devDashboard) showPage(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(d.configPath)
	if err != nil {
		showUnreadableDevSettings(w, err)
		return
	}
	_, lastError := d.status()

	now := time.Now()
	reports := loadMyReports(d.dataDir)
	days := lastDays(reports, now)
	data := devPage{
		Nav:          devNav("today", config),
		Today:        days[len(days)-1],
		Days:         days,
		MaxNoteChars: maxNoteChars,
		Progress:     newProgressPanel(reports, now),
		Charts: []historyChart{
			dailyChart("Prompts per day", "prompts", days, Report.TotalPrompts),
			dailyChart("Commits per day", "commits", days, func(report Report) int { return report.Commits }),
		},
	}
	for _, report := range reports {
		if report.SyncedAt.IsZero() {
			data.Waiting++
		}
	}
	data.Status, data.StatusOK = syncStatus(data.Today.SyncedAt, lastError, now)
	if r.URL.Query().Has("noted") {
		data.NoteResult = d.takeNoteResult()
	}
	if data.Today.Note != "" && !data.Today.SyncedAt.IsZero() {
		data.NoteSentAt = data.Today.SyncedAt.Local().Format("15:04")
	}
	renderPage(w, "dev", data)
}

func syncStatus(syncedAt time.Time, lastError error, now time.Time) (string, bool) {
	switch {
	case errors.Is(lastError, errAccessRemoved):
		return "Your access was removed. Ask your manager for a new setup command.", false
	case errors.Is(lastError, errReportRejected):
		return "The team dashboard didn't accept a report. It will be tried again.", false
	case lastError != nil:
		return "Can't reach the team dashboard. Your reports are saved here and will be sent when it's back.", false
	case syncedAt.IsZero():
		return "Not synced yet today", false
	}
	return "Synced " + timeAgo(now.Sub(syncedAt)), true
}

func lastDays(reports []Report, now time.Time) []Report {
	byDate := map[string]Report{}
	for _, report := range reports {
		byDate[report.Date] = report
	}
	days := make([]Report, historyDays)
	for i := range days {
		date := now.AddDate(0, 0, i-historyDays+1).Format(time.DateOnly)
		days[i] = byDate[date]
		days[i].Date = date
	}
	return days
}

func dailyChart(title, unit string, days []Report, value func(Report) int) historyChart {
	chart := historyChart{Title: title, Unit: unit}
	highest := 1
	for _, day := range days {
		highest = max(highest, value(day))
	}
	for _, day := range days {
		date, _ := time.Parse(time.DateOnly, day.Date)
		chart.Bars = append(chart.Bars, historyBar{
			Label:  date.Format("2 Jan"),
			Value:  value(day),
			Height: value(day) * 100 / highest,
		})
	}
	return chart
}
