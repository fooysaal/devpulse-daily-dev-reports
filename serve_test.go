package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type teamServer struct {
	*httptest.Server
	t          *testing.T
	configPath string
	dataDir    string
}

func startTeamServer(t *testing.T, config Config) teamServer {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "devpulse.json")
	if err := saveConfig(configPath, config); err != nil {
		t.Fatal(err)
	}
	if err := updateConfig(configPath, hashOldLogin); err != nil {
		t.Fatal(err)
	}
	dashboard := newTeamDashboard(configPath, filepath.Join(dir, "reports"))
	server := httptest.NewServer(dashboard.handler())
	t.Cleanup(server.Close)
	return teamServer{server, t, configPath, dashboard.dataDir}
}

func (s teamServer) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func (s teamServer) post(client *http.Client, path string, form url.Values) (int, string) {
	s.t.Helper()
	response, err := client.PostForm(s.URL+path, form)
	if err != nil {
		s.t.Fatal(err)
	}
	return readResponse(s.t, response)
}

func (s teamServer) get(client *http.Client, path string) (int, string) {
	s.t.Helper()
	response, err := client.Get(s.URL + path)
	if err != nil {
		s.t.Fatal(err)
	}
	return readResponse(s.t, response)
}

func readResponse(t *testing.T, response *http.Response) (int, string) {
	t.Helper()
	defer response.Body.Close()
	var body strings.Builder
	if err := response.Write(&body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body.String()
}

func (s teamServer) config() Config {
	s.t.Helper()
	config, err := loadConfig(s.configPath)
	if err != nil {
		s.t.Fatal(err)
	}
	return config
}

func expectText(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Errorf("page is missing %q:\n%s", want, body[max(0, len(body)-1500):])
	}
}

func TestTeamDashboard(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "test", DashboardPassword: "test1234"})
	if config := server.config(); config.DashboardPassword != "" || strings.Contains(config.Managers["test"], "test1234") {
		t.Fatalf("old login was not hashed: %+v", config)
	}

	browser := server.browser()
	_, body := server.get(browser, "/team")
	expectText(t, body, "Log in")
	status, body := server.post(browser, "/login", url.Values{"name": {"test"}, "password": {"wrong"}})
	if status != http.StatusUnauthorized {
		t.Errorf("wrong password answered %d", status)
	}
	expectText(t, body, "match")
	_, body = server.post(browser, "/login", url.Values{"name": {"test"}, "password": {"test1234"}})
	expectText(t, body, "Add your first dev")

	_, body = server.post(browser, "/team/devs", url.Values{"name": {"Dev One"}})
	token := server.config().Tokens["Dev One"]
	expectText(t, body, token)
	status, body = server.post(browser, "/team/devs", url.Values{"name": {"dev_one"}})
	if status != http.StatusBadRequest {
		t.Errorf("duplicate dev answered %d", status)
	}
	expectText(t, body, "already added")
	_, body = server.get(browser, "/")
	expectText(t, body, "No report yet")

	dev := Config{Server: server.URL, Token: token}
	report := Report{Name: "Someone Else", Date: time.Now().Format(time.DateOnly), Note: "<b>shipped</b>", Commits: 3}
	if err := send(dev, report); err != nil {
		t.Fatal(err)
	}
	_, body = server.get(browser, "/")
	expectText(t, body, "&lt;b&gt;shipped&lt;/b&gt;")
	expectText(t, body, "1 of 1 reported")

	server.post(browser, "/team/devs/remove", url.Values{"name": {"Dev One"}})
	if err := send(dev, report); err != errAccessRemoved {
		t.Errorf("removed dev's send = %v", err)
	}

	server.post(browser, "/team/managers", url.Values{"name": {"second"}, "password": {"short"}})
	if len(server.config().Managers) != 1 {
		t.Error("accepted a short password")
	}
	server.post(browser, "/team/managers", url.Values{"name": {"second"}, "password": {"long enough"}})
	second := server.browser()
	_, body = server.post(second, "/login", url.Values{"name": {"second"}, "password": {"long enough"}})
	expectText(t, body, "Log out second")
	server.post(browser, "/team/managers/remove", url.Values{"name": {"test"}})
	if len(server.config().Managers) != 2 {
		t.Error("a manager removed themselves")
	}
	server.post(browser, "/team/managers/remove", url.Values{"name": {"second"}})
	_, body = server.get(second, "/")
	expectText(t, body, "Login name")
}

