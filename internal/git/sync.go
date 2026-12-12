package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Push/Update/Fetch, Rebased/IntelliJ semantics over real git: the
// Push dialog chooses remote and target branch explicitly (setting
// an upstream is a visible choice, never silent), force is only
// --force-with-lease and only when the caller asked for it, Update
// is merge or rebase as chosen, and Fetch only updates
// remote-tracking refs. Nothing here discards local work: a
// rejected push, a dirty tree that blocks an update, and a
// conflicting merge/rebase all come back as git's own error with
// the tree left as git left it.

// Remote is one configured remote.
type Remote struct {
	Name string
	URL  string // fetch URL
}

// Remotes lists configured remotes in git's order.
func (r *Repo) Remotes(ctx context.Context) ([]Remote, error) {
	out, err := r.runner.Run(ctx, r.Root, "remote")
	if err != nil {
		return nil, err
	}
	var remotes []Remote
	for _, name := range strings.Fields(string(out)) {
		remote := Remote{Name: name}
		if url, err := r.runner.Run(ctx, r.Root, "remote", "get-url", name); err == nil {
			remote.URL = strings.TrimSpace(string(url))
		}
		remotes = append(remotes, remote)
	}
	return remotes, nil
}

// PushInfo is what the Push dialog opens with: the current branch,
// its upstream if any, the remotes to choose from, and the default
// target — the upstream when there is one, otherwise origin (or the
// first remote) and the current branch's own name, which is what
// IntelliJ proposes for a branch that has never been pushed.
type PushInfo struct {
	Branch         string // current branch, "" when detached/unborn
	Head           string
	Remotes        []Remote
	Upstream       string // "origin/main", "" when none configured
	UpstreamRemote string
	UpstreamBranch string
	DefaultRemote  string // "" when there are no remotes
	DefaultBranch  string
}

// HasUpstream reports whether an upstream is configured (its ref may
// still be gone; the dialog's ahead list says what exists).
func (p PushInfo) HasUpstream() bool { return p.Upstream != "" }

func (r *Repo) PushInfo(ctx context.Context) (PushInfo, error) {
	r.refreshHead(ctx)
	info := PushInfo{Branch: r.Branch, Head: r.Head, DefaultBranch: r.Branch}
	remotes, err := r.Remotes(ctx)
	if err != nil {
		return info, err
	}
	info.Remotes = remotes
	if r.Branch != "" {
		// branch.<name>.remote/.merge is the upstream as configured,
		// unambiguous even when the branch name contains slashes —
		// unlike splitting "origin/feature/x" by eye.
		remote, remoteErr := r.runner.Run(ctx, r.Root,
			"config", "--get", "branch."+r.Branch+".remote")
		merge, mergeErr := r.runner.Run(ctx, r.Root,
			"config", "--get", "branch."+r.Branch+".merge")
		if remoteErr == nil && mergeErr == nil {
			info.UpstreamRemote = strings.TrimSpace(string(remote))
			info.UpstreamBranch = strings.TrimPrefix(
				strings.TrimSpace(string(merge)), "refs/heads/")
			if info.UpstreamRemote != "" && info.UpstreamBranch != "" {
				info.Upstream = info.UpstreamRemote + "/" + info.UpstreamBranch
				info.DefaultRemote = info.UpstreamRemote
				info.DefaultBranch = info.UpstreamBranch
			}
		}
	}
	if info.DefaultRemote == "" && len(remotes) > 0 {
		info.DefaultRemote = remotes[0].Name
		for _, remote := range remotes {
			if remote.Name == "origin" {
				info.DefaultRemote = "origin"
			}
		}
	}
	return info, nil
}

// PushTags is the Push dialog's Push Tags choice, IntelliJ's three:
// none, all (--tags), or current branch (--follow-tags).
type PushTags string

const (
	PushTagsNone    PushTags = "none"
	PushTagsAll     PushTags = "all"
	PushTagsCurrent PushTags = "current"
)

// PushTarget is one confirmed Push dialog: where the current branch
// goes, and the explicit options chosen with it.
type PushTarget struct {
	Remote string
	Branch string // target branch on the remote
	// SetUpstream records Remote/Branch as the current branch's
	// upstream (-u). The dialog shows this choice; it is never
	// implied by pushing somewhere new.
	SetUpstream bool
	// ForceWithLease is IntelliJ's Force Push: --force-with-lease,
	// never a bare --force, and only from its own explicit choice.
	ForceWithLease bool
	Tags           PushTags
}

// ErrNoBranch guards pushing/updating without a current branch.
var ErrNoBranch = errors.New("no current branch (detached HEAD or no commits yet)")

