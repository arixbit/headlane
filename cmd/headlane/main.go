// Command headlane is the Headlane desktop app: a native, lightweight
// Git client built with Go and MyGo.
package main

import (
	"log"

	mainpage "github.com/arixbit/headlane/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	app := mainpage.NewApp()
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
