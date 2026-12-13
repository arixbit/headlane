package mainpage

import (
	"context"
	"os"
	"strings"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	"github.com/arixbit/headlane/internal/version"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Settings, IntelliJ shape reduced to what Headlane has: the Update
// Project default method (persisted now, not session-only),
// protected branches, the commit identity git would use
// (read-only — it is git config, edited there), and the
// repository's remotes with Define Remote…. Settings persist to a
// JSON file in the OS config directory (see internal/config);
// HEADLANE_CONFIG overrides the path, which is how tests stay out
// of the real config. A missing or corrupt file means defaults,
// never a crash.
//
// Protected branches are IntelliJ's guardrail: force push, hard
// reset, branch deletion (local or remote) and interactive rebase
// on a protected branch say so inside their existing confirmation,
// so the destructive click is never the first time the user hears
// the branch was protected. Patterns may use * and ? globs
// (release/*), as in IntelliJ.

// settingsFile is where settings persist for this run.
func settingsFile() string {
	if path := os.Getenv("HEADLANE_CONFIG"); path != "" {
		return path
	}
	path, err := config.Path()
	if err != nil {
		return ""
	}
	return path
}

// loadSettings reads persisted settings into the app. Any failure
// is defaults: settings must never keep the app from opening.
func (a *App) loadSettings() {
	a.settings = config.Default()
	if path := settingsFile(); path != "" {
		if loaded, err := config.LoadFrom(path); err == nil {
			a.settings = loaded
		}
	}
	a.updateMethod.Set(a.settings.UpdateMethod)
	a.optSignOff.Set(a.settings.CommitSignOff)
	a.optAuthorName.Set(a.settings.CommitAuthorName)
	a.optAuthorEmail.Set(a.settings.CommitAuthorEmail)
	if a.settings.CommitSigning != "" {
		a.optSign.Set(a.settings.CommitSigning == "on")
		a.optSignTouched = true
	}
	if a.settings.CommitSigningKey != "" &&
		a.settings.CommitSigning != "off" {
		// A saved key override implies signing with it.
		a.optSign.Set(true)
		a.optSignTouched = true
	}
	a.diffSplit.Set(a.settings.DiffSplit)
	switch a.settings.DiffInline {
	case "char":
		a.diffInline.Set("Char")
	case "none":
		a.diffInline.Set("None")
	default:
		a.diffInline.Set("Word")
	}
	switch a.settings.DiffWhitespace {
	case "ignore-all":
		a.diffWS.Set("IgnoreAll")
	case "ignore-blank":
		a.diffWS.Set("IgnoreBlank")
	default:
		a.diffWS.Set("Show")
	}
	a.loadDeepen4()
	a.loadDeepen5()
	if a.settings.DiffWrapSet {
		a.diffWrap.Set(a.settings.DiffWrap)
	} // else keep the soft-wrap default
	a.diffExpand.Set(a.settings.DiffExpandAll)
	a.applyDiffOptions(false)
}

// saveSettings persists the app's settings; a failure is the
// banner's, verbatim, and the in-memory settings stay as chosen.
func (a *App) saveSettings() bool {
	path := settingsFile()
	if path == "" {
		a.errMsg.Set("Cannot resolve a settings file path on this system.")
		return false
	}
	if err := a.settings.SaveTo(path); err != nil {
		a.errMsg.Set("Saving settings: " + err.Error())
		return false
	}
	// Deepen4 block lives under its own key; write it after
	// Settings so neither save clobbers the other.
	a.saveDeepen4()
	a.saveDeepen5()
	return true
}

// protectedWarning is the protected-branch line for a confirmation
// dialog, "" when branch is not protected.
func (a *App) protectedWarning(branch string) string {
	if branch == "" || !a.settings.IsProtected(branch) {
		return ""
	}
	return "'" + branch + "' is a protected branch (Settings). "
}

// openSettings loads the dialog state: persisted values, identity
// and remotes from the open repository when there is one.
func (a *App) openSettings() {
	a.writeDeepen3Signals()
	a.writeDeepen5Signals()
	a.settingsExtDiff.Set(a.settings.ExternalDiffCommand)
	a.settingsExtEditor.Set(a.settings.ExternalEditorCommand)
	a.settingsGraphOptIn.Set(a.settings.CommitGraphOptIn)
	a.settingsDiffPreset.Set("Custom")
	a.writePresentationSignals()
	a.settingsMethod.Set(a.settings.UpdateMethod)
	a.settingsProtected.Set(strings.Join(a.settings.ProtectedBranches, "\n"))
	a.settingsIdentity.Set("Open a repository to see its commit identity.")
	a.settingsRemotes.Set(nil)
	if a.repo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		if name, email, err := a.repo.Identity(ctx); err == nil {
			switch {
			case name == "" && email == "":
				a.settingsIdentity.Set("No commit identity configured " +
					"(git config user.name / user.email).")
			case email == "":
				a.settingsIdentity.Set(name)
			case name == "":
				a.settingsIdentity.Set(email)
			default:
				a.settingsIdentity.Set(name + " <" + email + ">")
			}
		}
		if remotes, err := a.repo.Remotes(ctx); err == nil {
			a.settingsRemotes.Set(remotes)
		}
	}
	a.settingsOpen.Set(true)
}

