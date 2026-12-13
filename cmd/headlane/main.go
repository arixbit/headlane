// Command headlane is the Headlane desktop app: a native, lightweight
// Git client built with Go and MyGo.
//
// Usage: headlane [repository-path]
//
//	headlane --version
//	headlane --help
//
// With a path it opens that repository (a working tree or any
// directory inside one). With no argument it shows the welcome
// screen — recent projects, Open…, Clone… — as IntelliJ does.
// A path that is not a Git repository lands on the same screen
// with the error and a Create Git Repository offer, instead of
// placeholder data. --version/--help print and exit without
// opening a window, so packaged builds can be smoke-tested
// headlessly on every platform.
package main

import (
	"fmt"
	"log"
	"os"

	mainpage "github.com/arixbit/headlane/internal/ui"
	"github.com/arixbit/headlane/internal/version"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const usage = `usage: headlane [repository-path]
       headlane --version
       headlane --help

Headlane is a native, lightweight Git client (Rebased's operations
and pages, without the IntelliJ platform). With a repository path
it opens that repository; with no argument it shows the welcome
screen (recent projects, Open…, Clone…).`

func main() {
	dir := ""
	switch len(os.Args) {
	case 1:
	case 2:
		switch os.Args[1] {
		case "--version", "-version", "version":
			fmt.Println("headlane " + version.String())
			return
		case "--help", "-help", "-h", "help":
			fmt.Println(usage)
			return
		default:
			dir = os.Args[1]
		}
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	// One version everywhere: internal/version (ldflags at
	// release time) drives --version, About, the update check
	// and, through this, MyGo's own version reporting. The
	// bundle/installer metadata comes from the same value via
	// `mygo build -version` in scripts/release.sh.
	mygo.App.SetName("Headlane")
	mygo.App.SetVersion(version.Version)
	// Multi-window: each window owns an App (isolated repo
	// state, watcher, dialogs). The native menu bar is
	// app-global in MyGo, so it follows the focused window:
	// OnFocus installs that window's menu, and an unfocused
	// window's OnMenuChanged does not steal it.
	var focused *mainpage.App
	var openWindow func(dir string)
	openWindow = func(dir string) {
		app := mainpage.NewApp(dir)
		app.OnNewWindow = func() { openWindow("") }
		app.OnMenuChanged = func() {
			if focused == app {
				mygo.App.SetMenu(app.Menu())
			}
		}
		width, height := app.WindowSize()
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "Headlane",
			Width:   width,
			Height:  height,
			Content: ui.View(app.View),
		})
		focused = app
		mygo.App.SetMenu(app.Menu())
		win.OnFocus(func() {
			focused = app
			mygo.App.SetMenu(app.Menu())
		})
		win.OnResize(func() {
			w, h := win.Size()
			app.NoteWindowSize(w, h)
		})
		win.OnClose(func(*mygo.CloseEvent) {
			w, h := win.Size()
			app.NoteWindowSize(w, h)
			app.SaveWindowState()
			if focused == app {
				focused = nil
			}
		})
		win.OnClosed(func() { app.Dispose() })
	}
	mygo.App.WhenReady(func() { openWindow(dir) })
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
