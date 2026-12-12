// Command headlane is the Headlane desktop app: a native, lightweight
// Git client built with Go and MyGo.
//
// Usage: headlane [repository-path]
//
// With a path it opens that repository (a working tree or any
// directory inside one). With no argument it shows the welcome
// screen — recent projects, Open…, Clone… — as IntelliJ does.
// A path that is not a Git repository lands on the same screen
// with the error and a Create Git Repository offer, instead of
// placeholder data.
package main

import (
	"fmt"
	"log"
	"os"

	mainpage "github.com/arixbit/headlane/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	dir := ""
	switch len(os.Args) {
	case 1:
	case 2:
		dir = os.Args[1]
	default:
		fmt.Fprintln(os.Stderr, "usage: headlane [repository-path]")
		os.Exit(2)
	}
	app := mainpage.NewApp(dir)
	// The native menu bar (File/Edit/Git/View/Window/Help) is
	// rebuilt whenever enablement or recents change; MyGo
	// re-installs it on SetMenu.
	app.OnMenuChanged = func() { mygo.App.SetMenu(app.Menu()) }
	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(app.Menu())
		mygo.NewWindow(mygo.WindowOptions{
			Title:   "Headlane",
			Width:   1642,
			Height:  1015,
			Content: ui.View(app.View),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
