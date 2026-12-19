package main

import (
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
