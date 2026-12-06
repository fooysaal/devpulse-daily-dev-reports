package main

import (
	"crypto/subtle"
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
	"sort"
	"strings"
	"time"
)

const (
	maxReportBytes    = 64 << 10
	discoveryPort     = 7777
	discoveryQuestion = "devpulse?"
	discoveryAnswer   = "devpulse "
)

var (
	unsafeFileChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	githubUsername  = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}$`)
	page            = template.Must(template.New("page").Funcs(template.FuncMap{
		"tokens": tokenSummary,
		"prs":    prCount,
	}).Parse(pageHTML))
)

func serve(config Config, addr, dataDir string) error {
	if len(config.Tokens) == 0 {
		return errors.New("serve needs a \"tokens\" map of dev name to secret in the config")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /report", func(w http.ResponseWriter, r *http.Request) {
		receiveReport(w, r, config, dataDir)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		showDashboard(w, r, config, dataDir)
	})
	if host, port, err := net.SplitHostPort(addr); err == nil && (host == "" || host == "0.0.0.0") {
		go answerDiscovery(port)
	}
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("devpulse %s serving on %s, reports in %s", version, addr, dataDir)
	legacyDir, _ := filepath.Abs("reports")
	if currentDir, _ := filepath.Abs(dataDir); currentDir != legacyDir && isDir(legacyDir) {
		log.Printf("./reports may hold reports from an older devpulse; move them to %s or run: devpulse serve -data reports", dataDir)
	}
	return server.ListenAndServe()
}

func answerDiscovery(httpPort string) {
	conn, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", discoveryPort))
	if err != nil {
		log.Printf("LAN discovery off: %v", err)
		return
	}
	buffer := make([]byte, 64)
	for {
		n, from, err := conn.ReadFrom(buffer)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		if string(buffer[:n]) == discoveryQuestion {
			conn.WriteTo([]byte(discoveryAnswer+httpPort), from)
		}
	}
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

func receiveReport(w http.ResponseWriter, r *http.Request, config Config, dataDir string) {
	name := devForToken(config.Tokens, r.Header.Get("Authorization"))
	if name == "" {
		http.Error(w, "unknown token", http.StatusUnauthorized)
		return
	}

	var report Report
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxReportBytes)).Decode(&report)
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
	report.PRs = countPRs(config.GitHubToken, report.GitHub, report.Since)

	if err := saveReport(dataDir, report); err != nil {
		log.Printf("save report from %s: %v", name, err)
		http.Error(w, "could not save report", http.StatusInternalServerError)
		return
	}
	log.Printf("report from %s for %s", name, report.Date)
	w.Write([]byte("ok\n"))
}

func saveReport(dataDir string, report Report) error {
	dir := filepath.Join(dataDir, report.Date)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, unsafeFileChars.ReplaceAllString(report.Name, "_")+".json")
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func countPRs(token, user string, since time.Time) *int {
	if token == "" || !githubUsername.MatchString(user) || since.IsZero() {
		return nil
	}
	query := url.Values{
		"q":        {fmt.Sprintf("type:pr author:%s created:>=%s", user, since.Format(time.RFC3339))},
		"per_page": {"1"},
	}
	request, err := http.NewRequest(http.MethodGet, "https://api.github.com/search/issues?"+query.Encode(), nil)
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

func showDashboard(w http.ResponseWriter, r *http.Request, config Config, dataDir string) {
	if config.DashboardPassword != "" {
		user, password, _ := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(config.DashboardUser)) == 1
		passwordOK := subtle.ConstantTimeCompare([]byte(password), []byte(config.DashboardPassword)) == 1
		if !userOK || !passwordOK {
			w.Header().Set("WWW-Authenticate", `Basic realm="devpulse"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	date := r.URL.Query().Get("date")
	if date == "" {
		date = time.Now().Format(time.DateOnly)
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		http.Error(w, "invalid date", http.StatusBadRequest)
		return
	}

	reports := loadReports(dataDir, date)
	data := struct {
		Date    string
		Reports []Report
		Team    Report
	}{date, reports, teamTotals(reports)}
	if err := page.Execute(w, data); err != nil {
		log.Printf("render dashboard: %v", err)
	}
}

func loadReports(dataDir, date string) []Report {
	paths, _ := filepath.Glob(filepath.Join(dataDir, date, "*.json"))
	reports := []Report{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var report Report
		if json.Unmarshal(data, &report) == nil {
			reports = append(reports, report)
		}
	}
	sort.Slice(reports, func(i, j int) bool { return reports[i].Name < reports[j].Name })
	return reports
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

const pageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>devpulse · {{.Date}}</title>
<style>
  :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
  body { max-width: 1100px; margin: 2rem auto; padding: 0 1rem; }
  header { display: flex; justify-content: space-between; align-items: center; gap: 1rem; }
  .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(260px, 1fr)); gap: 1rem; }
  article { border: 1px solid #8884; border-radius: 10px; padding: 1rem 1.25rem; }
  article.team { margin-top: 1.5rem; border-width: 2px; }
  h2 { margin: 0 0 .5rem; font-size: 1.1rem; }
  dl { display: grid; grid-template-columns: auto 1fr; gap: .2rem .75rem; margin: .5rem 0; }
  dt { opacity: .7; }
  dd { margin: 0; font-variant-numeric: tabular-nums; }
  ul { margin: .25rem 0 0; padding-left: 1.1rem; font-size: .9rem; }
  small { opacity: .6; }
</style>
</head>
<body>
<header>
  <h1>devpulse</h1>
  <form><label>Day <input type="date" name="date" value="{{.Date}}" onchange="this.form.submit()"></label> <noscript><button>Show</button></noscript></form>
</header>
{{if .Reports}}
<section class="grid">{{range .Reports}}{{template "card" .}}{{end}}</section>
{{with .Team}}<article class="team">{{template "body" .}}</article>{{end}}
{{else}}
<p>No reports for {{.Date}} yet.</p>
{{end}}
</body>
</html>
{{define "card"}}<article>{{template "body" .}}</article>{{end}}
{{define "body"}}
  <h2>{{.Name}}</h2>
  {{range .Agents}}
  <dl>
    <dt>Agent</dt><dd><strong>{{.Name}}</strong></dd>
    {{if .Note}}<dt>Status</dt><dd>{{.Note}}</dd>{{else}}
    <dt>Sessions</dt><dd>{{.Sessions}}</dd>
    <dt>Prompts</dt><dd>{{.Prompts}}</dd>
    <dt>Tokens</dt><dd>{{tokens .Tokens}}</dd>{{end}}
  </dl>
  {{else}}
  <dl><dt>Agents</dt><dd>no activity</dd></dl>
  {{end}}
  <dl>
    <dt>Commits</dt><dd>{{.Commits}}</dd>
    <dt>Pushes</dt><dd>{{.Pushes}}</dd>
    <dt>PRs</dt><dd>{{prs .PRs}}</dd>
  </dl>
  {{if .Repos}}<ul>{{range .Repos}}<li>{{.Name}}: {{.Commits}} commits, {{.Pushes}} pushes</li>{{end}}</ul>{{end}}
  {{if not .SentAt.IsZero}}<small>sent {{.SentAt.Format "15:04"}}</small>{{end}}
{{end}}
`
