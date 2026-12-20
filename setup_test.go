package main

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestNormalizeServer(t *testing.T) {
	cases := map[string]string{
		"192.168.68.132":               "http://192.168.68.132:7777",
		"http://192.168.68.132":        "http://192.168.68.132:7777",
		" http://192.168.68.132/ ":     "http://192.168.68.132:7777",
		"192.168.68.132:7777":          "http://192.168.68.132:7777",
		"http://192.168.68.132:8080":   "http://192.168.68.132:8080",
		"https://devpulse.example.com": "https://devpulse.example.com",
		"":                             "",
	}
	for input, want := range cases {
		if got := normalizeServer(input); got != want {
			t.Errorf("normalizeServer(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWindowsQuoting(t *testing.T) {
	if got := powershellQuote("O’Brien's"); got != "'O’’Brien''s'" {
		t.Errorf("powershellQuote = %s", got)
	}
	want := `CreateObject("WScript.Shell").Run """C:\Dev Pulse\devpulse.exe"" dev -config ""C:\c.json""", 0, False` + "\r\n"
	if got := startupScript(`C:\Dev Pulse\devpulse.exe`, "dev", `C:\c.json`); got != want {
		t.Errorf("startupScript = %s", got)
	}
}

func TestConfigChangesAreNotLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devpulse.json")
	var changes sync.WaitGroup
	for i := range 20 {
		changes.Add(1)
		go func() {
			defer changes.Done()
			err := updateConfig(path, func(config *Config) error {
				if config.Tokens == nil {
					config.Tokens = map[string]string{}
				}
				config.Tokens[strconv.Itoa(i)] = "token"
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	changes.Wait()
	if config, _ := loadConfig(path); len(config.Tokens) != 20 {
		t.Errorf("%d of 20 changes were kept", len(config.Tokens))
	}
}

func TestSetupRecognisesOnlyItsOwnDashboard(t *testing.T) {
	other := httptest.NewServer((&devDashboard{configPath: "/home/other/devpulse.json"}).handler())
	defer other.Close()
	if err := checkServer(other.URL, "/home/me/devpulse.json"); err == nil {
		t.Error("accepted another user's dashboard")
	}
	address := strings.TrimPrefix(other.URL, "http://")
	if got := chooseDevAddress(address, "/home/other/devpulse.json"); got != address {
		t.Errorf("moved away from its own dashboard to %s", got)
	}
	if got := chooseDevAddress(address, "/home/me/devpulse.json"); got == address {
		t.Error("chose a port another user is using")
	}
}

func TestListenAddressWithoutColonIsRepaired(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"7000":              ":7000",
		" :7777 ":           ":7777",
		"192.168.1.5":       "192.168.1.5:7777",
		"127.0.0.1:":        "127.0.0.1:7777",
		"127.0.0.1:8080":    "127.0.0.1:8080",
		"[::1]":             "[::1]:7777",
		"[fe80::1%en0]:700": "[fe80::1%en0]:700",
	}
	path := filepath.Join(t.TempDir(), "devpulse.json")
	for saved, want := range cases {
		if err := saveConfig(path, Config{Listen: saved}); err != nil {
			t.Fatal(err)
		}
		if config, _ := loadConfig(path); config.Listen != want {
			t.Errorf("listen %q was read as %q, want %q", saved, config.Listen, want)
		}
	}
}

func answerQuestions(t *testing.T, answers string) {
	t.Helper()
	original := input
	input = bufio.NewReader(strings.NewReader(answers))
	t.Cleanup(func() { input = original })
}

// useEmptyHome keeps setup away from the settings and background jobs of the computer that runs the tests.
func useEmptyHome(t *testing.T) (configPath string) {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "USERPROFILE"} {
		t.Setenv(name, home)
	}
	t.Setenv("PATH", "")
	return filepath.Join(home, "devpulse.json")
}

func busyAddress(t *testing.T) string {
	t.Helper()
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	return other.Listener.Addr().String()
}

func TestManagerIsAskedForAnotherPort(t *testing.T) {
	configPath := useEmptyHome(t)
	busy := busyAddress(t)
	_, busyPort, _ := net.SplitHostPort(busy)

	answerQuestions(t, "abc\n"+busyPort+"\n\n")
	address, err := chooseTeamAddress(Config{Listen: busy}, configPath)
	if err != nil || address == busy || portProblem(address) != nil {
		t.Errorf("chose %q, %v", address, err)
	}

	answerQuestions(t, "0\n70000\nabc\n")
	if address, err := chooseTeamAddress(Config{Listen: busy}, configPath); err == nil {
		t.Errorf("accepted %q although no usable port was typed", address)
	}
}

func TestManagerKeepsTheirOwnRunningDashboard(t *testing.T) {
	configPath := useEmptyHome(t)
	running := httptest.NewServer(newTeamDashboard(configPath, t.TempDir()).handler())
	defer running.Close()
	listen := strings.TrimPrefix(running.URL, "http://")
	if address, err := chooseTeamAddress(Config{Listen: listen}, configPath); err != nil || address != listen {
		t.Errorf("moved from %s to %q, %v", listen, address, err)
	}
}

func TestJoiningWithAnOldTeamDashboard(t *testing.T) {
	oldTeam := Config{Token: "new", Server: "http://manager:7777", Tokens: map[string]string{"Ann": "old"}, Managers: map[string]string{"lead": "hash"}}
	for answer, wantKept := range map[string]bool{"": true, "\n": true, "y\n": true, "n\n": false} {
		configPath := useEmptyHome(t)
		oldTeam.Listen = busyAddress(t)
		if err := saveConfig(configPath, oldTeam); err != nil {
			t.Fatal(err)
		}
		answerQuestions(t, answer)
		config := oldTeam
		if err := keepOrRemoveTeam(&config, configPath); err != nil {
			t.Errorf("answer %q: joining stopped: %v", answer, err)
		}
		saved, _ := loadConfig(configPath)
		if saved.hostsTeam() != wantKept || config.hostsTeam() != wantKept {
			t.Errorf("answer %q: dashboard kept = %v, want %v", answer, saved.hostsTeam(), wantKept)
		}
		if !saved.sendsReports() {
			t.Errorf("answer %q: the dev's own settings were lost", answer)
		}
	}
}

func TestOwnTeamIsNeverOfferedForRemoval(t *testing.T) {
	configPath := useEmptyHome(t)
	config := Config{Token: "mine", Tokens: map[string]string{"Me": "mine"}}
	if err := saveConfig(configPath, config); err != nil {
		t.Fatal(err)
	}
	answerQuestions(t, "n\n")
	if err := keepOrRemoveTeam(&config, configPath); err != nil || !config.hostsTeam() {
		t.Errorf("a manager who reports to their own team lost the dashboard: %v", err)
	}
}
