//go:build systemtest

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestUpdateOnThisSystem installs real background jobs for the current user, so it only runs on throwaway CI computers.
func TestUpdateOnThisSystem(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("this test changes the user's background jobs; run it in CI")
	}
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
	}
	asset := "devpulse-" + runtime.GOOS + "-" + runtime.GOARCH + extension
	folder := t.TempDir()
	program, newProgram := filepath.Join(folder, "devpulse"+extension), filepath.Join(folder, asset)

	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, err := os.ReadFile(newProgram)
		switch {
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/checksums.txt"):
			fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(content), asset)
		case strings.HasSuffix(r.URL.Path, asset):
			w.Write(content)
		default:
			fmt.Fprint(w, `[{"tag_name":"v0.0.2"}]`)
		}
	}))
	defer github.Close()

	build := func(output, version string) {
		flags := fmt.Sprintf("-X main.version=%s -X main.releaseListURL=%s/list -X main.releasesURL=%s -X main.selfUpdateSystems=%s", version, github.URL, github.URL, runtime.GOOS)
		if out, err := exec.Command("go", "build", "-ldflags", flags, "-o", output, ".").CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", version, err, out)
		}
	}
	build(newProgram, "v0.0.2")
	build(program, "v0.0.1")

	const team, dev = "http://127.0.0.1:8301", "http://127.0.0.1:8302"
	configPath := filepath.Join(folder, "devpulse.json")
	config := Config{Listen: "127.0.0.1:8301", DevListen: "127.0.0.1:8302", DataDir: filepath.Join(folder, "reports"), Tokens: map[string]string{"Me": "token"}}
	if err := saveConfig(configPath, config); err != nil {
		t.Fatal(err)
	}
	// Windows can't delete the test's folder while a program in it still runs.
	t.Cleanup(func() {
		for _, command := range []string{"tray", "dev", "serve"} {
			if err := removeBackgroundJob("devpulse-"+command, command); err != nil {
				t.Logf("stop %s: %v", command, err)
			}
		}
		time.Sleep(2 * time.Second)
	})
	setup := func(answers string, args ...string) {
		command := exec.Command(program, append([]string{"setup", "-config", configPath}, args...)...)
		command.Stdin = strings.NewReader(answers)
		// The browser that setup opens on Windows and macOS would otherwise keep the output pipe open.
		command.WaitDelay = 5 * time.Second
		out, err := command.CombinedOutput()
		t.Logf("%s", out)
		if err != nil && command.ProcessState.ExitCode() != 0 {
			t.Fatalf("setup: %v", err)
		}
	}
	setup("boss\nboss-password\n")
	setup("", "-name", "Me", "-token", "token", "-server", team)

	jar, _ := cookiejar.New(nil)
	client := http.Client{Jar: jar, Timeout: 2 * time.Minute}
	logIn := func() {
		if response, err := client.PostForm(team+"/login", url.Values{"name": {"boss"}, "password": {"boss-password"}}); err == nil {
			response.Body.Close()
		}
	}
	page := func(address string) string {
		response, err := client.Get(address)
		if err != nil {
			return err.Error()
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return string(body)
	}
	waitFor := func(address, text string) {
		t.Helper()
		last := ""
		for range 60 {
			if last = page(address); strings.Contains(last, text) {
				return
			}
			if strings.HasPrefix(address, team) {
				logIn()
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("%s never showed %q; it last showed:\n%s", address, text, last)
	}

	waitFor(dev+"/", "v0.0.2 is available")
	waitFor(team+"/help", "You have v0.0.1")
	response, err := client.Post(dev+"/update", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(answer), "devpulse is restarting") {
		t.Fatalf("the update failed: %s", answer)
	}
	waitFor(dev+"/help", "You have v0.0.2")
	waitFor(team+"/help", "You have v0.0.2")
}
