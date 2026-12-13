package mainpage

import (
	"context"
	"fmt"
	"strings"

	"github.com/arixbit/headlane/internal/git"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Smart / Force Checkout, IntelliJ's dialog when a dirty tree
// blocks checkout: the conflicting files are named, and the user
// picks Smart Checkout (stash everything including untracked,
// check out, reapply with the index split — conflicts land in
// the merge tool and the stash entry is kept, named in the
// banner), Force Checkout (discard the local changes, behind a
// second confirm naming the files), or Cancel (nothing moves).
// Every checkout entry point routes here: Branches popup local
// and remote, New Branch with checkout, Log Checkout Revision.
// A checkout git can carry (dirty files identical on both sides)
// never sees this dialog.

func (a *App) attemptCheckout(target git.CheckoutTarget, status string) {
	if a.busy.Peek() || a.repo == nil {
		return
	}
	if a.opState.Peek() != "" {
		// Mid-merge/rebase checkout is refused outright; the
		// plain path surfaces that guard, no dialog.
		repo := a.repo
		a.runOp("Checking out "+target.Label(), writeTimeout,
			func(ctx context.Context) (opResult, error) {
				_, err := repo.CheckoutTargetNow(ctx, target)
				return opResult{}, err
			})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	conflicts, err := a.repo.CheckoutConflicts(ctx, target)
	cancel()
	if err == nil && len(conflicts) > 0 {
		a.smartTarget = target
		a.smartFiles.Set(conflicts)
		a.smartOpen.Set(true)
		return
	}
	// No blocking files (or the probe failed): plain checkout,
	// git's refusal verbatim if it still refuses.
	repo := a.repo
	a.runOp("Checking out "+target.Label(), writeTimeout,
		func(ctx context.Context) (opResult, error) {
			name, err := repo.CheckoutTargetNow(ctx, target)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: checkoutStatus(target, name, status),
				selectHead: true}, nil
		})
}

func checkoutStatus(target git.CheckoutTarget, name, status string) string {
	if status != "" {
		return status
	}
	switch target.Kind {
	case git.CheckoutRemoteBranch:
		return "Checked out " + name + " tracking " + target.Remote.Name
	case git.CheckoutRevision:
		return "Checked out " + name + " (detached HEAD)"
	case git.CheckoutNewBranch:
		return "Checked out new branch " + name
	default:
		return "Checked out " + name
	}
}

func (a *App) doSmartCheckout() {
	target := a.smartTarget
	a.smartOpen.Set(false)
	repo := a.repo
	a.runOp("Smart checkout "+target.Label(), writeTimeout,
		func(ctx context.Context) (opResult, error) {
			name, err := repo.SmartCheckout(ctx, target)
			if err != nil {
				// The checkout may have landed with conflicts
				// to resolve; select HEAD either way so the
				// merge tool context is right.
				return opResult{selectHead: name != ""}, err
			}
			return opResult{
				status:     checkoutStatus(target, name, "") + " (local changes restored)",
				selectHead: true,
			}, nil
		})
}

func (a *App) doForceCheckout() {
	target := a.smartTarget
	a.smartForceOpen.Set(false)
	a.smartOpen.Set(false)
	repo := a.repo
	a.runOp("Force checkout "+target.Label(), writeTimeout,
		func(ctx context.Context) (opResult, error) {
			name, err := repo.ForceCheckout(ctx, target)
			if err != nil {
				return opResult{}, err
			}
			return opResult{status: checkoutStatus(target, name, ""),
				selectHead: true}, nil
		})
}

func (a *App) smartCheckoutDialogs() {
	ui.Dialog(a.smartOpen, func(panel ui.Element) {
		panel.Style(s.Width(480))
		ui.Text("Checkout "+a.smartTarget.Label()).Style(
			s.FontSize(14), s.FontWeight(s.Bold))
		ui.Text(func() string {
			return fmt.Sprintf(
				"Local changes in %d file(s) would be overwritten by checkout:",
				len(a.smartFiles.Get()))
		}).Style(s.FontSize(12))
		ui.List(a.smartFiles, func(p string) string { return p },
			func(p string, _ ui.ListRow) {
				ui.Text(p).Style(s.FontSize(12), oneLine)
			}).RowHeight(22).Label("Conflicting files").
			Style(s.Height(110), s.Width(s.Fill))
		ui.Text("Smart Checkout stashes your changes (untracked included), "+
			"checks out, and reapplies them. If reapplying conflicts, the "+
			"conflicts open in the merge tool and the stash entry is kept.").
			Style(s.FontSize(11), muted)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.L("Force Checkout…")).Key("smart-force").
				Label("Force Checkout").
				OnClick(func() { a.smartForceOpen.Set(true) })
			ui.Box().Style(s.Grow(1))
			ui.Button(a.L("Cancel")).Key("smart-cancel").
				OnClick(func() { a.smartOpen.Set(false) })
			ui.PrimaryButton("Smart Checkout").Key("smart-checkout").
				OnClick(a.doSmartCheckout)
		})
	})
	ui.AlertDialog(a.smartForceOpen,
		func() string {
			return "Force checkout '" + a.smartTarget.Label() + "'?"
		},
		func() string {
			return "Local changes in these files will be discarded " +
				"and cannot be recovered:\n" +
				strings.Join(a.smartFiles.Get(), "\n")
		},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Force Checkout", Destructive: true,
			OnClick: a.doForceCheckout})
}