// confirmSettings saves the dialog: update method default and
// protected branches, one per line.
func (a *App) confirmSettings() {
	// Deepen3 fields validate first: a keymap conflict or a bad
	// auto-fetch value keeps the dialog open with the reason,
	// and nothing (including the fields below) is saved.
	draft, problems := a.validateDeepen3()
	if len(problems) > 0 {
		a.settingsKeymapNote.Set(strings.Join(problems, "\n"))
		return
	}
	a.settingsKeymapNote.Set("")
	var protected []string
	for _, line := range strings.Split(a.settingsProtected.Peek(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			protected = append(protected, line)
		}
	}
	a.settings.UpdateMethod = a.settingsMethod.Peek()
	a.settings.ProtectedBranches = protected
	a.settings.ExternalDiffCommand = strings.TrimSpace(a.settingsExtDiff.Peek())
	a.settings.ExternalEditorCommand = strings.TrimSpace(a.settingsExtEditor.Peek())
	a.settings.CommitGraphOptIn = a.settingsGraphOptIn.Peek()
	a.applyDeepen3(draft)
	a.collectDeepen4()
	a.collectDeepen5()
	a.readPresentationSignals()
	a.updateMethod.Set(a.settings.UpdateMethod)
	if a.saveSettings() {
		a.settingsOpen.Set(false)
		a.opStatus.Set(a.L("Settings saved"))
		// Theme/accent retint live, shortcuts re-register, and
		// the auto-fetch ticker restarts at the new interval —
		// none of them needs a restart.
		a.applyTheme()
		a.keymapRev.Set(a.keymapRev.Peek() + 1)
		a.restartAutoFetch()
		// Menu rebuild (language) + refresh (Log/branches rendering).
		a.applyPresentation()
	}
}

func (a *App) settingsDialogs() {
	L := a.L
	ui.Dialog(a.settingsOpen, func(panel ui.Element) {
		panel.Style(s.Width(680))
		ui.Text(a.lt("Settings")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("Headlane "+version.String()).
				Style(s.FontSize(12), muted, oneLine, s.Grow(1))
			ui.Button(a.lt("Check for Updates…")).Key("settings-check-updates").
				Label("Check for Updates").
				OnClick(func() {
					a.settingsOpen.Set(false)
					a.checkForUpdates()
				})
		})
		// The dialog outgrew a short window (theme/keymap joined
		// presentation/remotes): the middle scrolls, Save/Cancel
		// stay pinned below.
		ui.ScrollView().Style(s.Height(560), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
				a.deepen3SettingsSection()
				ui.Text(a.lt("Update Project default")).Style(s.FontSize(12), s.FontWeight(s.Bold))
				ui.RadioGroup(func() {
					ui.Radio(a.settingsMethod, string(git.UpdateMerge),
						L("Merge incoming changes")).
						Label("Default update by merge")
					ui.Radio(a.settingsMethod, string(git.UpdateRebase),
						L("Rebase onto incoming changes")).
						Label("Default update by rebase")
				})
				ui.Text(a.lt("Protected branches")).Style(s.FontSize(12), s.FontWeight(s.Bold))
				ui.Text(a.lt("One per line; * and ? are globs (release/*). Force push, hard reset, branch deletion and interactive rebase on a protected branch warn inside their confirmation.")).
					Style(s.FontSize(11), muted)
				ui.TextArea(a.settingsProtected).Placeholder("main\nrelease/*").
					Label("Protected branches").Style(s.Height(44), s.Width(s.Fill))
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(a.lt("External diff")).Style(s.FontSize(12), muted, oneLine)
					ui.Select(a.settingsDiffPreset, diffPresetOptions()).
						Label("External diff tool preset")
					ui.Button(a.lt("Use")).Key("settings-diff-preset").
						Label("Use selected diff tool preset").
						OnClick(a.applyDiffPreset)
					ui.TextInput(a.settingsExtDiff).
						Placeholder("code --diff {local} {remote}").
						Label("External diff command").Style(s.Grow(1))
				})
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(a.lt("External editor")).Style(s.FontSize(12), muted, oneLine)
					ui.TextInput(a.settingsExtEditor).
						Placeholder("code {file}").
						Label("External editor command").Style(s.Grow(1))
				})
				ui.Checkbox(a.settingsGraphOptIn,
					L("Maintain commit-graph after fetches (off = never write .git/objects silently)")).
					Label("Maintain commit-graph after fetches")
				a.presentationSettingsSection()
				a.deepen4SettingsSection()
				a.deepen5SettingsSection()
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(a.lt("Commit identity:")).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
					ui.Text(a.settingsIdentity).Style(s.FontSize(12), muted, oneLine)
					ui.Box().Style(s.Grow(1))
					ui.Text(a.lt("Remotes")).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
				})
				ui.Show(func() bool { return len(a.settingsRemotes.Get()) == 0 }, func() {
					ui.Text(a.lt("No remotes defined for this repository.")).
						Style(s.FontSize(12), muted)
				})
				ui.List(a.settingsRemotes, func(r git.Remote) string { return r.Name },
					func(r git.Remote, _ ui.ListRow) {
						ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8),
							s.Align(s.Center)).Children(func() {
							ui.Text(r.Name).Style(s.FontSize(12), s.FontWeight(s.Bold), oneLine)
							ui.Text(r.URL).Style(s.FontSize(12), muted, oneLine, s.Grow(1))
						})
					}).RowHeight(24).Label("Remotes").Style(s.Height(44), s.Width(s.Fill))
			})
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.lt("Define Remote…")).Key("settings-define-remote").
				Label("Define Remote").
				Disabled(func() bool { return a.busy.Get() || !a.opened.Get() }).
				OnClick(func() { a.openDefineRemote(false) })
			ui.Box().Style(s.Grow(1))
			ui.Button(a.lt("Cancel")).Key("settings-cancel").
				OnClick(func() { a.settingsOpen.Set(false) })
			ui.PrimaryButton(a.lt("Save")).Key("settings-save").OnClick(a.confirmSettings)
		})
		ui.Text(func() string {
			if path := settingsFile(); path != "" {
				return L("Stored in") + " " + path
			}
			return ""
		}).Style(s.FontSize(11), muted, oneLine)
	})
	a.defineRemoteDialog()
}
