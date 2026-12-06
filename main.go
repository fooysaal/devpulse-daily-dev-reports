package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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

	Tokens            map[string]string `json:"tokens,omitempty"`
	Listen            string            `json:"listen,omitempty"`
	DataDir           string            `json:"data_dir,omitempty"`
	GitHubToken       string            `json:"github_token,omitempty"`
	DashboardUser     string            `json:"dashboard_user,omitempty"`
	DashboardPassword string            `json:"dashboard_password,omitempty"`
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
}

const commandTimeout = 60 * time.Second

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	command := os.Args[1]
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	configPath := flags.String("config", defaultConfigPath(), "config file")
	addr := flags.String("addr", "", "listen address (serve), default from config or :7777")
	dataDir := flags.String("data", "", "reports directory (serve), default from config")
	name := flags.String("name", "", "your name (setup)")
	server := flags.String("server", "", "manager URL (setup)")
	token := flags.String("token", "", "your token from the manager (setup)")
	flags.Parse(os.Args[2:])

	if command == "version" {
		fmt.Println("devpulse", version)
		return
	}

	config, err := loadConfig(*configPath)
	if command == "setup" && errors.Is(err, fs.ErrNotExist) {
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
			config.Server = *server
		}
		if *token != "" {
			config.Token = *token
		}
		if err := setup(config, *configPath); err != nil {
			fail(err)
		}
	case "show":
		fmt.Print(formatReport(collect(config, time.Now())))
	case "send":
		report := collect(config, time.Now())
		fmt.Print(formatReport(report))
		if err := send(config, report); err != nil {
			fail(err)
		}
		fmt.Println("sent to", config.Server)
	case "serve":
		fail(serve(config, firstNonEmpty(*addr, config.Listen, ":7777"), expandHome(firstNonEmpty(*dataDir, config.DataDir, defaultDataDir()))))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: devpulse <command> [-config file]

  setup    interactive setup for a dev, the manager, or both
  show     preview today's report
  send     send today's report to the manager
  serve    run the team dashboard [-addr :7777] [-data dir]
  version  print the version`)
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

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "reports"
	}
	return filepath.Join(home, ".local", "share", "devpulse", "reports")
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
	return config, nil
}

func collect(config Config, now time.Time) Report {
	since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	report := Report{
		Name:   config.Name,
		GitHub: config.GitHub,
		Date:   since.Format(time.DateOnly),
		Since:  since,
		SentAt: now,
		Repos:  []RepoStats{},
	}
	report.Agents = collectAgents(since)

	for _, repo := range findRepos(config.Roots) {
		stats := RepoStats{
			Name:    filepath.Base(repo),
			Commits: countCommits(repo, since),
			Pushes:  countPushes(repo, since),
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
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func findRepos(roots []string) []string {
	if len(roots) == 0 {
		home, _ := os.UserHomeDir()
		roots = []string{home}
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

func countCommits(repo string, since time.Time) int {
	email, err := run(repo, "git", "config", "user.email")
	email = strings.TrimSpace(email)
	if err != nil || email == "" {
		return 0
	}
	out, err := run(repo, "git", "log", "--exclude=refs/stash", "--all", "--fixed-strings",
		"--author=<"+email+">", "--since="+since.Format(time.RFC3339), "--format=%H")
	if err != nil {
		return 0
	}
	return len(strings.Fields(out))
}

func countPushes(repo string, since time.Time) int {
	refs, err := run(repo, "git", "for-each-ref", "--format=%(refname)", "refs/remotes")
	if err != nil {
		return 0
	}
	pushes := 0
	for _, ref := range strings.Fields(refs) {
		out, err := run(repo, "git", "log", "--walk-reflogs", "--date=unix", "--format=%gd %gs", ref, "--")
		if err != nil {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "update by push") && reflogTime(line) >= since.Unix() {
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
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s", response.Status)
	}
	return nil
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
		fmt.Fprintf(&b, "  - %s: %d commits, %d pushes\n", repo.Name, repo.Commits, repo.Pushes)
	}
	return b.String()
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
