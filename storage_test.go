package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestReclaimSpace(t *testing.T) {
	server := startTeamServer(t, Config{DashboardUser: "boss", DashboardPassword: "boss-password"})
	stored := func(path string) string { return filepath.Join(server.dataDir, path) }
	for _, path := range []string{"2026-01-01/Dev.json", "2026-01-02/Dev.json", "2026-01-02/Other.json", "2026-01-03/Dev.json"} {
		if err := writeJSON(stored(path), Report{Name: "Dev"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"2026-01-02/keep.txt", "notes/2026-01-02.json"} {
		writeFile(t, stored(path), "not a report")
	}
	expectFiles := func(step string, want map[string]bool) {
		t.Helper()
		for path, wanted := range want {
			if _, err := os.Stat(stored(path)); (err == nil) != wanted {
				t.Errorf("%s: %s exists = %v, want %v", step, path, err == nil, wanted)
			}
		}
	}
	everything := map[string]bool{"2026-01-01/Dev.json": true, "2026-01-02/Dev.json": true, "2026-01-02/Other.json": true, "2026-01-03/Dev.json": true}
	range12 := url.Values{"from": {"2026-01-01"}, "to": {"2026-01-02"}}

	server.post(server.browser(), "/settings/reclaim", range12)
	expectFiles("without a login", everything)

	boss := server.browser()
	server.post(boss, "/login", url.Values{"name": {"boss"}, "password": {"boss-password"}})
	_, body := server.get(boss, "/settings")
	expectText(t, body, "4 reports on this dashboard")
	_, body = server.get(boss, "/settings?"+range12.Encode())
	expectText(t, body, "About 13 KB can be freed:</strong> 3 reports")
	expectFiles("after looking", everything)

	for _, wrong := range []url.Values{{}, {"from": {"2026-01-02"}, "to": {"2026-01-01"}}, {"from": {"../.."}, "to": {"2026-01-02"}}} {
		if status, _ := server.post(boss, "/settings/reclaim", wrong); status != http.StatusBadRequest {
			t.Errorf("range %v: status %d", wrong, status)
		}
	}
	expectFiles("after wrong ranges", everything)

	_, body = server.post(boss, "/settings/reclaim", range12)
	expectText(t, body, "The reports were deleted.")
	expectFiles("after deleting", map[string]bool{
		"2026-01-01": false, "2026-01-02/Dev.json": false, "2026-01-02/Other.json": false,
		"2026-01-02/keep.txt": true, "notes/2026-01-02.json": true, "2026-01-03/Dev.json": true,
	})
}
