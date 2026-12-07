// @soleil-clems: Manager - System tray for Linux
//go:build linux

package main

import (
	"os"
	"path/filepath"

	"github.com/energye/systray"
)

func updateTrayStarting() {}

const (
	trayShow    = 0
	trayStart   = 1
	trayStop    = 2
	trayBrowser = 3
	trayQuit    = 4
)

var (
	mStart *systray.MenuItem
	mStop  *systray.MenuItem
)

var trayEnd func()

func initTray(app *App) {
	trayApp = app

	// GNOME's AppIndicator extension looks the icon name up in IconThemePath
	// alone: there is no hicolor index.theme there, so icons inside
	// hicolor/<size>/apps are not found. Files at the root of the path are
	// ("unthemed" icons), so the icon is written there.
	home, _ := os.UserHomeDir()
	themePath := filepath.Join(home, ".socadmin", "icons")
	os.MkdirAll(themePath, 0755)
	os.WriteFile(filepath.Join(themePath, "soca-manager.png"), trayIconPNG, 0644)

	systray.SetIconThemePath(themePath)
	systray.SetIconName("soca-manager")
}

func startTrayOnMainThread() {
	start, end := systray.RunWithExternalLoop(func() {
		systray.SetIcon(trayIconBytes)
		systray.SetTooltip("Soca Manager")

		mShowItem := systray.AddMenuItem("Show Window", "")
		mShowItem.Click(func() { handleTrayClick(trayShow) })

		systray.AddSeparator()

		mStart = systray.AddMenuItem("Start Server", "")
		mStart.Click(func() { handleTrayClick(trayStart) })

		mStop = systray.AddMenuItem("Stop Server", "")
		mStop.Click(func() { handleTrayClick(trayStop) })

		systray.AddSeparator()

		mBrowserItem := systray.AddMenuItem("Open in Browser", "")
		mBrowserItem.Click(func() { handleTrayClick(trayBrowser) })

		systray.AddSeparator()

		mQuitItem := systray.AddMenuItem("Quit", "")
		mQuitItem.Click(func() { handleTrayClick(trayQuit) })
	}, func() {})

	trayEnd = end
	start()
}

func hideFromDock() {}
func showInDock()   {}

func cleanupTray() {
	if trayEnd != nil {
		trayEnd()
	}
}

func updateTrayServerState(running bool) {
	if mStart == nil || mStop == nil {
		return
	}
	if running {
		mStart.Disable()
		mStop.Enable()
		systray.SetTooltip("Soca Manager — Server running")
	} else {
		mStart.Enable()
		mStop.Disable()
		systray.SetTooltip("Soca Manager")
	}
}
