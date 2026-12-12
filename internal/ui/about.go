package mainpage

import (
	"context"
	"runtime"

	"github.com/arixbit/headlane/internal/update"
	"github.com/arixbit/headlane/internal/version"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// About + Check for Updates, IntelliJ's Help-menu shape. The
// check asks GitHub Releases (internal/update) and only ever
// reports: Headlane ships ad-hoc/unsigned, so there is no
// silent auto-install — a newer release opens its download page
// in the browser and the user installs it the same way as the
// first time (Gatekeeper/SmartScreen click-through included).
// A failed check says so in the dialog and changes nothing.

// updateChecker is injectable so headless tests never touch the
// network.
var updateChecker = update.Default

// openExternal is injectable for the same reason.
var openExternal = mygo.Shell.OpenExternal

func (a *App) openAbout() {
	a.aboutOpen.Set(true)
}

// checkForUpdates opens the About dialog and runs the check off
// the UI thread; the result lands in the dialog, not a banner,
// so an offline machine is not an error state for the app.
func (a *App) checkForUpdates() {
	a.aboutOpen.Set(true)
	if a.updBusy.Peek() {
		return
	}
	a.updBusy.Set(true)
	a.updNote.Set("Checking for updates…")
	a.updURL.Set("")
	checker := updateChecker() // capture before the goroutine
	go func() {
		res, err := checker.Check(context.Background(), version.Version)
		finish := func() {
			a.updBusy.Set(false)
			switch {
			case err != nil:
				a.updNote.Set("Could not check for updates: " + err.Error())
			case res.Newer:
				a.updNote.Set("Headlane " + res.Latest +
					" is available. You have " + res.Current +
					". Download it from the release page and install " +
					"it over this copy.")
				a.updURL.Set(res.URL)
			default:
				a.updNote.Set("Headlane " + res.Current +
					" is the latest release.")
			}
		}
		if a.post != nil {
			a.post(finish)
		} else {
			finish()
		}
	}()
}

func (a *App) aboutDialogs() {
	ui.Dialog(a.aboutOpen, func(panel ui.Element) {
		panel.Style(s.Width(440))
		ui.Text("Headlane").Style(s.FontSize(16), s.FontWeight(s.Bold))
		ui.Text("Version "+version.String()+" · "+
			runtime.GOOS+"/"+runtime.GOARCH).
			Style(s.FontSize(12), muted)
		ui.Text("A native, lightweight Git client: Rebased's "+
			"operations and pages, without the IntelliJ platform.").
			Style(s.FontSize(12), muted)
		ui.Text("github.com/"+update.Repo).Style(s.FontSize(12), muted, oneLine)
		ui.Show(func() bool { return a.updNote.Get() != "" }, func() {
			ui.Text(a.updNote).Style(s.FontSize(12))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button("Check for Updates").Key("about-check").
				Label("Check for Updates").
				Disabled(func() bool { return a.updBusy.Get() }).
				OnClick(a.checkForUpdates)
			ui.Show(func() bool { return a.updURL.Get() != "" }, func() {
				ui.PrimaryButton("Open Release Page").Key("about-open-release").
					Label("Open Release Page").
					OnClick(func() {
						if err := openExternal(a.updURL.Peek()); err != nil {
							a.updNote.Set("Could not open the browser: " +
								err.Error() + " — " + a.updURL.Peek())
						}
					})
			})
			ui.Box().Style(s.Grow(1))
			ui.Button("Close").Key("about-close").
				OnClick(func() { a.aboutOpen.Set(false) })
		})
	})
}
