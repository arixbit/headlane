package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Commit options, IntelliJ's gear in the Commit tool window:
// Amend (fold checked changes into HEAD, message prefilled from
// HEAD, pushed-commit warning), author override, sign-off,
// signing (starting from git's commit.gpgsign), skip-hooks in
// advanced position with its warning, and message history /
// template. Author, sign-off and the signing override persist in
// Settings as IntelliJ remembers them; Amend and skip-hooks are
// per-commit and reset after every commit — never remembered,
// never silent.

// gitConfigDefaultKey is the key picker's first entry: no
// override, user.signingkey from git config decides.
const gitConfigDefaultKey = "git config default"

// selectedSigningKey resolves the picker to a key ID, "" for
// git config default. Before the dialog is first opened the
// picker is unset and the persisted override applies.
func (a *App) selectedSigningKey() string {
	pick := a.optKeyPick.Peek()
	if pick == "" {
		return a.settings.CommitSigningKey
	}
	if pick == gitConfigDefaultKey {
		return ""
	}
	for _, key := range a.optKeys {
		if key.Label() == pick {
			return key.ID
		}
	}
	return a.settings.CommitSigningKey
}

// commitOptions is the options as they stand, for the engine.
func (a *App) commitOptions() git.CommitOptions {
	opts := git.CommitOptions{
		Amend:       a.optAmend.Peek(),
		AuthorName:  strings.TrimSpace(a.optAuthorName.Peek()),
		AuthorEmail: strings.TrimSpace(a.optAuthorEmail.Peek()),
		SignOff:     a.optSignOff.Peek(),
		NoVerify:    a.optNoVerify.Peek(),
		Cleanup:     a.d5s().settings.CommitCleanup,
	}
	// Signing: untouched means git config decides. Once the
	// user has opened the dialog, the checkbox shows the
	// effective state; persisting happens in closeCommitOptions,
	// and a checkbox matching config stores no override.
	if a.optSignTouched {
		if a.optSign.Peek() {
			opts.Signing = git.SigningOn
		} else {
			opts.Signing = git.SigningOff
		}
	} else if a.settings.CommitSigning != "" {
		opts.Signing = git.Signing(a.settings.CommitSigning)
	}
	if opts.Signing != git.SigningOff {
		opts.SigningKey = a.selectedSigningKey()
	}
	return opts
}

// openCommitOptions loads the dialog: signing state from git
// config, whether HEAD is pushed (amend warning), message
// history and template.
func (a *App) openCommitOptions() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	enabled, format, key, err := a.repo.SigningConfig(ctx)
	note := ""
	switch {
	case err != nil:
		note = "Signing config unreadable: " + err.Error()
	case enabled:
		note = fmt.Sprintf("git config commit.gpgsign is on (%s", format)
		if key != "" {
			note += ", key " + key
		}
		note += ") — commits sign by default."
	default:
		note = "git config commit.gpgsign is off — commits are unsigned by default."
		if key != "" {
			note += " Signing key: " + key + "."
		}
	}
	a.optNote.Set(note)
	a.optConfigKey = key
	if keys, keyNote, kerr := a.repo.SigningKeys(ctx); kerr == nil {
		a.optKeys = keys
		a.optKeyNote.Set(keyNote)
	} else {
		a.optKeys = nil
		a.optKeyNote.Set("Signing keys unreadable: " + kerr.Error())
	}
	// Picker starts at the persisted override when there is one
	// (adding it as an entry when the tool no longer lists it,
	// so it never silently changes), else git config default.
	a.optKeyPick.Set(gitConfigDefaultKey)
	if saved := a.settings.CommitSigningKey; saved != "" && saved != key {
		found := false
		for _, k := range a.optKeys {
			if k.ID == saved {
				a.optKeyPick.Set(k.Label())
				found = true
			}
		}
		if !found {
			savedKey := git.SigningKey{ID: saved,
				UID: "saved signing key (not listed by the tool)"}
			a.optKeys = append(a.optKeys, savedKey)
			a.optKeyPick.Set(savedKey.Label())
		}
	}
	if !a.optSignTouched && a.settings.CommitSigning == "" {
		a.optSign.Set(enabled)
	}
	a.optHeadPushed, _ = a.repo.HeadPushed(ctx)
	if history, err := a.repo.RecentCommitMessages(ctx, 20); err == nil {
		a.optHistory.Set(history)
		a.optHistoryPick.Set("")
	}
	a.optTemplate = a.repo.CommitTemplate(ctx)
	a.commitOptsOpen.Set(true)
}

// toggleAmend is the Amend checkbox: checking it prefills the
// message with HEAD's (IntelliJ), saving the draft; unchecking
// restores the draft when the message still holds HEAD's text.
func (a *App) toggleAmend() {
	if a.optAmend.Peek() {
		a.optAmend.Set(false)
		if a.optDraftSaved {
			if head, err := a.headMessage(); err == nil &&
				strings.TrimSpace(a.msg.Peek()) == strings.TrimSpace(head) {
				a.msg.Set(a.optDraftBefore)
			}
			a.optDraftSaved = false
		}
		return
	}
	a.optAmend.Set(true)
	if head, err := a.headMessage(); err == nil && head != "" {
		a.optDraftBefore = a.msg.Peek()
		a.optDraftSaved = true
		a.msg.Set(head)
	}
	if a.repo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		a.optHeadPushed, _ = a.repo.HeadPushed(ctx)
		cancel()
	}
}

