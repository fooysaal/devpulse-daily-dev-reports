package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Name   string   `json:"name,omitempty"`
	GitHub string   `json:"github,omitempty"`
	Server string   `json:"server,omitempty"`
	Token  string   `json:"token,omitempty"`
	Roots  []string `json:"roots,omitempty"`

	Machine   string `json:"machine,omitempty"`
	DevListen string `json:"dev_listen,omitempty"`

	TeamName          string            `json:"team_name,omitempty"`
	Managers          map[string]string `json:"managers,omitempty"`
	Tokens            map[string]string `json:"tokens,omitempty"`
	Listen            string            `json:"listen,omitempty"`
	DataDir           string            `json:"data_dir,omitempty"`
	ReclaimedUntil    string            `json:"reclaimed_until,omitempty"`
	GitHubToken       string            `json:"github_token,omitempty"`
	DashboardUser     string            `json:"dashboard_user,omitempty"`
	DashboardPassword string            `json:"dashboard_password,omitempty"`
}

func (c Config) hostsTeam() bool {
	return len(c.Managers)+len(c.Tokens) > 0 || c.DashboardUser != "" || c.Listen != ""
}

func (c Config) sendsReports() bool {
	return c.Server != "" && c.Token != ""
}

// reportsToOwnTeam is true on a manager's computer that also sends its own reports.
func (c Config) reportsToOwnTeam() bool {
	return c.Token != "" && slices.Contains(slices.Collect(maps.Values(c.Tokens)), c.Token)
}

func (c *Config) forgetTeam() {
	c.TeamName, c.Listen, c.DataDir, c.ReclaimedUntil, c.GitHubToken, c.DashboardUser, c.DashboardPassword = "", "", "", "", "", "", ""
	c.Managers, c.Tokens = nil, nil
}

func (c Config) teamURL() string {
	listen := firstNonEmpty(c.Listen, defaultListen)
	return "http://" + net.JoinHostPort(firstNonEmpty(listenHost(listen), "localhost"), listenPort(listen))
}

func (c Config) devURL() string {
	return "http://localhost:" + listenPort(firstNonEmpty(c.DevListen, devAddress))
}

type RepoStats struct {
	Name    string `json:"name"`
	Commits int    `json:"commits"`
	Pushes  int    `json:"pushes"`
}

type Report struct {
	Name    string       `json:"name"`
	GitHub  string       `json:"github,omitempty"`
	Date    string       `json:"date"`
	Since   time.Time    `json:"since"`
	SentAt  time.Time    `json:"sent_at"`
	Agents  []AgentStats `json:"agents"`
	Commits int          `json:"commits"`
	Pushes  int          `json:"pushes"`
	PRs     *int         `json:"prs"`
	Repos   []RepoStats  `json:"repos"`

	Machine  string    `json:"machine,omitempty"`
	Note     string    `json:"note,omitempty"`
	SyncedAt time.Time `json:"synced_at,omitzero"`
	Version  string    `json:"version,omitempty"`
}

const (
	commandTimeout    = 60 * time.Second
	outputGrace       = 2 * time.Second
	configLockTimeout = 5 * time.Second
)

var version = "dev"

