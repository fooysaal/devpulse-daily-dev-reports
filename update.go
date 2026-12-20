package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	updateCheckInterval = 24 * time.Hour
	updateRetryInterval = time.Hour
	updateCheckTimeout  = 15 * time.Second
	downloadTimeout     = 10 * time.Minute
	maxReleaseListBytes = 5 << 20
	maxChecksumsBytes   = 64 << 10
	maxProgramBytes     = 200 << 20
	restartDelay        = time.Second
)

// These are variables so that tests can set them at build time.
var (
	releaseListURL = "https://api.github.com/repos/fooysaal/devpulse-daily-dev-reports/releases?per_page=30"
	releasesURL    = "https://github.com/fooysaal/devpulse-daily-dev-reports/releases"
	// Updating in place is only offered where it has been tried for real; the others show the install command.
	selfUpdateSystems = "linux"
)

var (
	versionPattern = regexp.MustCompile(`^v(\d{1,6})\.(\d{1,6})\.(\d{1,6})(?:-rc(\d{1,6}))?$`)
	updates        updateState
)

// parseVersion returns numbers that sort by age, or nil for local builds. A stable release sorts after its release candidates.
func parseVersion(text string) []int {
	parts := versionPattern.FindStringSubmatch(text)
	if parts == nil {
		return nil
	}
	var numbers []int
	for _, part := range parts[1:] {
		number := math.MaxInt
		if part != "" {
			fmt.Sscan(part, &number)
		}
		numbers = append(numbers, number)
	}
	return numbers
}

func isNewer(candidate, installed string) bool {
	a, b := parseVersion(candidate), parseVersion(installed)
	return a != nil && b != nil && slices.Compare(a, b) > 0
}

func isPrerelease(text string) bool {
	return strings.Contains(text, "-")
}

type updateState struct {
	lock      sync.Mutex
	available string
	// installed is a version whose file is in place while this process still runs the old one.
	installed string

	installing sync.Mutex
}

func (u *updateState) set(available string) {
	u.lock.Lock()
	defer u.lock.Unlock()
	u.available = available
}

func (u *updateState) get() string {
	u.lock.Lock()
	defer u.lock.Unlock()
	return u.available
}

func (u *updateState) setInstalled(installed string) {
	u.lock.Lock()
	defer u.lock.Unlock()
	u.installed = installed
}

// waitingForRestart returns the installed version until something newer is available.
func (u *updateState) waitingForRestart() string {
	u.lock.Lock()
	defer u.lock.Unlock()
	if isNewer(u.available, u.installed) {
		return ""
	}
	return u.installed
}

func (u *updateState) checkForever() {
	if parseVersion(version) == nil {
		return
	}
	var next time.Time
	for {
		// Round(0) drops the monotonic clock, which stops while a laptop sleeps.
		if now := time.Now().Round(0); !now.Before(next) {
			next = now.Add(updateCheckInterval)
			available, err := findUpdate()
			if err != nil {
				log.Printf("check for updates: %v", err)
				next = now.Add(updateRetryInterval)
			} else {
				u.set(available)
			}
		}
		time.Sleep(time.Minute)
	}
}

func findUpdate() (string, error) {
	client := http.Client{Timeout: updateCheckTimeout}
	list, err := fetch(&client, releaseListURL, maxReleaseListBytes)
	if err != nil {
		return "", err
	}
	var releases []struct {
		Tag   string `json:"tag_name"`
		Draft bool   `json:"draft"`
	}
	if err := json.Unmarshal(list, &releases); err != nil {
		return "", err
	}
	newest := ""
	for _, release := range releases {
		if release.Draft || (isPrerelease(release.Tag) && !isPrerelease(version)) {
			continue
		}
		if isNewer(release.Tag, firstNonEmpty(newest, version)) {
			newest = release.Tag
		}
	}
	return newest, nil
}

func fetch(client *http.Client, address string, limit int64) ([]byte, error) {
	var content bytes.Buffer
	err := download(client, address, limit, &content)
	return content.Bytes(), err
}

func download(client *http.Client, address string, limit int64, to io.Writer) error {
	response, err := client.Get(address)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", address, response.Status)
	}
	written, err := io.Copy(to, io.LimitReader(response.Body, limit+1))
	if err == nil && written > limit {
		err = fmt.Errorf("%s is larger than expected", address)
	}
	return err
}