func (a *App) headMessage() (string, error) {
	if a.repo == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	return a.repo.HeadMessage(ctx)
}

// closeCommitOptions persists the remembered options (author,
// sign-off, signing override) and closes. A signing checkbox
// matching git config stores no override, so config stays in
// charge until the user actually deviates.
func (a *App) closeCommitOptions() {
	a.settings.CommitSignOff = a.optSignOff.Peek()
	a.settings.CommitAuthorName = strings.TrimSpace(a.optAuthorName.Peek())
	a.settings.CommitAuthorEmail = strings.TrimSpace(a.optAuthorEmail.Peek())
	if a.optSignTouched && a.repo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		enabled, _, _, err := a.repo.SigningConfig(ctx)
		cancel()
		switch {
		case err != nil:
			// Keep whatever override was stored.
		case a.optSign.Peek() == enabled:
			a.settings.CommitSigning = ""
		case a.optSign.Peek():
			a.settings.CommitSigning = string(git.SigningOn)
		default:
			a.settings.CommitSigning = string(git.SigningOff)
		}
	}
	// Key override persists only when it deviates from git
	// config, like the signing tri-state above.
	if selected := a.selectedSigningKey(); selected == "" ||
		selected == a.optConfigKey {
		a.settings.CommitSigningKey = ""
	} else {
		a.settings.CommitSigningKey = selected
	}
	a.saveSettings()
	a.commitOptsOpen.Set(false)
}

// afterCommitLanded resets the per-commit options. Amend and
// skip-hooks never carry into the next commit.
func (a *App) afterCommitLanded() {
	a.optAmend.Set(false)
	a.optNoVerify.Set(false)
	a.optDraftSaved = false
}

func (a *App) commitOptionsDialogs() {
	ui.Dialog(a.commitOptsOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.lt("Commit Options")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Checkbox(a.optAmend, a.L("Amend commit")).Label("Amend commit").
			OnClick(a.toggleAmend)
		ui.Show(func() bool { return a.optAmend.Get() && a.optHeadPushed }, func() {
			ui.Text("⚠ HEAD is already pushed. Amending rewrites published "+
				"history; the next push will need Force Push… and anyone "+
				"who pulled will diverge.").
				Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		ui.Text(a.lt("Author (blank = configured identity)")).
			Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(a.optAuthorName).Placeholder("Author name").
				Label("Author name").Style(s.Grow(1))
			ui.TextInput(a.optAuthorEmail).Placeholder("author@example.com").
				Label("Author email").Style(s.Grow(1))
		})
		ui.Show(func() bool {
			return a.commitOptions().Validate() != nil
		}, func() {
			ui.Text(func() string {
				if err := a.commitOptions().Validate(); err != nil {
					return err.Error()
				}
				return ""
			}).Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		ui.Checkbox(a.optSignOff, a.L("Sign-off")).Label("Sign-off")
		ui.Checkbox(a.optSign, a.L("Sign commit")).Label("Sign commit").
			OnClick(func() {
				a.optSignTouched = true
				a.optSign.Set(!a.optSign.Peek())
			})
		ui.Text(a.optNote).Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Signing key:")).Style(s.FontSize(12), muted)
			ui.Select(a.optKeyPick, func() []string {
				options := []string{gitConfigDefaultKey}
				for _, key := range a.optKeys {
					options = append(options, key.Label())
				}
				return options
			}).Label("Signing key").
				Disabled(func() bool { return !a.optSign.Get() }).
				Style(s.Grow(1))
		})
		ui.Show(func() bool { return a.optKeyNote.Get() != "" }, func() {
			ui.Text(a.optKeyNote).Style(s.FontSize(11), muted)
		})
		ui.Text(a.lt("Advanced")).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Checkbox(a.optNoVerify, "Skip commit hooks (--no-verify)").
			Label("Skip commit hooks")
		ui.Show(a.optNoVerify.Get, func() {
			ui.Text("⚠ Hooks will not run for this commit. This is not "+
				"remembered; the next commit runs hooks again.").
				Style(s.FontSize(11), s.TextColor(s.Palette.Accent))
		})
		ui.Text(a.L("Commit message")).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Select(a.optHistoryPick, func() []string {
				options := []string{"Message history…"}
				for _, msg := range a.optHistory.Get() {
					subject, _, _ := strings.Cut(msg, "\n")
					options = append(options, subject)
				}
				return options
			}).Label("Commit message history").Style(s.Grow(1))
			ui.Button(a.L("Use")).Key("opt-history-use").Label("Use history message").
				Disabled(func() bool {
					return a.optHistoryPick.Get() == "" ||
						a.optHistoryPick.Get() == "Message history…"
				}).OnClick(func() {
				subject := a.optHistoryPick.Peek()
				for _, msg := range a.optHistory.Peek() {
					if s0, _, _ := strings.Cut(msg, "\n"); s0 == subject {
						a.msg.Set(msg)
						break
					}
				}
			})
			ui.Button(a.L("Template")).Key("opt-template").Label("Use commit template").
				Disabled(func() bool { return a.optTemplate == "" }).
				Tooltip("commit.template from git config").
				OnClick(func() { a.msg.Set(a.optTemplate) })
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.PrimaryButton("OK").Key("commit-opts-ok").
				OnClick(a.closeCommitOptions)
		})
	})
	a.smartCheckoutDialogs()
}
