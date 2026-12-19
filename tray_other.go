//go:build !linux && !windows

package main

import "errors"

func runTray(Config) error {
	return errors.New("the tray icon is only available on Linux and Windows for now")
}
