package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallNeedsTheManagersToken(t *testing.T) {
	team := startTeamServer(t, Config{Tokens: map[string]string{"Dev": "secret"}})
	dev := Config{Name: "Dev", Token: "secret", Server: team.URL}
	removed := Config{Name: "Dev", Token: "old-secret", Server: team.URL}
	offline := Config{Name: "Dev", Token: "secret", Server: "http://127.0.0.1:1"}
	token := uninstallToken("secret")

	for name, test := range map[string]struct {
		config  Config
		answers string
		allowed bool
	}{
		"right token":                   {dev, token + "\n", true},
		"right token, small letters":    {dev, strings.ToLower(token) + "\n", true},
		"right token at the second try": {dev, "nope\n" + token + "\n", true},
		"right token while offline":     {offline, token + "\n", true},
		"wrong tokens":                  {dev, "a\nb\nc\n" + token + "\n", false},
		"another dev's token":           {dev, strings.Repeat(uninstallToken("other")+"\n", 3), false},
		"no token, still on the team":   {dev, "\n", false},
		"no token, offline":             {offline, "\n", false},
		"no token, already removed":     {removed, "\n", true},
	} {
		input = bufio.NewReader(strings.NewReader(test.answers))
		if err := checkUninstallToken(test.config); (err == nil) != test.allowed {
			t.Errorf("%s: err = %v, want allowed = %v", name, err, test.allowed)
		}
	}
}

func TestUninstallDeletesOnlyItsOwnFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shared := filepath.Join(home, "Documents")
	configPath := filepath.Join(home, "devpulse.json")
	ours := []string{configPath, filepath.Join(shared, "2026-12-01", "Dev.json"), filepath.Join(defaultDataDir("my-reports"), "2026-12-01.json")}
	theirs := []string{filepath.Join(shared, "thesis.json"), filepath.Join(shared, "2026-12-02", "photo.jpg"), filepath.Join(shared, "notes", "a.json")}
	for _, path := range append(ours, theirs...) {
		if err := writeJSON(path, "x"); err != nil {
			t.Fatal(err)
		}
	}

	if err := deleteSettingsAndReports(Config{DataDir: "~/Documents"}, configPath); err != nil {
		t.Fatal(err)
	}
	for _, path := range append(ours, filepath.Join(shared, "2026-12-01"), defaultDataDir("")) {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
	for _, path := range theirs {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was deleted", path)
		}
	}
}

func TestUninstallChecksTheInstalledSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	dev := Config{Server: "http://127.0.0.1:1", Token: "secret"}
	if err := checkInstalledSettings(Config{}, "/any/devpulse.json"); err != nil {
		t.Errorf("without a dev job: %v", err)
	}

	job, err := jobFile("devpulse-dev")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, job, "ExecStart=devpulse dev -config "+quotedInJob("/home/dev/devpulse.json"))
	if err := checkInstalledSettings(dev, "/home/dev/devpulse.json"); err != nil {
		t.Errorf("with the installed settings: %v", err)
	}
	if checkInstalledSettings(Config{}, "/home/dev/devpulse.json") == nil {
		t.Error("missing settings skipped the uninstall token")
	}
	if checkInstalledSettings(dev, "/tmp/other.json") == nil {
		t.Error("another settings file skipped the uninstall token")
	}
}
