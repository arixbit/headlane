// Command headlane is the Headlane desktop app: a native, lightweight
// Git client built with Go and MyGo.
//
// Usage: headlane [repository-path]
//
// With no argument it opens the current directory. The path may be a
// working tree or any directory inside one. If it is not a Git
// repository, the window says so instead of showing placeholder data.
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
	dir := "."
	switch len(os.Args) {
	case 1:
	case 2:
		dir = os.Args[1]
	default:
		fmt.Fprintln(os.Stderr, "usage: headlane [repository-path]")
		os.Exit(2)
	}
	app := mainpage.NewApp(dir)
	mygo.App.WhenReady(func() {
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