func TestTeamDashboardBlocksOtherSites(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "test", DashboardPassword: "test1234"})
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/team/devs", strings.NewReader("name=Eve"))
	request.Header.Set("Origin", "http://evil.example")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site post answered %d", response.StatusCode)
	}
}

func TestReportFileNamesKeepNonLatinNames(t *testing.T) {
	if reportFileName("রহিম") == reportFileName("করিম") {
		t.Error("different names share a report file")
	}
	if got := reportFileName("../Dev 1"); got != "___Dev_1.json" {
		t.Errorf("reportFileName = %q", got)
	}
}

func TestRemovedManagerSessionsStayClosed(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "boss-password"})
	boss, sam := server.browser(), server.browser()
	server.post(boss, "/login", url.Values{"name": {"boss"}, "password": {"boss-password"}})
	server.post(boss, "/team/managers", url.Values{"name": {"sam"}, "password": {"first-password"}})
	_, body := server.post(sam, "/login", url.Values{"name": {"sam"}, "password": {"first-password"}})
	expectText(t, body, "Log out sam")

	server.post(boss, "/team/managers/remove", url.Values{"name": {"sam"}})
	server.post(boss, "/team/managers", url.Values{"name": {"sam"}, "password": {"second-password"}})
	_, body = server.get(sam, "/")
	expectText(t, body, "Login name")
}

func TestLoginTriesAreLimited(t *testing.T) {
	dashboard := newTeamDashboard("", "")
	for range maxFailedLogins {
		if !dashboard.mayTryLogin("10.0.0.5") {
			t.Fatal("blocked too early")
		}
	}
	if dashboard.mayTryLogin("10.0.0.5") {
		t.Error("guessing was not limited")
	}
	if !dashboard.mayTryLogin("10.0.0.6") {
		t.Error("blocked a different computer")
	}
	if passwordMatches(unknownManagerHash, "") || len(strings.Split(unknownManagerHash, "$")[2]) != 64 {
		t.Error("the stand-in hash is not a real, unmatched hash")
	}
}

func TestReportsFromTwoComputersAreMerged(t *testing.T) {
	server := startTeamServer(t, Config{Tokens: map[string]string{"José": "secret"}})
	date := time.Now().Format(time.DateOnly)
	prs := 4
	oldPath := filepath.Join(server.dataDir, date, "Jos_.json")
	if err := writeJSON(oldPath, Report{Name: "José", Date: date, Commits: 50}); err != nil {
		t.Fatal(err)
	}
	laptopPath := filepath.Join(server.dataDir, date, "José@laptop.json")
	if err := writeJSON(laptopPath, Report{Name: "José", Machine: "laptop", Date: date, GitHub: "jose", PRs: &prs}); err != nil {
		t.Fatal(err)
	}

	dev := Config{Server: server.URL, Token: "secret"}
	agents := []AgentStats{{Name: "Codex", Sessions: 1, Prompts: 5}}
	for _, report := range []Report{
		{Machine: "laptop", Date: date, GitHub: "jose", Agents: agents, Note: "Blocked on staging", Commits: 2, Pushes: 1, Repos: []RepoStats{{"app", 2, 1}}},
		{Machine: "desktop", Date: date, GitHub: "jose", Agents: agents, Commits: 4, Pushes: 1, Repos: []RepoStats{{"app", 3, 1}, {"api", 1, 0}}},
	} {
		if err := send(dev, report); err != nil {
			t.Fatal(err)
		}
	}

	reports := loadReports(server.dataDir, date)
	if len(reports) != 1 {
		t.Fatalf("got %d cards, want 1", len(reports))
	}
	got := reports[0]
	if got.TotalPrompts() != 10 || got.Commits != 4 || got.Pushes != 2 || got.Note != "Blocked on staging" {
		t.Errorf("merged report = %+v", got)
	}
	if got.PRs == nil || *got.PRs != 4 {
		t.Error("a failed PR lookup erased the earlier count")
	}
}

func TestServerAddressKeepsPort80(t *testing.T) {
	for host, want := range map[string]string{
		"192.168.1.5":      "http://192.168.1.5:80",
		"192.168.1.5:7777": "http://192.168.1.5:7777",
	} {
		request := httptest.NewRequest(http.MethodGet, "/team", nil)
		request.Host = host
		if got := serverAddress(request); got != want || normalizeServer(got) != want {
			t.Errorf("serverAddress for %s = %s, then %s", host, got, normalizeServer(got))
		}
	}
}

