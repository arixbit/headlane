package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Define Remote… and Delete Remote Branch…, IntelliJ shape.
// Define Remote is reached from the Push dialog (where "no
// remotes" otherwise dead-ends) and from Settings; it is name +
// URL, an optional fetch right after, and git's own error verbatim
// for a duplicate name or a bad URL. Delete Remote Branch lives in
// the remote branch's submenu in the Branches popup and confirms
// naming the remote and branch — it deletes on the remote, which
// is other people's history too, and a protected branch says so.

// openDefineRemote opens the dialog; fromPush remembers to reopen
// the Push dialog (with any committed-but-not-pushed commit) once
// the remote exists, instead of stranding the user mid-push.
func (a *App) openDefineRemote(fromPush bool) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	a.remoteFromPush = fromPush
	a.remoteName.Set("origin")
	a.remoteURL.Set("")
	a.remoteFetch.Set(true)
	if fromPush {
		a.pushOpen.Set(false)
	} else {
		a.settingsOpen.Set(false)
	}
	a.remoteOpen.Set(true)
}

func (a *App) defineRemoteValid() bool {
	name := strings.TrimSpace(a.remoteName.Get())
	url := strings.TrimSpace(a.remoteURL.Get())
	return name != "" && !strings.HasPrefix(name, "-") &&
		!strings.ContainsAny(name, " \t/") &&
		url != "" && !strings.HasPrefix(url, "-")
}

func (a *App) confirmDefineRemote() {
	if a.busy.Peek() || a.repo == nil || !a.defineRemoteValid() {
		return
	}
	name := strings.TrimSpace(a.remoteName.Peek())
	url := strings.TrimSpace(a.remoteURL.Peek())
	fetch := a.remoteFetch.Peek()
	fromPush, committed := a.remoteFromPush, a.pushCommitted
	a.remoteOpen.Set(false)
	repo := a.repo
	a.runOp("Defining remote "+name, remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.AddRemote(ctx, name, url); err != nil {
				return opResult{after: func(error) bool {
					if committed != "" {
						a.errMsg.Set(fmt.Sprintf(
							"Committed %s, but defining the remote failed — "+
								"the commit is local only. Push… retries.",
							shortHash(committed)))
						return true
					}
					return false
				}}, err
			}
			status := "Defined remote " + name
			if fetch {
				if err := repo.FetchRemote(ctx, name); err != nil {
					// The remote exists; only the fetch failed.
					// Say exactly that next to git's error.
					return opResult{after: func(error) bool {
						if fromPush {
							a.openPushDialog(committed)
						}
						return false
					}}, fmt.Errorf("remote %s defined, but fetching it failed: %w",
						name, err)
				}
				status = "Defined remote " + name + " and fetched it"
			}
			return opResult{status: status, after: func(error) bool {
				if fromPush {
					a.openPushDialog(committed)
				} else {
					a.openSettings()
				}
				return false
			}}, nil
		})
}

func (a *App) cancelDefineRemote() {
	a.remoteOpen.Set(false)
	if a.remoteFromPush {
		a.openPushDialog(a.pushCommitted)
	} else {
		a.openSettings()
	}
}

func (a *App) defineRemoteDialog() {
	ui.Dialog(a.remoteOpen, func(panel ui.Element) {
		panel.Style(s.Width(520))
		ui.Text(a.L("Define Remote")).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.lt("Name:")).Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.remoteName).Placeholder("origin").
				Label("Remote name").Style(s.Width(160))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("URL:").Style(s.FontSize(12), muted, oneLine)
			ui.TextInput(a.remoteURL).
				Placeholder("https://github.com/you/repo.git").
				OnSubmit(a.confirmDefineRemote).
				Label("Remote URL").Style(s.Grow(1))
		})
		ui.Checkbox(a.remoteFetch, a.L("Fetch after defining")).
			Label("Fetch after defining")
		ui.Text("A duplicate name or an unreachable URL is git's error, "+
			"shown as-is; nothing is overwritten.").
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Cancel")).Key("remote-cancel").OnClick(a.cancelDefineRemote)
			ui.PrimaryButton("Define").Key("remote-confirm").
				Disabled(func() bool {
					return a.busy.Get() || !a.defineRemoteValid()
				}).OnClick(a.confirmDefineRemote)
		})
	})
}

// --- delete remote branch

func (a *App) openDeleteRemote(rb git.RemoteBranch) {
	a.deleteRemoteTarget = rb
	a.deleteRemoteOpen.Set(true)
}

func (a *App) doDeleteRemote() {
	rb := a.deleteRemoteTarget
	if a.protectedBlocked(rb.Short) {
		a.errMsg.Set(a.protectedBlockNote(rb.Short))
		return
	}
	repo := a.repo
	a.runOp("Deleting "+rb.Name+" on "+rb.Remote, remoteTimeout,
		func(ctx context.Context) (opResult, error) {
			if err := repo.DeleteRemoteBranch(ctx, rb.Remote, rb.Short); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Deleted " + rb.Short + " on " + rb.Remote}, nil
		})
}

func (a *App) remoteDialogs() {
	ui.AlertDialog(a.deleteRemoteOpen,
		func() string {
			rb := a.deleteRemoteTarget
			return "Delete branch '" + rb.Short + "' on remote '" + rb.Remote + "'?"
		},
		func() string {
			rb := a.deleteRemoteTarget
			return a.protectedWarning(rb.Short) +
				"This deletes " + rb.Name + " on the remote itself, for " +
				"everyone. Commits only reachable from that branch will " +
				"no longer be reachable there. Your local branches are " +
				"untouched."
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete on Remote", Destructive: true,
			OnClick: a.doDeleteRemote})
}