func canSelfUpdate() bool {
	return slices.Contains(strings.Fields(selfUpdateSystems), runtime.GOOS)
}

// installUpdate replaces this program only after the new one was checked and has started once.
func installUpdate(newVersion string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
	}
	asset := fmt.Sprintf("devpulse-%s-%s%s", runtime.GOOS, runtime.GOARCH, extension)
	folder := releasesURL + "/download/" + newVersion + "/"

	client := http.Client{Timeout: downloadTimeout}
	checksums, err := fetch(&client, folder+"checksums.txt", maxChecksumsBytes)
	if err != nil {
		return err
	}
	expected := checksumFor(asset, checksums)
	if expected == "" {
		return fmt.Errorf("%s has no checksum for %s", newVersion, asset)
	}

	temp, err := os.CreateTemp(filepath.Dir(exe), "devpulse-update-*"+extension)
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	hash := sha256.New()
	err = download(&client, folder+asset, maxProgramBytes, io.MultiWriter(temp, hash))
	if err := errors.Join(err, temp.Chmod(0o755), temp.Sync(), temp.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return errors.New("the download is damaged: its checksum doesn't match")
	}
	if err := checkStarts(temp.Name(), newVersion); err != nil {
		return err
	}
	return replaceProgram(exe, temp.Name())
}

func checksumFor(asset string, checksums []byte) string {
	lines := bufio.NewScanner(bytes.NewReader(checksums))
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); len(fields) == 2 && fields[1] == asset {
			return fields[0]
		}
	}
	return ""
}

func checkStarts(program, newVersion string) error {
	out, err := run("", program, "version")
	// Another command starting at the same moment can briefly hold the new file open, for example git during a sync.
	for attempt := 0; attempt < 5 && errors.Is(err, syscall.ETXTBSY); attempt++ {
		time.Sleep(200 * time.Millisecond)
		out, err = run("", program, "version")
	}
	if err != nil {
		return fmt.Errorf("the new version doesn't start on this computer: %w", err)
	}
	if got := strings.TrimSpace(out); got != "devpulse "+newVersion {
		return fmt.Errorf("the download is %q instead of %s", got, newVersion)
	}
	return nil
}

func replaceProgram(exe, replacement string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(replacement, exe)
	}
	// Windows locks a running program but lets it be renamed. These copies can be deleted once nothing runs them.
	leftovers, _ := filepath.Glob(exe + ".*.old")
	for _, leftover := range leftovers {
		os.Remove(leftover)
	}
	old := exe + "." + time.Now().Format("20060102150405") + ".old"
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(replacement, exe); err != nil {
		return errors.Join(err, os.Rename(old, exe))
	}
	return nil
}

func hasBackgroundJob(command string) bool {
	path, err := jobFile("devpulse-" + command)
	if err == nil {
		_, err = os.Stat(path)
	}
	return err == nil
}

// runsAsBackgroundJob is false for a dashboard someone started in a terminal, even when its background job exists too.
func runsAsBackgroundJob(command string) bool {
	if !hasBackgroundJob(command) {
		return false
	}
	switch runtime.GOOS {
	case "linux":
		pid, err := run("", "systemctl", "--user", "show", "--property=MainPID", "--value", "devpulse-"+command+".service")
		return err == nil && strings.TrimSpace(pid) == strconv.Itoa(os.Getpid())
	case "darwin":
		launchdPID := 1
		return os.Getppid() == launchdPID
	}
	// On Windows the restart waits for this process to end, so it doesn't matter how it was started.
	return true
}

func restartOtherJobs(runningIn string) error {
	var problems []error
	for _, command := range []string{"serve", "dev", "tray"} {
		if command != runningIn && hasBackgroundJob(command) {
			problems = append(problems, restartBackgroundJob(command, false))
		}
	}
	return errors.Join(problems...)
}

func restartBackgroundJob(command string, isThisProcess bool) error {
	name := "devpulse-" + command
	switch runtime.GOOS {
	case "linux":
		action := "restart"
		if command == "tray" {
			// Don't bring back an icon that was closed with Quit.
			action = "try-restart"
		}
		return runCommand("systemctl", "--user", action, name+".service")
	case "darwin":
		return runCommand("launchctl", "kickstart", "-k", "gui/"+strconv.Itoa(os.Getuid())+"/local."+name)
	case "windows":
		path, err := jobFile(name)
		if err != nil {
			return err
		}
		if !isThisProcess {
			stopWindowsJob(name, command)
			return runCommand("wscript", path)
		}
		waitThenStart := fmt.Sprintf("Wait-Process -Id %d -ErrorAction SilentlyContinue; wscript %s", os.Getpid(), powershellQuote(path))
		if err := exec.Command("powershell", "-NoProfile", "-Command", waitThenStart).Start(); err != nil {
			return err
		}
		os.Exit(0)
	}
	return nil
}