func TestManagerSettings(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "old-password"})
	here, elsewhere := server.browser(), server.browser()
	for _, browser := range []*http.Client{here, elsewhere} {
		server.post(browser, "/login", url.Values{"name": {"boss"}, "password": {"old-password"}})
	}

	_, body := server.post(here, "/settings/team", url.Values{"name": {"Web <Team>"}})
	expectText(t, body, "The team name was saved.")
	expectText(t, body, "<strong>Web &lt;Team&gt;</strong>")

	_, body = server.post(here, "/settings/password", url.Values{"current": {"wrong"}, "password": {"new-password"}})
	expectText(t, body, "current password isn")
	_, body = server.post(here, "/settings/password", url.Values{"current": {"old-password"}, "password": {"short"}})
	expectText(t, body, "at least 8")
	_, body = server.post(here, "/settings/password", url.Values{"current": {"old-password"}, "password": {"new-password"}})
	expectText(t, body, "Your password was changed.")
	_, body = server.get(elsewhere, "/")
	expectText(t, body, "Your login has ended")
	expectText(t, body, "Login name")
	_, body = server.post(elsewhere, "/login", url.Values{"name": {"boss"}, "password": {"new-password"}})
	expectText(t, body, "Log out boss")

	_, body = server.get(here, "/help")
	expectText(t, body, "devpulse serve")
	_, body = server.get(server.browser(), "/settings")
	expectText(t, body, "Login name")
}

type endlessZeros struct{ read int }

func (z *endlessZeros) Read(p []byte) (int, error) {
	if z.read > 10<<20 {
		return 0, io.EOF
	}
	clear(p)
	z.read += len(p)
	return len(p), nil
}

func TestLargeUploadsAreCutOff(t *testing.T) {
	team := newTeamDashboard(startTeamServer(t, Config{}).configPath, t.TempDir())
	dev := &devDashboard{configPath: filepath.Join(t.TempDir(), "devpulse.json"), dataDir: t.TempDir()}
	for path, handler := range map[string]http.Handler{"/login": team.handler(), "/settings": dev.handler()} {
		upload := &endlessZeros{}
		body := io.MultiReader(strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"f\"; filename=\"f\"\r\n\r\n"), upload)
		request := httptest.NewRequest(http.MethodPost, "http://localhost"+path, body)
		request.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		handler.ServeHTTP(httptest.NewRecorder(), request)
		if upload.read > 2*maxRequestBytes {
			t.Errorf("%s read %d bytes of an upload, want at most %d", path, upload.read, maxRequestBytes)
		}
	}
}

func TestIncompleteFormsChangeNothing(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "boss-password", GitHubToken: "keep-me"})
	browser := server.browser()
	server.post(browser, "/login", url.Values{"name": {"boss"}, "password": {"boss-password"}})

	status, _ := server.post(browser, "/settings/github", url.Values{"token": {strings.Repeat("x", maxRequestBytes)}})
	if status != http.StatusRequestEntityTooLarge || server.config().GitHubToken != "keep-me" {
		t.Errorf("too large form: status %d, token %q", status, server.config().GitHubToken)
	}

	request := httptest.NewRequest(http.MethodPost, "/settings/github", io.MultiReader(strings.NewReader("token=ab"), errorReader{}))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	protect(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a cut-off form reached the handler") })).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("cut-off form: status %d", recorder.Code)
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestPasswordChangeIsLimited(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "boss-password"})
	browser := server.browser()
	server.post(browser, "/login", url.Values{"name": {"boss"}, "password": {"boss-password"}})
	var tries sync.WaitGroup
	for range maxFailedLogins {
		tries.Go(func() {
			server.post(browser, "/settings/password", url.Values{"current": {"wrong"}, "password": {"new-password"}})
		})
	}
	tries.Wait()
	_, body := server.post(browser, "/settings/password", url.Values{"current": {"boss-password"}, "password": {"new-password"}})
	expectText(t, body, "Too many wrong passwords")
}