// PushTo pushes the current branch to target. The remote must be a
// configured remote and the target a valid branch name, checked
// before git runs so a typed name can never be read as a flag or a
// refspec of its own. A rejection is git's error verbatim; the
// local branch and its upstream config are left as they were
// (git only records the upstream after a successful push).
func (r *Repo) PushTo(ctx context.Context, target PushTarget) error {
	r.refreshHead(ctx)
	if r.Branch == "" || r.Head == "" {
		return ErrNoBranch
	}
	remotes, err := r.Remotes(ctx)
	if err != nil {
		return err
	}
	known := false
	for _, remote := range remotes {
		if remote.Name == target.Remote {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("no such remote %q", target.Remote)
	}
	if err := validTargetBranch(ctx, r, target.Branch); err != nil {
		return err
	}
	args := []string{"push"}
	if target.SetUpstream {
		args = append(args, "--set-upstream")
	}
	if target.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	switch target.Tags {
	case PushTagsAll:
		args = append(args, "--tags")
	case PushTagsCurrent:
		args = append(args, "--follow-tags")
	case PushTagsNone, "":
	default:
		return fmt.Errorf("unknown push-tags option %q", target.Tags)
	}
	// An explicit refspec: exactly the current branch, exactly the
	// chosen target, whatever push.default says.
	args = append(args, target.Remote,
		"refs/heads/"+r.Branch+":refs/heads/"+target.Branch)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

// validTargetBranch checks a typed target branch name.
// check-ref-format alone accepts "-f" as a ref component, and a
// branch named like a flag is a trap for every later command, so a
// leading dash is refused here even though git would allow it.
func validTargetBranch(ctx context.Context, r *Repo, branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid target branch %q", branch)
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"check-ref-format", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("invalid target branch %q", branch)
	}
	return nil
}

// PushPreview is the Push dialog's commit list for one target.
type PushPreview struct {
	// Commits are what the push would send, newest first.
	Commits []Commit
	// TargetExists is whether the remote-tracking ref for the
	// target is known locally (as of the last fetch).
	TargetExists bool
	// Behind is how many commits the known target has that HEAD
	// does not: >0 means a plain push will likely be rejected.
	Behind int
}

// PreviewPush lists the commits a push to remote/branch would send.
// When the target is known locally that is HEAD minus the target;
// for a new target branch it is HEAD minus everything already on
// that remote — the commits the remote has never seen. Local only;
// it never contacts the remote, so the dialog opens instantly and
// a stale picture is labelled by the fetch state, not hidden.
func (r *Repo) PreviewPush(ctx context.Context, remote, branch string) (PushPreview, error) {
	r.refreshHead(ctx)
	var preview PushPreview
	if r.Head == "" {
		return preview, nil
	}
	if err := validTargetBranch(ctx, r, branch); err != nil {
		return preview, err
	}
	remotes, err := r.Remotes(ctx)
	if err != nil {
		return preview, err
	}
	known := false
	for _, configured := range remotes {
		if configured.Name == remote {
			known = true
		}
	}
	if !known {
		return preview, fmt.Errorf("no such remote %q", remote)
	}
	tracking := "refs/remotes/" + remote + "/" + branch
	var args []string
	if _, err := r.runner.Run(ctx, r.Root,
		"show-ref", "--verify", "--quiet", tracking); err == nil {
		preview.TargetExists = true
		args = []string{"log", "--topo-order", tracking + "..HEAD", logFormat}
		out, err := r.runner.Run(ctx, r.Root,
			"rev-list", "--count", "HEAD.."+tracking)
		if err != nil {
			return preview, err
		}
		if preview.Behind, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
			return preview, fmt.Errorf("git rev-list: bad behind count %q", out)
		}
	} else {
		args = []string{"log", "--topo-order", "HEAD",
			"--not", "--remotes=" + remote, logFormat}
	}
	out, err := r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return preview, err
	}
	preview.Commits, err = ParseLog(out)
	return preview, err
}

// UpdateMethod is the Update Project dialog's choice.
type UpdateMethod string

const (
	UpdateMerge  UpdateMethod = "merge"
	UpdateRebase UpdateMethod = "rebase"
)

// PullWith updates the current branch from its upstream by the
// chosen method: merge (pull --no-rebase --no-edit) or rebase
// (pull --rebase, editor pinned like RebaseOnto). Local changes are
// never stashed or discarded behind the user's back: if the update
// would overwrite them git refuses and its error returns; a
// conflict leaves the merge/rebase in progress for the
// Continue/Abort flow.
func (r *Repo) PullWith(ctx context.Context, method UpdateMethod) error {
	var args []string
	switch method {
	case UpdateMerge:
		args = []string{"pull", "--no-rebase", "--no-edit"}
	case UpdateRebase:
		args = []string{"-c", "core.editor=true", "pull", "--rebase"}
	default:
		return fmt.Errorf("unknown update method %q", method)
	}
	if _, err := r.runner.Run(ctx, r.Root, args...); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// Fetch updates every remote's remote-tracking refs, IntelliJ's
// Fetch. It touches no local branch and no working tree; the Log,
// Branches popup and ahead/behind counts are current afterwards.
// No --prune: deleting remote-tracking refs is left to the user's
// own git configuration, not assumed.
func (r *Repo) Fetch(ctx context.Context) error {
	_, err := r.runner.Run(ctx, r.Root, "fetch", "--all")
	return err
}
