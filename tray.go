//go:build linux || windows

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"fyne.io/systray"
)

const trayRefresh = 15 * time.Second

func runTray(config Config, configPath string) error {
	if !config.sendsReports() && !config.hostsTeam() {
		return errors.New("devpulse isn't set up on this computer yet; run devpulse setup")
	}
	systray.Run(func() { showTray(config, configPath) }, nil)
	return nil
}

func showTray(config Config, configPath string) {
	systray.SetIcon(trayIcon)
	systray.SetTooltip("devpulse")

	var refreshers []func()
	if config.sendsReports() {
		refreshers = append(refreshers, addDevItems(func() string {
			if current, err := loadConfig(configPath); err == nil {
				return current.devURL()
			}
			return config.devURL()
		}))
	}
	if config.hostsTeam() {
		refreshers = append(refreshers, addTeamItems(config.teamURL()))
	}
	onClick(systray.AddMenuItem("Quit", "Hide this icon. Reports keep syncing."), systray.Quit)

	go func() {
		for {
			for _, refresh := range refreshers {
				refresh()
			}
			time.Sleep(trayRefresh)
		}
	}()
}

// addDevItems looks the address up each time, because the dev dashboard can move to another port when it starts.
func addDevItems(address func() string) (refresh func()) {
	status := addStatusItem()
	refresh = func() { showState(status, devState(address())) }
	onClick(systray.AddMenuItem("Open my dashboard", ""), func() { openBrowser(address()) })
	syncNow := systray.AddMenuItem("Sync now", "")
	onClick(syncNow, func() {
		syncNow.Disable()
		status.SetTitle("Syncing…")
		if response, err := http.Post(address()+"/sync", "application/x-www-form-urlencoded", nil); err == nil {
			response.Body.Close()
		}
		refresh()
		syncNow.Enable()
	})
	systray.AddSeparator()
	return refresh
}

func addTeamItems(address string) (refresh func()) {
	status := addStatusItem()
	onClick(systray.AddMenuItem("Open team dashboard", ""), func() { openBrowser(address) })
	systray.AddSeparator()
	return func() { showState(status, teamState(address)) }
}

func addStatusItem() *systray.MenuItem {
	item := systray.AddMenuItem("Checking…", "")
	item.Disable()
	return item
}

func showState(item *systray.MenuItem, state syncState) {
	mark := "🟢 "
	if !state.OK {
		mark = "🟠 "
	}
	headline, _, _ := strings.Cut(state.Text, ". ")
	item.SetTitle(mark + headline)
}

func onClick(item *systray.MenuItem, action func()) {
	go func() {
		for range item.ClickedCh {
			action()
		}
	}()
}

func devState(address string) syncState {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(address + "/status")
	if err != nil {
		return syncState{Text: "devpulse isn't running"}
	}
	defer response.Body.Close()
	var state syncState
	if err := json.NewDecoder(response.Body).Decode(&state); err != nil {
		return syncState{Text: "devpulse isn't running"}
	}
	return state
}

func teamState(address string) syncState {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(address + "/health")
	if err != nil {
		return syncState{Text: "Team dashboard isn't running"}
	}
	response.Body.Close()
	return syncState{Text: "Team dashboard is running", OK: response.StatusCode == http.StatusOK}
}