var (
	errAccessRemoved  = errors.New("the team dashboard doesn't recognise your token; ask your manager for a new setup command")
	errReportRejected = errors.New("the team dashboard rejected the report")
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	command := os.Args[1]
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	configPath := flags.String("config", defaultConfigPath(), "config file")
	addr := flags.String("addr", "", "listen address (serve, dev)")
	dataDir := flags.String("data", "", "reports directory (serve, dev, send)")
	name := flags.String("name", "", "your name (setup)")
	server := flags.String("server", "", "manager URL (setup)")
	token := flags.String("token", "", "your token from the manager (setup)")
	flags.Parse(os.Args[2:])

	if command == "version" {
		fmt.Println("devpulse", version)
		return
	}
	if command == "update" {
		if err := updateFromTerminal(); err != nil {
			fail(err)
		}
		return
	}

	config, err := loadConfig(*configPath)
	if (command == "setup" || command == "show" || command == "uninstall") && errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		fail(err)
	}

	switch command {
	case "setup":
		if *name != "" {
			config.Name = *name
		}
		if *server != "" {
			config.Server = normalizeServer(*server)
		}
		if *token != "" {
			config.Token = *token
		}
		joinRequested := *server != "" || *token != ""
		if err := setup(config, *configPath, joinRequested); err != nil {
			fail(err)
		}
	case "uninstall":
		if err := uninstall(config, *configPath); err != nil {
			fail(err)
		}
	case "show":
		fmt.Print(formatReport(collect(config, time.Now())))
	case "send":
		report, err := syncReports(config, expandHome(firstNonEmpty(*dataDir, defaultDataDir("my-reports"))), time.Now())
		fmt.Print(formatReport(report))
		if err != nil {
			fail(err)
		}
		fmt.Println("sent to", config.Server)
	case "tray":
		if err := runTray(config, *configPath); err != nil {
			fail(err)
		}
	case "dev":
		fail(serveDev(*configPath, firstNonEmpty(*addr, devAddressAtStart(config, *configPath)), expandHome(firstNonEmpty(*dataDir, defaultDataDir("my-reports")))))
	case "serve":
		fail(serve(*configPath, firstNonEmpty(completeListenAddress(*addr), config.Listen, defaultListen), expandHome(firstNonEmpty(*dataDir, config.DataDir, defaultDataDir("reports")))))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: devpulse <command> [-config file]

  setup      create the team dashboard, or join one with -name -token -server
  show       preview today's report, sends nothing
  send       sync your reports to the team dashboard now
  dev        run your personal dashboard and automatic sync [-addr 127.0.0.1:7778]
  tray       show the system tray icon (Linux, Windows)
  serve      run the team dashboard [-addr :7777] [-data dir]
  update     install the newest version
  uninstall  remove devpulse from this computer
  version    print the version`)
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "devpulse:", err)
	os.Exit(1)
}

func defaultConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "devpulse.json"
	}
	return filepath.Join(dir, "devpulse.json")
}

func defaultDataDir(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return name
	}
	return filepath.Join(home, ".local", "share", "devpulse", name)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func loadConfig(path string) (Config, error) {
	var config Config
	data, err := os.ReadFile(path)
	if err != nil {
		return config, fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf("parse config %s: %w", path, err)
	}
	config.Listen = completeListenAddress(config.Listen)
	return config, nil
}

// completeListenAddress repairs addresses like "7000", because rc3 asked for one and saved whatever was typed.
func completeListenAddress(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if _, err := strconv.Atoi(address); err == nil {
		return ":" + address
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host = strings.Trim(address, "[]")
	}
	return net.JoinHostPort(host, firstNonEmpty(port, defaultTeamPort))
}

// lockConfig stops the setup, dev and serve processes from overwriting each other's changes to a shared config file.
func lockConfig(path string) (unlock func(), err error) {
	lock := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(configLockTimeout)
	for {
		file, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			file.Close()
			return func() { os.Remove(lock) }, nil
		}
		if !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > configLockTimeout {
			os.Remove(lock)
		} else if time.Now().After(deadline) {
			return nil, fmt.Errorf("could not lock the config file: %w", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// updateConfig re-reads the file before changing it, because the dev and manager sides can share one config.
func updateConfig(path string, change func(*Config) error) error {
	unlock, err := lockConfig(path)
	if err != nil {
		return err
	}
	defer unlock()
	config, err := loadConfig(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := change(&config); err != nil {
		return err
	}
	return saveConfig(path, config)
}

func saveConfig(path string, config Config) error {
	return writeJSON(path, config)
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(append(data, '\n'))
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func collect(config Config, now time.Time) Report {
	return collectDay(config, dayOf(now), now)
}

func dayOf(t time.Time) period {
	start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return period{start: start, end: start.AddDate(0, 0, 1)}
}

func collectDay(config Config, day period, now time.Time) Report {
	report := Report{
		Name:    config.Name,
		GitHub:  config.GitHub,
		Machine: config.Machine,
		Version: version,
		Date:    day.start.Format(time.DateOnly),
		Since:   day.start,
		SentAt:  now,
		Repos:   []RepoStats{},
	}
	report.Agents = collectAgents(day)

	for _, repo := range findRepos(config.Roots) {
		stats := RepoStats{
			Name:    filepath.Base(repo),
			Commits: countCommits(repo, day),
			Pushes:  countPushes(repo, day),
		}
		if stats.Commits == 0 && stats.Pushes == 0 {
			continue
		}
		report.Commits += stats.Commits
		report.Pushes += stats.Pushes
		report.Repos = append(report.Repos, stats)
	}
	return report
}

func run(dir string, name string, args ...string) (string, error) {
	return runWithEnv(dir, nil, name, args...)
}

// runInRepo stops a repo's own config from starting programs, because an unpacked download can contain a .git folder someone else wrote.
func runInRepo(repo string, args ...string) (string, error) {
	noFetching := []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none"}
	return runWithEnv(repo, noFetching, "git", append([]string{"-c", "log.showSignature=false"}, args...)...)
}

func runWithEnv(dir string, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	cmd.WaitDelay = outputGrace
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		// The command itself succeeded; only a child it left behind still holds the output open.
		err = nil
	}
	return string(out), err
}

func findRepos(roots []string) []string {
	if len(roots) == 0 {
		roots = detectRepoRoots()
	}
	seen := map[string]bool{}
	var repos []string
	for _, root := range roots {
		root = expandHome(root)
		// ponytail: fixed depth of 2 below each root; add a depth setting if repos sit deeper
		for _, pattern := range []string{".git", "*/.git", "*/*/.git"} {
			matches, _ := filepath.Glob(filepath.Join(root, pattern))
			for _, gitPath := range matches {
				repo := filepath.Dir(gitPath)
				if !seen[repo] {
					seen[repo] = true
					repos = append(repos, repo)
				}
			}
		}
	}
	sort.Strings(repos)
	return repos
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, path[1:])
	}
	return path
}

func countCommits(repo string, day period) int {
	email, err := runInRepo(repo, "config", "user.email")
	email = strings.TrimSpace(email)
	if err != nil || email == "" {
		return 0
	}
	out, err := runInRepo(repo, "log", "--exclude=refs/stash", "--all", "--fixed-strings",
		"--author=<"+email+">", "--since="+day.start.Format(time.RFC3339), "--until="+day.end.Add(-time.Second).Format(time.RFC3339), "--format=%H")
	if err != nil {
		return 0
	}
	return len(strings.Fields(out))
}

func countPushes(repo string, day period) int {
	refs, err := runInRepo(repo, "for-each-ref", "--format=%(refname)", "refs/remotes")
	if err != nil {
		return 0
	}
	pushes := 0
	for _, ref := range strings.Fields(refs) {
		out, err := runInRepo(repo, "log", "--walk-reflogs", "--date=unix", "--format=%gd %gs", ref, "--")
		if err != nil {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "update by push") && day.contains(time.Unix(reflogTime(line), 0)) {
				pushes++
			}
		}
	}
	return pushes
}

func reflogTime(line string) int64 {
	start := strings.Index(line, "@{")
	end := strings.Index(line, "}")
	if start < 0 || end < start {
		return 0
	}
	seconds, _ := strconv.ParseInt(line[start+2:end], 10, 64)
	return seconds
}

func send(config Config, report Report) error {
	if config.Server == "" || config.Token == "" {
		return fmt.Errorf("config needs server and token to send")
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(config.Server, "/")+"/report", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+config.Token)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return errAccessRemoved
	}
	return fmt.Errorf("%w: %s", errReportRejected, response.Status)
}

func formatReport(report Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s — %s\n", report.Name, report.Date)
	if len(report.Agents) == 0 {
		b.WriteString("Agents: no activity today\n")
	} else {
		b.WriteString("Agents:\n")
	}
	for _, agent := range report.Agents {
		if agent.Note != "" {
			fmt.Fprintf(&b, "  %s: %s\n", agent.Name, agent.Note)
			continue
		}
		fmt.Fprintf(&b, "  %s: %d sessions, %d prompts, %s\n", agent.Name, agent.Sessions, agent.Prompts, tokenSummary(agent.Tokens))
	}
	fmt.Fprintf(&b, "Git:\n  Commits today: %d   Pushes: %d   PRs: %s\n", report.Commits, report.Pushes, prCount(report.PRs))
	for _, repo := range report.Repos {
		fmt.Fprintf(&b, "  - %s: %s\n", repo.Name, repoSummary(repo))
	}
	if report.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", report.Note)
	}
	return b.String()
}

func repoSummary(repo RepoStats) string {
	return countOf(repo.Commits, "commit", "commits") + ", " + countOf(repo.Pushes, "push", "pushes")
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func prCount(prs *int) string {
	if prs == nil {
		return "n/a"
	}
	return strconv.Itoa(*prs)
}

func tokenSummary(tokens Tokens) string {
	summary := humanCount(tokens.Input+tokens.Cache.Write) + " in / " + humanCount(tokens.Output) + " out"
	if tokens.Cache.Read > 0 {
		summary += " (+" + humanCount(tokens.Cache.Read) + " cached)"
	}
	return summary
}

func humanCount(n int) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 1_000:
		return strconv.Itoa(n/1_000) + "k"
	}
	return strconv.Itoa(n)
}