func TestPasswordChangeCannotRestoreARemovedManager(t *testing.T) {
	var config Config
	if err := setManagerPassword(&config, "removed", "old-password"); err != nil {
		t.Fatal(err)
	}
	server := startTeamServer(t, Config{Managers: map[string]string{"boss": config.Managers["removed"]}})
	form := url.Values{"current": {"old-password"}, "password": {"new-password"}}
	request := httptest.NewRequest(http.MethodPost, "/settings/password", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()

	newTeamDashboard(server.configPath, server.dataDir).changePassword(recorder, request, config, "removed")
	expectText(t, recorder.Body.String(), "changed or removed")
	if _, found := server.config().Managers["removed"]; found {
		t.Error("the removed manager is back")
	}
}

func TestManagerSeesWhatHappened(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "long-password"})
	browser := server.browser()
	server.post(browser, "/login", url.Values{"name": {"boss"}, "password": {"long-password"}})
	dev, manager := url.Values{"name": {"Ann"}}, url.Values{"name": {"lead"}, "password": {"long-password"}}
	for _, step := range []struct {
		path string
		form url.Values
		want string
	}{
		{"/team/devs", dev, "Ann was added. Send them the setup command below."},
		{"/team/devs", url.Values{"name": {"ann"}}, `name="name" value="ann"`},
		{"/team/devs/remove", dev, "The dev was removed"},
		{"/team/managers", url.Values{"name": {"lead"}, "password": {"short"}}, `name="name" value="lead"`},
		{"/team/managers", manager, "The manager was added."},
		{"/team/managers/remove", manager, "The manager was removed"},
		{"/settings/team", url.Values{"name": {strings.Repeat("x", 41)}}, strings.Repeat("x", 41)},
	} {
		_, body := server.post(browser, step.path, step.form)
		expectText(t, body, step.want)
	}

	_, body := server.get(browser, "/team?added=Nobody&done=invented")
	if strings.Contains(body, "Nobody") || strings.Contains(body, `class="done"`) {
		t.Error("a link can show a made-up success message")
	}
	_, body = server.get(browser, "/settings?from=2026-02-02&to=2026-01-01")
	expectText(t, body[strings.Index(body, "Reclaim space"):], "The first day is after the last day.")
	for _, path := range []string{"/nothing-here", "/team/devs", "/?date=nonsense"} {
		status, body := server.get(browser, path)
		if status != http.StatusNotFound && status != http.StatusBadRequest {
			t.Errorf("%s answered %d", path, status)
		}
		expectText(t, body, "Open the dashboard")
	}
}

func TestLoginPageExplainsAnEndedLogin(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "long-password"})
	address, _ := url.Parse(server.URL)
	browser := server.browser()
	_, body := server.get(browser, "/team")
	if strings.Contains(body, "Your login has ended") {
		t.Error("told someone who was never logged in that their login ended")
	}
	_, body = server.post(browser, "/team/devs", url.Values{"name": {"Ann"}})
	expectText(t, body, "last change wasn't saved")
	browser.Jar.SetCookies(address, []*http.Cookie{{Name: sessionCookie, Value: "from-before-a-restart"}})
	_, body = server.get(browser, "/team")
	expectText(t, body, "Your login has ended, so please log in again.</p>")
	_, body = server.post(browser, "/team/devs", url.Values{"name": {"Ann"}})
	expectText(t, body, "last change wasn't saved")
}

func TestUnreadableSettingsStayPrivate(t *testing.T) {
	server := startTeamServer(t, Config{})
	if err := os.WriteFile(server.configPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, body := server.get(server.browser(), "/login")
	expectText(t, body, "can&#39;t read its settings file")
	if strings.Contains(body, server.configPath) {
		t.Error("the login page shows where the settings are stored")
	}
}

func TestGitHubTokenIsCheckedBeforeSaving(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer github.Close()
	original := githubAPI
	defer func() { githubAPI = original }()
	githubAPI = github.URL

	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "long-password"})
	browser := server.browser()
	server.post(browser, "/login", url.Values{"name": {"boss"}, "password": {"long-password"}})
	save := func(token, want, stored string) {
		t.Helper()
		_, body := server.post(browser, "/settings/github", url.Values{"token": {token}})
		expectText(t, body, want)
		if got := server.config().GitHubToken; got != stored {
			t.Errorf("after saving %q the stored token is %q, want %q", token, got, stored)
		}
	}
	save("bad", "it wasn&#39;t saved", "")
	save(" good ", "works and was saved", "good")
	save("bad", "it wasn&#39;t saved", "good")
	save("two\nlines", "it wasn&#39;t saved", "good")
	save("", "was removed", "")
	githubAPI = "http://127.0.0.1:1"
	save("unchecked", "couldn&#39;t be reached", "unchecked")
}