type updateNotice struct {
	Version      string
	NotesURL     string
	NeedsRestart bool
	CanInstall   bool
	Install      setupCommand
}

func newUpdateNotice() updateNotice {
	if installed := updates.waitingForRestart(); installed != "" {
		return updateNotice{Version: installed, NotesURL: releasesURL + "/tag/" + installed, NeedsRestart: true}
	}
	available := updates.get()
	return updateNotice{Version: available, NotesURL: releasesURL + "/tag/" + available, CanInstall: canSelfUpdate(), Install: installVersion(available)}
}

// installVersion names the version, because the install scripts prefer an older stable release to a newer pre-release.
func installVersion(wanted string) setupCommand {
	if runtime.GOOS == "windows" {
		install := windowsInstall()
		install.Command = "$env:DEVPULSE_VERSION='" + wanted + "'; " + install.Command
		return install
	}
	install := unixInstall()
	install.Command = strings.Replace(install.Command, "| sh", "| DEVPULSE_VERSION="+wanted+" sh", 1)
	return install
}

type updatingPage struct {
	Version    string
	Restarting bool
	LogInAgain bool
	Error      string
}

func installUpdateFromPage(command string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		newVersion := updates.get()
		if newVersion == "" || !canSelfUpdate() {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if !updates.installing.TryLock() {
			w.WriteHeader(http.StatusConflict)
			renderPage(w, "updating", updatingPage{Version: newVersion, Error: "An update is already being installed. Wait a moment, then reload the dashboard."})
			return
		}
		log.Printf("updating from %s to %s", version, newVersion)
		if err := installUpdate(newVersion); err != nil {
			updates.installing.Unlock()
			log.Printf("update to %s: %v", newVersion, err)
			w.WriteHeader(http.StatusBadGateway)
			renderPage(w, "updating", updatingPage{Version: newVersion, Error: err.Error()})
			return
		}
		updates.setInstalled(newVersion)
		restarting := runsAsBackgroundJob(command)
		renderPage(w, "updating", updatingPage{Version: newVersion, Restarting: restarting, LogInAgain: command == "serve"})
		go func() {
			defer updates.installing.Unlock()
			time.Sleep(restartDelay)
			err := restartOtherJobs(command)
			if restarting {
				err = errors.Join(err, restartBackgroundJob(command, true))
			}
			if err != nil {
				log.Printf("restart after the update: %v", err)
			}
		}()
	}
}

func updateFromTerminal() error {
	if parseVersion(version) == nil {
		return errors.New("this is a local build; build it again to update it")
	}
	fmt.Printf("You have %s. Looking for a newer version...\n", version)
	newVersion, err := findUpdate()
	if err != nil {
		return err
	}
	if newVersion == "" {
		fmt.Println("That is the newest version.")
		if !canSelfUpdate() {
			return nil
		}
		// An earlier update may have replaced the file without being able to restart the dashboards.
		fmt.Println("Restarting devpulse to make sure it is in use.")
		return restartAfterUpdate(version)
	}
	if !canSelfUpdate() {
		fmt.Printf("%s is available. Install it with this command; your settings and reports stay:\n%s\n", newVersion, installVersion(newVersion).Command)
		return nil
	}
	fmt.Printf("Installing %s...\n", newVersion)
	if err := installUpdate(newVersion); err != nil {
		return fmt.Errorf("%s was not installed, and %s still works: %w", newVersion, version, err)
	}
	if err := restartAfterUpdate(newVersion); err != nil {
		return err
	}
	fmt.Printf("Updated to %s. What's new: %s/tag/%s\n", newVersion, releasesURL, newVersion)
	return nil
}

func restartAfterUpdate(installed string) error {
	if err := restartOtherJobs(""); err != nil {
		return fmt.Errorf("%s is installed, but the dashboards couldn't be restarted and may still run an older version. Run devpulse update again in a terminal on this user's desktop, or restart the computer: %w", installed, err)
	}
	return nil
}
