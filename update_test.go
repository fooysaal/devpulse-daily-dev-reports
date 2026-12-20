package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"
)

func TestVersionOrder(t *testing.T) {
	ascending := []string{"v0.1.0-rc5", "v0.1.0-rc9", "v0.1.0-rc10", "v0.1.0", "v0.1.1-rc1", "v0.1.1", "v0.2.0", "v0.10.0", "v1.0.0"}
	for i, older := range ascending {
		for j, newer := range ascending {
			if got := isNewer(newer, older); got != (j > i) {
				t.Errorf("isNewer(%s, %s) = %v", newer, older, got)
			}
		}
	}
	for _, invalid := range []string{"", "dev", "v1", "v1.2.3-beta", "v1.2.3/../../evil", "v1.2.3-rc4 ", "v9999999.0.0"} {
		if isNewer(invalid, "v0.1.0") {
			t.Errorf("accepted %q as a newer version", invalid)
		}
	}
}

func useReleases(t *testing.T, installed, list string) {
	t.Helper()
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if list == "" {
			http.Error(w, "rate limit", http.StatusForbidden)
			return
		}
		w.Write([]byte(list))
	}))
	originalVersion, originalURL := version, releaseListURL
	version, releaseListURL = installed, github.URL
	t.Cleanup(func() {
		github.Close()
		version, releaseListURL = originalVersion, originalURL
	})
}

func TestFindUpdate(t *testing.T) {
	list := `[{"tag_name":"v0.1.0-rc7"},{"tag_name":"v0.1.0-rc10"},{"tag_name":"v0.1.0-rc99","draft":true},{"tag_name":"nightly"},{"tag_name":"v0.1.0-rc5"}]`
	withStable := `[{"tag_name":"v0.2.0-rc1"},{"tag_name":"v0.1.0"},{"tag_name":"v0.1.0-rc10"}]`
	for _, test := range []struct{ installed, list, want string }{
		{"v0.1.0-rc6", list, "v0.1.0-rc10"},
		{"v0.1.0-rc10", list, ""},
		{"v0.1.0-rc11", list, ""},
		{"v0.1.0-rc10", withStable, "v0.2.0-rc1"},
		{"v0.1.0", withStable, ""},
		{"v0.0.9", withStable, "v0.1.0"},
	} {
		useReleases(t, test.installed, test.list)
		if got, err := findUpdate(); err != nil || got != test.want {
			t.Errorf("%s is offered %q, %v; want %q", test.installed, got, err, test.want)
		}
	}
	for _, broken := range []string{"", "<html>", `{"message":"Not Found"}`} {
		useReleases(t, "v0.1.0-rc6", broken)
		if got, err := findUpdate(); err == nil || got != "" {
			t.Errorf("answer %q gave %q without an error", broken, got)
		}
	}
}

func TestUpdateNeedsTheRightPerson(t *testing.T) {
	updates.set("v9.9.9")
	defer updates.set("")
	configPath := filepath.Join(t.TempDir(), "devpulse.json")
	if err := saveConfig(configPath, Config{}); err != nil {
		t.Fatal(err)
	}

	answer := httptest.NewRecorder()
	newTeamDashboard(configPath, t.TempDir()).handler().ServeHTTP(answer, httptest.NewRequest(http.MethodPost, "/update", nil))
	if answer.Header().Get("Location") != "/login" {
		t.Errorf("updating is open without logging in: %d", answer.Code)
	}

	fromWebsite := httptest.NewRequest(http.MethodPost, "http://localhost:7778/update", nil)
	fromWebsite.Header.Set("Sec-Fetch-Site", "cross-site")
	fromWebsite.Header.Set("Origin", "https://evil.example")
	answer = httptest.NewRecorder()
	(&devDashboard{configPath: configPath, dataDir: t.TempDir()}).handler().ServeHTTP(answer, fromWebsite)
	if answer.Code != http.StatusForbidden {
		t.Errorf("another website could start an update: %d", answer.Code)
	}
}

func TestInstalledVersionIsNotOfferedAgain(t *testing.T) {
	defer updates.set("")
	defer updates.setInstalled("")
	updates.set("v0.1.0-rc7")
	updates.setInstalled("v0.1.0-rc7")
	if notice := newUpdateNotice(); !notice.NeedsRestart || notice.Version != "v0.1.0-rc7" {
		t.Errorf("after installing: %+v", notice)
	}
	updates.set("v0.1.0-rc8")
	if notice := newUpdateNotice(); notice.NeedsRestart || notice.Version != "v0.1.0-rc8" {
		t.Errorf("when something newer comes out: %+v", notice)
	}
}

func TestInstallCommandNamesTheOfferedVersion(t *testing.T) {
	want := "curl -fsSL " + installScriptURL + " | DEVPULSE_VERSION=v0.2.0-rc2 sh"
	if runtime.GOOS == "windows" {
		want = "$env:DEVPULSE_VERSION='v0.2.0-rc2'; irm " + installPowerShellURL + " | iex"
	}
	if got := installVersion("v0.2.0-rc2").Command; got != want {
		t.Errorf("got %s", got)
	}
}
