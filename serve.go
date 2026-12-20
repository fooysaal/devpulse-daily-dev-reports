package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultTeamPort  = "7777"
	defaultListen    = ":" + defaultTeamPort
	maxRequestBytes  = 64 << 10
	maxNameChars     = 40
	minPasswordChars = 8
	passwordHashRuns = 600_000
	failedLoginDelay = time.Second
	sessionCookie    = "devpulse_session"
	sessionLifetime  = 30 * 24 * time.Hour
	maxFailedLogins  = 10
	failedLoginPause = time.Minute
	requestTimeout   = 30 * time.Second
	idleTimeout      = 2 * time.Minute

	githubCheckTimeout = 10 * time.Second
)

// githubAPI is a variable so that tests can replace it.
var githubAPI = "https://api.github.com"

//go:embed pages.html
var pagesHTML string

var (
	unsafeFileChars = regexp.MustCompile(`[^\p{L}\p{M}\p{N}_-]`)
	githubUsername  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,39}$`)
	pages           = template.Must(template.New("pages").Funcs(template.FuncMap{
		"tokens": tokenSummary,
		"prs":    prCount,
		"repo":   repoSummary,
		"link":   newNavLink,
	}).Parse(pagesHTML))
)

// unknownManagerHash makes an unknown login name take as long to check as a real one.
var unknownManagerHash = fmt.Sprintf("%d$%032x$%064x", passwordHashRuns, 0, 0)

type session struct {
	manager      string
	passwordHash string
	expires      time.Time
}

type loginFailures struct {
	count int
	last  time.Time
}

type teamDashboard struct {
	configPath string
	dataDir    string

	mu       sync.Mutex
	sessions map[string]session
	failures map[string]loginFailures
}

func newTeamDashboard(configPath, dataDir string) *teamDashboard {
	return &teamDashboard{configPath: configPath, dataDir: dataDir, sessions: map[string]session{}, failures: map[string]loginFailures{}}
}

func serve(configPath, addr, dataDir string) error {
	config, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if config.DashboardUser != "" || config.DashboardPassword != "" {
		if err := updateConfig(configPath, hashOldLogin); err != nil {
			return err
		}
	}
	dashboard := newTeamDashboard(configPath, dataDir)
	go updates.checkForever()
	log.Printf("devpulse %s serving on %s, reports in %s", version, addr, dataDir)
	server := newServer(dashboard.handler())
	server.Addr = addr
	return server.ListenAndServe()
}

func newServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: requestTimeout, IdleTimeout: idleTimeout}
}

func protect(handler http.Handler) http.Handler {
	return http.MaxBytesHandler(http.NewCrossOriginProtection().Handler(onlyCompleteForms(handler)), maxRequestBytes)
}

// onlyCompleteForms rejects a form that is too large or was cut off, because r.FormValue hides that and would let empty values overwrite saved ones.
func onlyCompleteForms(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := r.ParseForm()
		if err == nil {
			err = r.ParseMultipartForm(maxRequestBytes)
		}
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			showProblem(w, http.StatusRequestEntityTooLarge, "That is too large, so nothing was saved. Go back and shorten it.")
		case err != nil && !errors.Is(err, http.ErrNotMultipart):
			showProblem(w, http.StatusBadRequest, "The form didn't arrive completely, so nothing was saved. Go back and try again.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (t *teamDashboard) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", answerHealth(t.configPath))
	mux.HandleFunc("POST /report", t.receiveReport)
	mux.HandleFunc("GET /login", t.showLogin)
	mux.HandleFunc("POST /login", t.logIn)
	mux.HandleFunc("POST /logout", t.logOut)
	mux.HandleFunc("GET /", showNotFound)
	mux.HandleFunc("GET /{$}", t.managersOnly(t.showOverview))
	mux.HandleFunc("GET /performers", t.managersOnly(t.showPerformers))
	mux.HandleFunc("GET /team", t.managersOnly(t.showTeam))
	mux.HandleFunc("POST /team/devs", t.managersOnly(t.addDev))
	mux.HandleFunc("POST /team/devs/remove", t.managersOnly(t.removeDev))
	mux.HandleFunc("POST /team/managers", t.managersOnly(t.addManager))
	mux.HandleFunc("POST /team/managers/remove", t.managersOnly(t.removeManager))
	mux.HandleFunc("GET /settings", t.managersOnly(t.showSettings))
	mux.HandleFunc("POST /settings/team", t.managersOnly(t.saveTeamName))
	mux.HandleFunc("POST /settings/password", t.managersOnly(t.changePassword))
	mux.HandleFunc("POST /settings/github", t.managersOnly(t.saveGitHubToken))
	mux.HandleFunc("POST /settings/reclaim", t.managersOnly(t.reclaimSpace))
	mux.HandleFunc("GET /help", t.managersOnly(t.showHelp))
	mux.HandleFunc("POST /update", t.managersOnly(t.installUpdate))
	return protect(mux)
}

func answerHealth(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(instanceID(configPath)))
	}
}

// instanceID tells setup that it reached its own dashboard and not another user's on the same port.
func instanceID(configPath string) string {
	if absolute, err := filepath.Abs(configPath); err == nil {
		configPath = absolute
	}
	return fmt.Sprintf("devpulse %x", sha256.Sum256([]byte(configPath)))
}

func renderPage(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := pages.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

type problemPage struct {
	Message string
}

func showProblem(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	renderPage(w, "problem", problemPage{Message: message})
}

func showNotFound(w http.ResponseWriter, r *http.Request) {
	showProblem(w, http.StatusNotFound, "There is no page at this address.")
}

// showUnreadableSettings keeps the details in the log, because anyone on the network can open the login page.
func showUnreadableSettings(w http.ResponseWriter, err error) {
	log.Printf("read settings: %v", err)
	showProblem(w, http.StatusInternalServerError, "This dashboard can't read its settings file. Run devpulse setup on the dashboard's computer to see what's wrong.")
}

func hashOldLogin(config *Config) error {
	if len(config.Managers) == 0 && config.DashboardPassword != "" {
		if err := setManagerPassword(config, firstNonEmpty(config.DashboardUser, "lead"), config.DashboardPassword); err != nil {
			return err
		}
	}
	config.DashboardUser, config.DashboardPassword = "", ""
	return nil
}

func setManagerPassword(config *Config, name, password string) error {
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := pbkdf2.Key(sha256.New, password, salt, passwordHashRuns, sha256.Size)
	if err != nil {
		return err
	}
	if config.Managers == nil {
		config.Managers = map[string]string{}
	}
	config.Managers[name] = fmt.Sprintf("%d$%x$%x", passwordHashRuns, salt, hash)
	return nil
}

func passwordMatches(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 3 {
		return false
	}
	runs, runsErr := strconv.Atoi(parts[0])
	salt, saltErr := hex.DecodeString(parts[1])
	want, hashErr := hex.DecodeString(parts[2])
	if runsErr != nil || saltErr != nil || hashErr != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, runs, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

type loginPage struct {
	Name       string
	Error      string
	NoLogins   bool
	LoginEnded bool
	ChangeLost bool
}

func (t *teamDashboard) showLogin(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(t.configPath)
	if err != nil {
		showUnreadableSettings(w, err)
		return
	}
	renderPage(w, "login", loginPage{
		NoLogins:   len(config.Managers) == 0,
		LoginEnded: r.URL.Query().Has("ended"),
		ChangeLost: r.URL.Query().Get("ended") == "change",
	})
}

func (t *teamDashboard) logIn(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(t.configPath)
	if err != nil {
		showUnreadableSettings(w, err)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	address := hostName(r.RemoteAddr)
	if !t.mayTryLogin(address) {
		w.WriteHeader(http.StatusTooManyRequests)
		renderPage(w, "login", loginPage{Name: name, Error: "Too many wrong passwords. Wait a minute, then try again."})
		return
	}
	passwordHash := firstNonEmpty(config.Managers[name], unknownManagerHash)
	if !passwordMatches(passwordHash, r.FormValue("password")) {
		time.Sleep(failedLoginDelay)
		w.WriteHeader(http.StatusUnauthorized)
		renderPage(w, "login", loginPage{Name: name, Error: "That login name and password don't match. Check both and try again."})
		return
	}

	id := randomSecret(32)
	expires := time.Now().Add(sessionLifetime)
	t.mu.Lock()
	for oldID, old := range t.sessions {
		if time.Now().After(old.expires) {
			delete(t.sessions, oldID)
		}
	}
	t.sessions[id] = session{manager: name, passwordHash: passwordHash, expires: expires}
	t.mu.Unlock()
	t.forgetFailedLogins(address)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", Expires: expires, HttpOnly: true, Secure: scheme(r) == "https", SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// mayTryLogin counts each try as failed until it succeeds, so parallel guesses are limited too.
func (t *teamDashboard) mayTryLogin(address string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for other, failed := range t.failures {
		if time.Since(failed.last) >= failedLoginPause {
			delete(t.failures, other)
		}
	}
	failed := t.failures[address]
	if failed.count >= maxFailedLogins {
		return false
	}
	t.failures[address] = loginFailures{count: failed.count + 1, last: time.Now()}
	return true
}

func (t *teamDashboard) forgetFailedLogins(address string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.failures, address)
}

func (t *teamDashboard) logOut(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		t.mu.Lock()
		delete(t.sessions, cookie.Value)
		t.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

type managerHandler func(w http.ResponseWriter, r *http.Request, config Config, manager string)

func (t *teamDashboard) managersOnly(next managerHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		config, err := loadConfig(t.configPath)
		if err != nil {
			showUnreadableSettings(w, err)
			return
		}
		manager := t.loggedInManager(r, config)
		if manager == "" {
			http.Redirect(w, r, loginAddress(r), http.StatusSeeOther)
			return
		}
		next(w, r, config, manager)
	}
}

// loginAddress lets the login page explain why someone who was logged in sees it again.
func loginAddress(r *http.Request) string {
	if r.Method == http.MethodPost {
		return "/login?ended=change"
	}
	if _, err := r.Cookie(sessionCookie); err != nil {
		return "/login"
	}
	return "/login?ended"
}

func (t *teamDashboard) loggedInManager(r *http.Request, config Config) string {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	current, found := t.sessions[cookie.Value]
	if !found || time.Now().After(current.expires) || config.Managers[current.manager] != current.passwordHash {
		return ""
	}
	return current.manager
}

type devCard struct {
	Name   string
	Report *Report
}

type navLink struct {
	Address string
	Label   string
	Current bool
}

func newNavLink(address, label string, current bool) navLink {
	return navLink{Address: address, Label: label, Current: current}
}

type navBar struct {
	Page     string
	Title    string
	Username string
	Update   updateNotice
}

func teamNav(page string, config Config, manager string) navBar {
	return navBar{Page: page, Title: firstNonEmpty(config.TeamName, "devpulse"), Username: manager, Update: newUpdateNotice()}
}

type overviewPage struct {
	Nav      navBar
	Date     string
	IsToday  bool
	HasDevs  bool
	Cards    []devCard
	Reported int
	Team     Report
}

func (t *teamDashboard) showOverview(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	today := time.Now().Format(time.DateOnly)
	date := firstNonEmpty(r.URL.Query().Get("date"), today)
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		showProblem(w, http.StatusBadRequest, "That isn't a valid day. Choose one on the overview.")
		return
	}
	reports := loadReports(t.dataDir, date)
	renderPage(w, "overview", overviewPage{
		Nav:      teamNav("overview", config, manager),
		Date:     date,
		IsToday:  date == today,
		HasDevs:  len(config.Tokens) > 0,
		Cards:    devCards(config.Tokens, reports),
		Reported: len(reports),
		Team:     teamTotals(reports),
	})
}

func devCards(devs map[string]string, reports []Report) []devCard {
	byName := map[string]*Report{}
	names := sortedKeys(devs)
	for i, report := range reports {
		byName[report.Name] = &reports[i]
		if _, current := devs[report.Name]; !current {
			names = append(names, report.Name)
		}
	}
	cards := make([]devCard, len(names))
	for i, name := range names {
		cards[i] = devCard{Name: name, Report: byName[name]}
	}
	return cards
}

func loadReports(dataDir, date string) []Report {
	byName := map[string][]Report{}
	for _, report := range storedReports(dataDir, date) {
		byName[report.Name] = append(byName[report.Name], report)
	}
	var reports []Report
	for _, computers := range byName {
		reports = append(reports, mergeComputers(computers))
	}
	slices.SortFunc(reports, func(a, b Report) int { return strings.Compare(a.Name, b.Name) })
	return reports
}

func storedReports(dataDir, date string) map[string]Report {
	paths, _ := filepath.Glob(filepath.Join(dataDir, date, "*.json"))
	reports := map[string]Report{}
	for _, path := range paths {
		if report, err := readReport(path); err == nil {
			reports[path] = report
		}
	}
	return reports
}

// mergeComputers combines one dev's reports from several computers.
func mergeComputers(reports []Report) Report {
	if len(reports) == 1 {
		return reports[0]
	}
	slices.SortFunc(reports, func(a, b Report) int { return strings.Compare(a.Machine, b.Machine) })
	merged := reports[0]
	merged.Agents = teamTotals(reports).Agents
	merged.Repos = nil
	var notes []string
	for _, report := range reports {
		if report.SentAt.After(merged.SentAt) {
			merged.SentAt = report.SentAt
		}
		if report.PRs != nil && (merged.PRs == nil || *report.PRs > *merged.PRs) {
			merged.PRs = report.PRs
		}
		if report.Note != "" && !slices.Contains(notes, report.Note) {
			notes = append(notes, report.Note)
		}
		for _, repo := range addUpSameNames(report.Repos) {
			index := slices.IndexFunc(merged.Repos, func(other RepoStats) bool { return other.Name == repo.Name })
			if index < 0 {
				merged.Repos = append(merged.Repos, repo)
				continue
			}
			// ponytail: a pulled commit shows up on both computers, so take the larger count; send commit hashes if unpushed work on both must add up
			merged.Repos[index].Commits = max(merged.Repos[index].Commits, repo.Commits)
			merged.Repos[index].Pushes += repo.Pushes
		}
	}
	merged.Note = strings.Join(notes, "\n")
	merged.addUpRepos()
	return merged
}

// addUpSameNames combines repos in folders with the same name, such as work/api and personal/api, so that comparing by name can't mix them up.
func addUpSameNames(repos []RepoStats) []RepoStats {
	var combined []RepoStats
	for _, repo := range repos {
		index := slices.IndexFunc(combined, func(other RepoStats) bool { return other.Name == repo.Name })
		if index < 0 {
			combined = append(combined, repo)
			continue
		}
		combined[index].Commits += repo.Commits
		combined[index].Pushes += repo.Pushes
	}
	return combined
}

func (r *Report) addUpRepos() {
	r.Commits, r.Pushes = 0, 0
	for _, repo := range r.Repos {
		r.Commits += repo.Commits
		r.Pushes += repo.Pushes
	}
}

type setupCommand struct {
	Label   string
	Command string
}

type devAccess struct {
	Name      string
	Unix      setupCommand
	Windows   setupCommand
	Uninstall setupCommand
	Version   string
	Open      bool
}

type teamPage struct {
	Nav         navBar
	Manager     string
	Managers    []string
	Devs        []devAccess
	MinPassword int
	MaxName     int
	NewDev      string
	NewManager  string
	Error       string
	Done        string
}

func (t *teamDashboard) installUpdate(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	log.Printf("%s starts an update", manager)
	installUpdateFromPage("serve")(w, r)
}

func (t *teamDashboard) showTeam(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	t.renderTeam(w, r, config, manager, "")
}

func (t *teamDashboard) renderTeam(w http.ResponseWriter, r *http.Request, config Config, manager, problem string) {
	data := teamPage{
		Nav:         teamNav("team", config, manager),
		Manager:     manager,
		Managers:    sortedKeys(config.Managers),
		MinPassword: minPasswordChars,
		MaxName:     maxNameChars,
		Error:       problem,
		Done:        doneMessages[r.URL.Query().Get("done")],
	}
	if problem != "" {
		data.NewDev, data.NewManager = typedName(r, "/team/devs"), typedName(r, "/team/managers")
	}
	server := serverAddress(r)
	versions := devVersions(t.dataDir)
	for _, name := range sortedKeys(config.Tokens) {
		if name == r.URL.Query().Get("added") {
			data.Done = name + " was added. Send them the setup command below."
		}
		unix, windows := devCommands(name, config.Tokens[name], server)
		data.Devs = append(data.Devs, devAccess{
			Name:      name,
			Unix:      setupCommand{Label: "Linux or macOS (Terminal)", Command: unix},
			Windows:   setupCommand{Label: "Windows (PowerShell)", Command: windows},
			Uninstall: setupCommand{Label: "Uninstall token", Command: uninstallToken(config.Tokens[name])},
			Version:   describeVersions(versions[name]),
			Open:      name == r.URL.Query().Get("added"),
		})
	}
	if problem != "" {
		w.WriteHeader(http.StatusBadRequest)
	}
	renderPage(w, "team", data)
}

var doneMessages = map[string]string{
	"dev-removed":     "The dev was removed and can't send reports any more. Past reports stay.",
	"manager-added":   "The manager was added. Give them their login name and password yourself.",
	"manager-removed": "The manager was removed and can't log in any more.",
	"team-name":       "The team name was saved.",
	"password":        "Your password was changed. You're logged out everywhere else.",
	"github-saved":    "The GitHub token works and was saved. Pull requests are counted from the next sync.",
	"github-unsure":   "The GitHub token was saved, but GitHub couldn't be reached to check it.",
	"github-removed":  "The GitHub token was removed. Pull requests are no longer counted.",
	"dev-settings":    "Your settings were saved.",
}

// typedName keeps what was typed into a rejected form, so it can be corrected instead of typed again.
func typedName(r *http.Request, form string) string {
	if r.URL.Path != form {
		return ""
	}
	return r.PostFormValue("name")
}

func (t *teamDashboard) changeTeam(w http.ResponseWriter, r *http.Request, manager, next string, change func(*Config) error) {
	if err := updateConfig(t.configPath, change); err != nil {
		config, _ := loadConfig(t.configPath)
		t.renderTeam(w, r, config, manager, err.Error())
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

type settingsPage struct {
	Nav            navBar
	TeamName       string
	HasGitHubToken bool
	MinPassword    int
	MaxName        int
	Storage        storagePanel
	Error          string
	Done           string
}

func (t *teamDashboard) showSettings(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	t.renderSettings(w, r, config, manager, "")
}

func (t *teamDashboard) renderSettings(w http.ResponseWriter, r *http.Request, config Config, manager, problem string) {
	storage, err := newStoragePanel(t.dataDir, r.URL.Query())
	if err != nil {
		storage.Error = err.Error()
	}
	teamName := config.TeamName
	if problem != "" {
		teamName = firstNonEmpty(typedName(r, "/settings/team"), teamName)
	}
	if problem != "" || err != nil {
		w.WriteHeader(http.StatusBadRequest)
	}
	renderPage(w, "settings", settingsPage{
		Nav:            teamNav("settings", config, manager),
		TeamName:       teamName,
		HasGitHubToken: config.GitHubToken != "",
		MinPassword:    minPasswordChars,
		MaxName:        maxNameChars,
		Storage:        storage,
		Error:          problem,
		Done:           doneMessages[r.URL.Query().Get("done")],
	})
}

func (t *teamDashboard) changeSettings(w http.ResponseWriter, r *http.Request, manager, done string, change func(*Config) error) {
	if err := updateConfig(t.configPath, change); err != nil {
		config, _ := loadConfig(t.configPath)
		t.renderSettings(w, r, config, manager, err.Error())
		return
	}
	http.Redirect(w, r, "/settings?done="+done, http.StatusSeeOther)
}

func (t *teamDashboard) saveTeamName(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	name := strings.TrimSpace(r.FormValue("name"))
	t.changeSettings(w, r, manager, "team-name", func(config *Config) error {
		if utf8.RuneCountInString(name) > maxNameChars || strings.ContainsFunc(name, unicode.IsControl) {
			return fmt.Errorf("Use a name of up to %d characters.", maxNameChars)
		}
		config.TeamName = name
		return nil
	})
}

func (t *teamDashboard) changePassword(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	address := hostName(r.RemoteAddr)
	if !t.mayTryLogin(address) {
		t.renderSettings(w, r, config, manager, "Too many wrong passwords. Wait a minute, then try again.")
		return
	}
	currentHash := config.Managers[manager]
	if !passwordMatches(currentHash, r.FormValue("current")) {
		time.Sleep(failedLoginDelay)
		t.renderSettings(w, r, config, manager, "Your current password isn't right.")
		return
	}
	t.forgetFailedLogins(address)
	password := r.FormValue("password")
	t.changeSettings(w, r, manager, "password", func(config *Config) error {
		if config.Managers[manager] != currentHash {
			return errors.New("Your login was changed or removed in the meantime. Log in again.")
		}
		if err := checkPassword(password); err != nil {
			return err
		}
		if err := setManagerPassword(config, manager, password); err != nil {
			return err
		}
		t.keepLoggedIn(r, config.Managers[manager])
		return nil
	})
}

// keepLoggedIn updates only the session that changed the password, so every other one is logged out.
func (t *teamDashboard) keepLoggedIn(r *http.Request, passwordHash string) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	current := t.sessions[cookie.Value]
	current.passwordHash = passwordHash
	t.sessions[cookie.Value] = current
}

type helpPage struct {
	Nav            navBar
	Version        string
	UpdateUnix     setupCommand
	UpdateWindows  setupCommand
	SyncMinutes    int
	DashboardsPort string
}

func (t *teamDashboard) showHelp(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	help := newHelpPage(teamNav("help", config, manager))
	help.DashboardsPort = listenPort(config.Listen)
	renderPage(w, "help", help)
}

func newHelpPage(nav navBar) helpPage {
	return helpPage{
		Nav:           nav,
		Version:       version,
		UpdateUnix:    unixInstall(),
		UpdateWindows: windowsInstall(),
		SyncMinutes:   int(syncInterval.Minutes()),
	}
}

func unixInstall() setupCommand {
	return setupCommand{Label: "Linux or macOS (Terminal)", Command: "curl -fsSL " + installScriptURL + " | sh"}
}

func windowsInstall() setupCommand {
	return setupCommand{Label: "Windows (PowerShell)", Command: "irm " + installPowerShellURL + " | iex"}
}

func (t *teamDashboard) addDev(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	name := strings.TrimSpace(r.FormValue("name"))
	t.changeTeam(w, r, manager, "/team?added="+url.QueryEscape(name), func(config *Config) error {
		if err := checkNewName(name, config.Tokens); err != nil {
			return err
		}
		if config.Tokens == nil {
			config.Tokens = map[string]string{}
		}
		config.Tokens[name] = randomSecret(24)
		return nil
	})
}

func (t *teamDashboard) removeDev(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	t.changeTeam(w, r, manager, "/team?done=dev-removed", func(config *Config) error {
		delete(config.Tokens, r.FormValue("name"))
		return nil
	})
}

func (t *teamDashboard) addManager(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	name, password := strings.TrimSpace(r.FormValue("name")), r.FormValue("password")
	t.changeTeam(w, r, manager, "/team?done=manager-added", func(config *Config) error {
		if err := checkNewName(name, config.Managers); err != nil {
			return err
		}
		if err := checkPassword(password); err != nil {
			return err
		}
		return setManagerPassword(config, name, password)
	})
}

func (t *teamDashboard) removeManager(w http.ResponseWriter, r *http.Request, _ Config, manager string) {
	t.changeTeam(w, r, manager, "/team?done=manager-removed", func(config *Config) error {
		if r.FormValue("name") == manager {
			return errors.New("You can't remove yourself. Ask another manager to do it.")
		}
		delete(config.Managers, r.FormValue("name"))
		return nil
	})
}

func (t *teamDashboard) saveGitHubToken(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	token, done := strings.TrimSpace(r.FormValue("token")), "github-removed"
	if token != "" {
		status, err := githubTokenStatus(token)
		switch {
		case status == http.StatusUnauthorized:
			t.renderSettings(w, r, config, manager, "GitHub doesn't accept that token, so it wasn't saved. Check that you copied all of it and that it hasn't expired.")
			return
		case err != nil || status != http.StatusOK:
			log.Printf("check the GitHub token: status %d, %v", status, err)
			done = "github-unsure"
		default:
			done = "github-saved"
		}
	}
	t.changeSettings(w, r, manager, done, func(config *Config) error {
		config.GitHubToken = token
		return nil
	})
}

func githubTokenStatus(token string) (int, error) {
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return http.StatusUnauthorized, nil
	}
	request, err := http.NewRequest(http.MethodGet, githubAPI+"/rate_limit", nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: githubCheckTimeout}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	response.Body.Close()
	return response.StatusCode, nil
}

// checkNewName compares report file names, since names that differ only in case or punctuation would overwrite each other's reports.
func checkNewName(name string, existing map[string]string) error {
	if name == "" {
		return errors.New("Enter a name.")
	}
	if utf8.RuneCountInString(name) > maxNameChars || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("Use a name of up to %d characters.", maxNameChars)
	}
	for other := range existing {
		if strings.EqualFold(reportFileName(other), reportFileName(name)) {
			return fmt.Errorf("%s is already added. Use a different name.", other)
		}
	}
	return nil
}

func checkPassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordChars {
		return fmt.Errorf("The password needs at least %d characters.", minPasswordChars)
	}
	return nil
}

func scheme(r *http.Request) string {
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		return "https"
	}
	return "http"
}

// serverAddress is the address devs should use: what the manager typed, or the LAN address when they're on localhost.
func serverAddress(r *http.Request) string {
	host := r.Host
	if isLoopbackHost(hostName(host)) {
		_, port, _ := net.SplitHostPort(host)
		host = net.JoinHostPort(lanIP(), firstNonEmpty(port, "80"))
	}
	if scheme(r) == "http" && !strings.Contains(strings.TrimPrefix(host, "["+hostName(host)+"]"), ":") {
		host += ":80"
	}
	return scheme(r) + "://" + host
}

func devCommands(name, token, server string) (unix, windows string) {
	unix = fmt.Sprintf("curl -fsSL %s | sh -s -- -name %s -token %s -server %s", installScriptURL, shellQuote(name), token, shellQuote(server))
	windows = fmt.Sprintf("& ([scriptblock]::Create((irm %s))) -Name %s -Token %s -Server %s", installPowerShellURL, powershellQuote(name), token, powershellQuote(server))
	return unix, windows
}

func timeAgo(elapsed time.Duration) string {
	switch {
	case elapsed < time.Minute:
		return "just now"
	case elapsed < time.Hour:
		return fmt.Sprintf("%d min ago", int(elapsed.Minutes()))
	}
	return fmt.Sprintf("%d h ago", int(elapsed.Hours()))
}

func devForToken(tokens map[string]string, authorization string) string {
	given, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || given == "" {
		return ""
	}
	for name, secret := range tokens {
		if secret != "" && subtle.ConstantTimeCompare([]byte(given), []byte(secret)) == 1 {
			return name
		}
	}
	return ""
}

func (t *teamDashboard) receiveReport(w http.ResponseWriter, r *http.Request) {
	config, err := loadConfig(t.configPath)
	if err != nil {
		log.Printf("receive report: %v", err)
		http.Error(w, "could not read the dashboard config", http.StatusInternalServerError)
		return
	}
	name := devForToken(config.Tokens, r.Header.Get("Authorization"))
	if name == "" {
		http.Error(w, "unknown token", http.StatusUnauthorized)
		return
	}

	var report Report
	err = json.NewDecoder(r.Body).Decode(&report)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "invalid report: "+err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := time.Parse(time.DateOnly, report.Date); err != nil {
		http.Error(w, "invalid date", http.StatusBadRequest)
		return
	}

	report.Name = name
	report.Version = report.Version[:min(len(report.Version), maxNameChars)]
	report.PRs = countPRs(config.GitHubToken, report.GitHub, report.Since)
	path := filepath.Join(t.dataDir, report.Date, reportFileName(name))
	if report.Machine != "" {
		path = strings.TrimSuffix(path, ".json") + "@" + reportFileName(report.Machine[:min(len(report.Machine), maxNameChars)])
	}
	stored := storedReports(t.dataDir, report.Date)
	if report.PRs == nil && stored[path].GitHub == report.GitHub {
		report.PRs = stored[path].PRs
	}

	if err := writeJSON(path, report); err != nil {
		log.Printf("save report from %s: %v", name, err)
		http.Error(w, "could not save report", http.StatusInternalServerError)
		return
	}
	removeOlderFormats(stored, path, name)
	log.Printf("report from %s for %s", name, report.Date)
	w.Write([]byte("ok\n"))
}

// removeOlderFormats drops reports this one replaces: devpulse used to save them without a computer, and with "_" for non-English letters.
func removeOlderFormats(stored map[string]Report, savedPath, name string) {
	for path, report := range stored {
		if path != savedPath && report.Name == name && report.Machine == "" {
			os.Remove(path)
		}
	}
}

func readReport(path string) (Report, error) {
	var report Report
	data, err := os.ReadFile(path)
	if err != nil {
		return report, err
	}
	return report, json.Unmarshal(data, &report)
}

func reportFileName(name string) string {
	return unsafeFileChars.ReplaceAllString(name, "_") + ".json"
}

func countPRs(token, user string, since time.Time) *int {
	if token == "" || !githubUsername.MatchString(user) || since.IsZero() {
		return nil
	}
	query := url.Values{
		"q":        {fmt.Sprintf("type:pr author:%s created:%s..%s", user, since.Format(time.RFC3339), since.Add(24*time.Hour-time.Second).Format(time.RFC3339))},
		"per_page": {"1"},
	}
	request, err := http.NewRequest(http.MethodGet, githubAPI+"/search/issues?"+query.Encode(), nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/vnd.github+json")
	client := http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		log.Printf("github PR count for %s: %v", user, err)
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		log.Printf("github PR count for %s: %s", user, response.Status)
		return nil
	}
	var result struct {
		TotalCount int `json:"total_count"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return nil
	}
	return &result.TotalCount
}

func teamTotals(reports []Report) Report {
	team := Report{Name: "Team total"}
	agentIndex := map[string]int{}
	for _, report := range reports {
		for _, agent := range report.Agents {
			index, seen := agentIndex[agent.Name]
			if !seen {
				index = len(team.Agents)
				agentIndex[agent.Name] = index
				team.Agents = append(team.Agents, AgentStats{Name: agent.Name})
			}
			total := &team.Agents[index]
			total.Sessions += agent.Sessions
			total.Prompts += agent.Prompts
			total.Cost += agent.Cost
			total.addTokens(agent.Tokens)
		}
		team.Commits += report.Commits
		team.Pushes += report.Pushes
		if report.PRs != nil {
			if team.PRs == nil {
				team.PRs = new(int)
			}
			*team.PRs += *report.PRs
		}
	}
	return team
}

func (r Report) TotalPrompts() int {
	total := 0
	for _, agent := range r.Agents {
		total += agent.Prompts
	}
	return total
}

func (r Report) TotalSessions() int {
	total := 0
	for _, agent := range r.Agents {
		total += agent.Sessions
	}
	return total
}
