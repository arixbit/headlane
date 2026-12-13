package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Deepen batch 3 ops dialogs: sparse checkout, credentials,
// clean untracked, compare two commits, merge with options,
// remote edit, GitHub clone browsing via gh. One shared dialog
// shell (kind-switched) — these are occasional operations, and a
// single shell keeps the state surface small. Destructive actions
// (sparse disable, clean delete, remote remove) require the
// explicit confirm checkbox naming the consequence; nothing here
// reads or stores tokens/passwords (engine guarantees).

type d3Row struct {
	Label string
	Value string // path / clone URL
}

func (a *App) d3Show(kind, title, body string) {
	a.d3Kind.Set(kind)
	a.d3Title.Set(title)
	a.d3Body.Set(body)
	a.d3Confirm.Set(false)
	a.d3Rows.Set(nil)
	a.d3Open.Set(true)
}

func (a *App) openSparse() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	st, err := a.repo.SparseStatus(ctx)
	body := ""
	if err != nil {
		body = err.Error()
	} else if !st.Enabled {
		body = "Sparse checkout is off. Init folds the working tree to the patterns below (cone mode: directory names, one per line)."
	} else {
		body = fmt.Sprintf("Enabled (cone=%v). Patterns:\n%s", st.Cone, strings.Join(st.Patterns, "\n"))
		a.d3Input.Set(strings.Join(st.Patterns, "\n"))
	}
	if !st.Enabled {
		a.d3Input.Set("")
	}
	a.d3Check.Set(true) // cone
	a.d3Show("sparse", "Sparse Checkout", body)
}

func (a *App) openCredentials() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	info, err := a.repo.CredentialInfo(ctx)
	var b strings.Builder
	if err != nil {
		b.WriteString(err.Error())
	} else {
		if len(info.Helpers) == 0 {
			b.WriteString("No credential helper configured.\n")
		}
		for _, h := range info.Helpers {
			fmt.Fprintf(&b, "helper [%s] %s %s\n", h.Scope, h.Host, h.Helper)
		}
		fmt.Fprintf(&b, "SSH public keys: %s\n%s\n", strings.Join(info.SSHKeys, ", "), info.SSHNote)
		fmt.Fprintf(&b, "GitHub CLI: present=%v authed=%v %s\n", info.GitHubCLI, info.GitHubAuthed, info.GitHubNote)
		b.WriteString("Headlane never reads or stores tokens/passwords; helpers and SSH agents do.\n")
		b.WriteString("Set helper (global): osxkeychain / manager / libsecret / cache / store / empty to unset.")
	}
	a.d3Input.Set("")
	a.d3Show("credentials", "Credentials", b.String())
}

func (a *App) openClean() {
	if a.repo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	entries, err := a.repo.CleanPreview(ctx)
	if err != nil {
		a.errMsg.Set(err.Error())
		return
	}
	rows := make([]d3Row, 0, len(entries))
	for _, e := range entries {
		kind := "untracked"
		if e.Ignored {
			kind = "ignored"
		}
		if e.NestedRepo {
			kind += ", nested repo"
		}
		rows = append(rows, d3Row{
			Label: fmt.Sprintf("%s (%s, %d files, %d bytes)", e.Path, kind, e.Files, e.Size),
			Value: e.Path,
		})
	}
	a.d3Show("clean", "Clean Untracked",
		"Preview of untracked/ignored entries. Deleting is irreversible; tick confirm, then delete per row or all listed.")
	a.d3Rows.Set(rows)
}

func (a *App) openCompareCommits() {
	a.d3Input.Set("HEAD~1")
	a.d3Input2.Set("HEAD")
	a.d3Show("compare", "Compare Two Commits", "Older ref (first field) → newer ref (second field).")
}

func (a *App) openMergeOptions() {
	a.d3Input.Set("")
	a.d3Input2.Set("")
	a.d3Check.Set(false)
	a.d3Check2.Set(false)
	a.d3Show("merge", "Merge Branch with Options",
		"Branch name (first field), optional message (second; implies --no-ff). Checkboxes: --no-ff, --squash.")
}

func (a *App) openRemoteEdit() {
	a.d3Input.Set("origin")
	a.d3Input2.Set("")
	a.d3Check.Set(false)
	a.d3Show("remote", "Edit Remote",
		"Remote name (first field), new URL or new name (second). Checkbox: push URL. Buttons: Set URL / Rename / Remove (confirm).")
}

