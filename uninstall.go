package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const uninstallTries = 3

// uninstallToken is derived from the dev's own token, so it exists for every dev and can be checked while the team dashboard is offline.
func uninstallToken(devToken string) string {
	mac := hmac.New(sha256.New, []byte(devToken))
	mac.Write([]byte("uninstall"))
	return fmt.Sprintf("%X", mac.Sum(nil)[:4])
}

func uninstall(config Config, configPath string) error {
	if err := checkInstalledSettings(config, configPath); err != nil {
		return err
	}
	if config.sendsReports() && !config.hostsTeam() {
		if err := checkUninstallToken(config); err != nil {
			return err
		}
	} else if !confirmUninstall(config) {
		fmt.Println("Nothing was removed.")
		return nil
	}
	deleteData := askYes("Delete your settings and saved reports too? This can't be undone")

	for _, command := range []string{"tray", "dev", "serve"} {
		if err := removeBackgroundJob("devpulse-"+command, command); err != nil {
			return fmt.Errorf("could not stop devpulse in the background: %w", err)
		}
	}
	if deleteData {
		if err := deleteSettingsAndReports(config, configPath); err != nil {
			return err
		}
	} else {
		fmt.Printf("Kept your settings in %s and reports in %s.\n", configPath, firstNonEmpty(config.DataDir, defaultDataDir("")))
	}
	if err := removeProgram(); err != nil {
		return err
	}
	printLingerHint()
	fmt.Println("devpulse is uninstalled.")
	return nil
}

// checkInstalledSettings makes sure the token is checked against the settings devpulse really runs with, not a missing or different file.
func checkInstalledSettings(config Config, configPath string) error {
	path, err := jobFile("devpulse-dev")
	if err != nil {
		return err
	}
	job, err := os.ReadFile(path)
	if err != nil {
		return ignoreMissing(err)
	}
	absoluteConfig, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	if !strings.Contains(string(job), quotedInJob(absoluteConfig)) {
		return fmt.Errorf("devpulse runs with other settings than %s on this computer; leave out -config, or use the path from %s", absoluteConfig, path)
	}
	if !config.sendsReports() && !config.hostsTeam() {
		return fmt.Errorf("the settings in %s are missing or incomplete; run your setup command again, then uninstall", absoluteConfig)
	}
	return nil
}

func jobFile(name string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "LaunchAgents", "local."+name+".plist"), err
	case "windows":
		startupDir, err := windowsStartupDir()
		return filepath.Join(startupDir, name+".vbs"), err
	}
	configDir, err := os.UserConfigDir()
	return filepath.Join(configDir, "systemd", "user", name+".service"), err
}

func quotedInJob(path string) string {
	switch runtime.GOOS {
	case "darwin":
		return plistString(path)
	case "windows":
		byteOrderMark := 2
		return string(utf16File(path)[byteOrderMark:])
	}
	return systemdQuote(path)
}

func askYes(question string) bool {
	return strings.HasPrefix(strings.ToLower(ask(question+" y/n", "n")), "y")
}

func confirmUninstall(config Config) bool {
	if devs := len(config.Tokens); devs > 0 {
		fmt.Printf("The team dashboard runs on this computer, and %s can send reports to it.\n", countOf(devs, "dev", "devs"))
		fmt.Println("First copy each dev's uninstall token from the Team page. They need it to uninstall devpulse once this dashboard is gone.")
	}
	return askYes("Remove devpulse from this computer")
}

func checkUninstallToken(config Config) error {
	fmt.Println("You need an uninstall token. Your manager finds it on the Team page, under your name.")
	fmt.Println("If your manager has already removed you from the team, just press Enter.")
	for range uninstallTries {
		answer := ask("Uninstall token", "")
		if answer == "" {
			if errors.Is(send(config, Report{}), errAccessRemoved) {
				return nil
			}
			return errors.New("the team dashboard didn't confirm that you were removed, so nothing was uninstalled; ask your manager for your uninstall token")
		}
		if strings.EqualFold(answer, uninstallToken(config.Token)) {
			return nil
		}
		fmt.Println("That isn't your uninstall token.")
	}
	return errors.New("nothing was uninstalled; ask your manager for your uninstall token")
}

func removeBackgroundJob(name, command string) error {
	path, err := jobFile(name)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		removeSystemdService(path, command)
	case "darwin":
		removeLaunchdAgent(path, command)
	case "windows":
		stopWindowsJob(name, command)
	}
	return ignoreMissing(os.Remove(path))
}

func removeSystemdService(path, command string) {
	unitDir, unit := filepath.Split(path)
	if command == "dev" {
		removeOldDailyTimer(unitDir)
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	// systemctl fails where systemd doesn't run, such as in some WSL setups and containers; the files must still go.
	if err := runCommand("systemctl", "--user", "disable", "--now", unit); err != nil {
		fmt.Printf("Couldn't stop %s, so it may keep running until you log out: %v\n", unit, err)
		for _, target := range []string{"default.target.wants", "graphical-session.target.wants"} {
			os.Remove(filepath.Join(unitDir, target, unit))
		}
	}
}

func removeLaunchdAgent(path, command string) {
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if command == "dev" {
		removeOldDailyAgent(filepath.Dir(path), domain)
	}
	if _, err := os.Stat(path); err == nil {
		stopLaunchdAgent(domain, path)
	}
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// deleteSettingsAndReports deletes only files devpulse writes, because data_dir can point to a folder that holds other things.
func deleteSettingsAndReports(config Config, configPath string) error {
	teamReports := expandHome(firstNonEmpty(config.DataDir, defaultDataDir("reports")))
	if err := teamReportFiles(teamReports).delete(); err != nil {
		return err
	}
	myReports := defaultDataDir("my-reports")
	files, _ := filepath.Glob(filepath.Join(myReports, dayPattern+".json"))
	for _, file := range append(files, configPath) {
		if err := ignoreMissing(os.Remove(file)); err != nil {
			return err
		}
	}
	for _, folder := range []string{teamReports, myReports, defaultDataDir("")} {
		// os.Remove leaves a folder alone when something else is still in it.
		os.Remove(folder)
	}
	fmt.Println("Deleted your settings and saved reports.")
	return nil
}

func removeProgram() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		fmt.Println("Windows can't delete a program while it runs. To finish, delete", exe)
		return nil
	}
	return os.Remove(exe)
}

// printLingerHint leaves lingering on, because other services of this user may rely on it.
func printLingerHint() {
	if _, err := os.Stat(filepath.Join("/var/lib/systemd/linger", currentUserName())); err == nil {
		fmt.Println("Your background services still keep running after you log out. If nothing else needs that, run: loginctl disable-linger")
	}
}