func (a *App) openGitHubRepos() {
	a.d3Show("github", "Clone from GitHub (gh)", "Loading via gh CLI…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		repos, err := git.ListGitHubRepos(ctx, 50)
		if a.post == nil {
			return
		}
		a.post(func() {
			if err != nil {
				a.d3Body.Set(err.Error())
				return
			}
			rows := make([]d3Row, 0, len(repos))
			for _, r := range repos {
				vis := "public"
				if r.IsPrivate {
					vis = "private"
				}
				rows = append(rows, d3Row{
					Label: fmt.Sprintf("%s (%s) %s", r.NameWithOwner, vis, r.Description),
					Value: r.URL,
				})
			}
			a.d3Body.Set("Your repositories via gh (no token stored). Clone fills the Clone dialog.")
			a.d3Rows.Set(rows)
		})
	}()
}

func (a *App) d3Lines() []string {
	var out []string
	for _, l := range strings.Split(a.d3Input.Peek(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// d3Action runs the dialog's primary/secondary action by kind+verb.
func (a *App) d3Action(verb string) {
	repo := a.repo
	kind := a.d3Kind.Peek()
	in := strings.TrimSpace(a.d3Input.Peek())
	in2 := strings.TrimSpace(a.d3Input2.Peek())
	switch kind {
	case "sparse":
		patterns := a.d3Lines()
		cone := a.d3Check.Peek()
		switch verb {
		case "primary": // Init+Set or Set
			a.d3Open.Set(false)
			a.runOp("Sparse checkout", writeTimeout, func(ctx context.Context) (opResult, error) {
				st, err := repo.SparseStatus(ctx)
				if err != nil {
					return opResult{}, err
				}
				if !st.Enabled {
					if err := repo.SparseInit(ctx, cone); err != nil {
						return opResult{}, err
					}
				}
				if len(patterns) > 0 {
					if err := repo.SparseSet(ctx, patterns); err != nil {
						return opResult{}, fmt.Errorf("%w (sparse is on; Disable restores the full tree)", err)
					}
				}
				return opResult{status: "Sparse checkout updated", selectHead: true}, nil
			})
		case "disable":
			if !a.d3Confirm.Peek() {
				a.d3Body.Set("Tick confirm to disable sparse checkout (full working tree returns).")
				return
			}
			a.d3Open.Set(false)
			a.runOp("Disabling sparse checkout", writeTimeout, func(ctx context.Context) (opResult, error) {
				if err := repo.SparseDisable(ctx); err != nil {
					return opResult{}, err
				}
				return opResult{status: "Sparse checkout disabled", selectHead: true}, nil
			})
		}
	case "credentials":
		a.d3Open.Set(false)
		a.runOp("Setting credential helper", writeTimeout, func(ctx context.Context) (opResult, error) {
			warn, err := repo.SetCredentialHelper(ctx, git.CredentialGlobal, in)
			if err != nil {
				return opResult{}, err
			}
			status := "Credential helper updated"
			if warn != "" {
				status += " — " + warn
			}
			return opResult{status: status}, nil
		})
	case "clean":
		if verb != "all" {
			return
		}
		if !a.d3Confirm.Peek() {
			a.d3Body.Set("Tick confirm first: deleting untracked/ignored files is irreversible.")
			return
		}
		var paths []string
		for _, r := range a.d3Rows.Peek() {
			paths = append(paths, r.Value)
		}
		a.d3Open.Set(false)
		a.runOp("Cleaning untracked", writeTimeout, func(ctx context.Context) (opResult, error) {
			deleted, err := repo.CleanSelected(ctx, paths)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: fmt.Sprintf("Deleted %d entries", len(deleted))}, nil
		})
	case "compare":
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		defer cancel()
		files, err := repo.CompareCommits(ctx, in, in2)
		if err != nil {
			a.d3Body.Set(err.Error())
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s → %s: %d files\n", in, in2, len(files))
		for _, f := range files {
			fmt.Fprintf(&b, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Added, f.Deleted)
		}
		a.d3Body.Set(b.String())
	case "merge":
		opts := git.MergeOptions{NoFF: a.d3Check.Peek(), Squash: a.d3Check2.Peek(), Message: in2}
		a.d3Open.Set(false)
		a.runOp("Merging "+in, writeTimeout, func(ctx context.Context) (opResult, error) {
			if err := repo.MergeBranchWithOptions(ctx, in, opts); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Merged " + in, selectHead: true}, nil
		})
	case "remote":
		switch verb {
		case "primary":
			a.d3Open.Set(false)
			push := a.d3Check.Peek()
			a.runOp("Setting remote URL", writeTimeout, func(ctx context.Context) (opResult, error) {
				if err := repo.SetRemoteURL(ctx, in, in2, push); err != nil {
					return opResult{}, err
				}
				return opResult{status: "Remote " + in + " URL updated"}, nil
			})
		case "rename":
			a.d3Open.Set(false)
			a.runOp("Renaming remote", writeTimeout, func(ctx context.Context) (opResult, error) {
				if err := repo.RenameRemote(ctx, in, in2); err != nil {
					return opResult{}, err
				}
				return opResult{status: "Renamed remote " + in + " to " + in2}, nil
			})
		case "disable": // remove
			if !a.d3Confirm.Peek() {
				a.d3Body.Set("Tick confirm to remove remote '" + in + "' (config + tracking refs; local branches stay).")
				return
			}
			a.d3Open.Set(false)
			a.runOp("Removing remote", writeTimeout, func(ctx context.Context) (opResult, error) {
				if err := repo.RemoveRemote(ctx, in); err != nil {
					return opResult{}, err
				}
				return opResult{status: "Removed remote " + in}, nil
			})
		}
	}
}

func (a *App) d3RowAction(row d3Row) {
	switch a.d3Kind.Peek() {
	case "clean":
		if !a.d3Confirm.Peek() {
			a.d3Body.Set("Tick confirm first: deleting '" + row.Value + "' is irreversible.")
			return
		}
		repo := a.repo
		a.d3Open.Set(false)
		a.runOp("Cleaning "+row.Value, writeTimeout, func(ctx context.Context) (opResult, error) {
			if _, err := repo.CleanSelected(ctx, []string{row.Value}); err != nil {
				return opResult{}, err
			}
			return opResult{status: "Deleted " + row.Value}, nil
		})
	case "github":
		a.d3Open.Set(false)
		a.cloneURL.Set(row.Value)
		a.openCloneDialog()
	}
}

func (a *App) deepen3OpsDialogs() {
	ui.Dialog(a.d3Open, func(panel ui.Element) {
		panel.Style(s.Width(620))
		ui.Text(a.d3Title).Style(s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(a.d3Body).Style(s.FontSize(12), muted)
		ui.TextArea(a.d3Input).Label("Primary input").Style(s.Height(52), s.Width(s.Fill))
		ui.TextInput(a.d3Input2).Label("Secondary input").Style(s.Width(s.Fill))
		ui.Row().Style(s.Gap(12)).Children(func() {
			ui.Checkbox(a.d3Check, "Option A (cone / --no-ff / push URL)").Label("Option A")
			ui.Checkbox(a.d3Check2, "Option B (--squash)").Label("Option B")
			ui.Checkbox(a.d3Confirm, a.L("Confirm destructive action")).Label("Confirm destructive action")
		})
		ui.List(a.d3Rows, func(r d3Row) string { return r.Value },
			func(r d3Row, _ ui.ListRow) {
				ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(r.Label).Style(s.FontSize(12), oneLine, s.Grow(1))
					ui.Button(a.L("Use")).Key("d3-row-" + r.Value).Label("Use " + r.Value).
						OnClick(func() { a.d3RowAction(r) })
				})
			}).RowHeight(24).Label("Entries").Style(s.Height(120), s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button(a.L("Close")).Key("d3-close").OnClick(func() { a.d3Open.Set(false) })
			ui.Button(a.L("Disable / Remove")).Key("d3-disable").
				OnClick(func() { a.d3Action("disable") })
			ui.Button(a.L("Rename / All")).Key("d3-alt").
				OnClick(func() {
					if a.d3Kind.Peek() == "clean" {
						a.d3Action("all")
					} else {
						a.d3Action("rename")
					}
				})
			ui.PrimaryButton(a.L("Apply")).Key("d3-apply").
				OnClick(func() { a.d3Action("primary") })
		})
	})
}
