package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Tag operations beyond CreateTag (logops.go, the Log's New Tag):
// list tags with their peeled commit, create with the full option
// set (annotated, signed, force), delete locally or on a remote,
// push one tag, and check out or merge a tag. Names typed by the
// user are validated before git runs so they can never be read as
// flags, remote operations name the explicit refs/tags/<name> ref
// so a same-named branch is never pushed or deleted by mistake,
// and destructive operations are the caller's confirmed choice —
// nothing here deletes or overwrites unasked, and a dirty tree
// that blocks a checkout is git's refusal verbatim.

// Tag is one refs/tags entry.
type Tag struct {
	Name string
	// Hash is the peeled commit the tag ultimately points at.
	Hash string
	// Object is the object the ref itself points at: the tag
	// object for an annotated tag, == Hash for a lightweight one.
	Object    string
	Annotated bool
	// Subject is the tag message subject for an annotated tag,
	// the target commit's subject for a lightweight one (what
	// `git tag -n` shows).
	Subject string
	// Tagger is "name <email>" for an annotated tag, "" for a
	// lightweight one.
	Tagger string
	// Date is the tagger date for an annotated tag, the target
	// commit's date for a lightweight one; zero when git reports
	// none. It is also the list's sort key (creatordate).
	Date time.Time
}

// Tags lists every tag, newest first by creatordate. A repository
// with no tags (or no commits) returns an empty list, not an error.
func (r *Repo) Tags(ctx context.Context) ([]Tag, error) {
	// The full refname, stripped here: refname:short turns a tag
	// sharing a branch's name into "tags/<name>", which is not
	// the tag's name. Fields are NUL-separated; none of them can
	// contain a newline (subjects are single-line by definition).
	out, err := r.runner.Run(ctx, r.Root, "for-each-ref",
		"--sort=-creatordate",
		"--format=%(refname)%00%(objectname)%00%(*objectname)%00"+
			"%(objecttype)%00%(contents:subject)%00%(taggername)%00"+
			"%(taggeremail)%00%(creatordate:unix)",
		"refs/tags/")
	if err != nil {
		return nil, err
	}
	var tags []Tag
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 8 {
			return nil, fmt.Errorf("git for-each-ref: malformed line %q", line)
		}
		tag := Tag{
			Name:      strings.TrimPrefix(f[0], "refs/tags/"),
			Object:    f[1],
			Hash:      f[2],
			Annotated: f[3] == "tag",
			Subject:   f[4],
		}
		if tag.Hash == "" {
			tag.Hash = tag.Object // lightweight: ref points at the commit
		}
		if f[5] != "" && f[6] != "" && f[6] != "<>" {
			tag.Tagger = f[5] + " " + f[6]
		} else if f[5] != "" {
			tag.Tagger = f[5]
		} else if f[6] != "<>" {
			tag.Tagger = f[6]
		}
		if f[7] != "" {
			unix, err := strconv.ParseInt(f[7], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("git for-each-ref: bad creatordate %q", f[7])
			}
			if unix != 0 {
				tag.Date = time.Unix(unix, 0)
			}
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

// TagOptions is CreateTagWithOptions' option set.
type TagOptions struct {
	// Message makes the tag annotated; empty (and no Sign) makes
	// it lightweight.
	Message string
	// Sign makes a signed annotated tag (git tag -s). Git
	// requires a message for a signed tag, so Message must be
	// non-empty; the signing key and program are the user's own
	// git configuration, and a signing failure is git's error
	// verbatim.
	Sign bool
	// SigningKey selects the key (git tag -u <key>, which
	// implies a signed annotated tag, so Message is required
	// as with Sign). "" means user.signingkey from git config.
	SigningKey string
	// Force replaces an existing tag of the same name (-f). The
	// caller confirms first: the old tag object is gone locally,
	// and a remote that already has the tag will reject the new
	// one until it is force-pushed or deleted there.
	Force bool
}

// CreateTagWithOptions tags hash with opts — the full form of
// CreateTag, which stays as the Log dialog's simple version. Name
// validation matches CreateTag's; an existing name without Force
// is git's error verbatim.
func (r *Repo) CreateTagWithOptions(ctx context.Context, name, hash string, opts TagOptions) error {
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	if err := validHash(hash); err != nil {
		return err
	}
	hasMessage := strings.TrimSpace(opts.Message) != ""
	if (opts.Sign || strings.TrimSpace(opts.SigningKey) != "") && !hasMessage {
		return errors.New("a signed tag requires a message")
	}
	if err := validSigningKey(opts.SigningKey); err != nil {
		return err
	}
	args := []string{"tag"}
	switch {
	case strings.TrimSpace(opts.SigningKey) != "":
		args = append(args, "-u", strings.TrimSpace(opts.SigningKey))
	case opts.Sign:
		args = append(args, "-s")
	case hasMessage:
		args = append(args, "-a")
	}
	if opts.Force {
		args = append(args, "-f")
	}
	if hasMessage {
		args = append(args, "-m", opts.Message)
	}
	args = append(args, name, hash)
	_, err = r.runner.Run(ctx, r.Root, args...)
	return err
}

// DeleteTag deletes the local tag. The caller confirms first; a
// tag that does not exist is git's error verbatim. Deleting the
// tag on a remote is DeleteRemoteTag, a separate visible act.
func (r *Repo) DeleteTag(ctx context.Context, name string) error {
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, r.Root, "tag", "-d", "--", name)
	return err
}

// DeleteRemoteTag deletes the tag on remote
// (git push <remote> --delete refs/tags/<name>). The explicit ref
// means a same-named branch on the remote is never touched. The
// caller confirms first: the tag is gone from the remote for
// everyone. The local tag is untouched.
func (r *Repo) DeleteRemoteTag(ctx context.Context, remote, name string) error {
	if err := validRemoteName(remote); err != nil {
		return err
	}
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, r.Root,
		"push", remote, "--delete", "refs/tags/"+name)
	return err
}

// PushTag pushes exactly this one tag to remote
// (git push <remote> refs/tags/<name>) — no branch, no other
// tags, whatever push.default or follow-tags would have done. A
// remote tag of the same name pointing elsewhere is git's
// rejection verbatim; nothing is forced.
func (r *Repo) PushTag(ctx context.Context, remote, name string) error {
	if err := validRemoteName(remote); err != nil {
		return err
	}
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, r.Root, "push", remote, "refs/tags/"+name)
	return err
}

// CheckoutTag checks out the tag, detaching HEAD at its commit.
// Local changes are carried over when git can and refused
// verbatim when it cannot; nothing is stashed or discarded. It
// refuses while a merge/rebase/cherry-pick/revert is in progress,
// like CheckoutRevision.
func (r *Repo) CheckoutTag(ctx context.Context, name string) error {
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	if err := r.guardNoOperation(ctx, "check out a tag"); err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"switch", "--detach", "refs/tags/"+name); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// MergeTag merges the tag into the current branch with the
// default merge message (--no-edit: no editor nobody can see),
// like MergeBranch. A conflict returns git's error and leaves the
// merge in progress — conflicts visible in Status, abortable via
// AbortOperation, never auto-aborted.
func (r *Repo) MergeTag(ctx context.Context, name string) error {
	name, err := validTagName(ctx, r, name)
	if err != nil {
		return err
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"merge", "--no-edit", "refs/tags/"+name); err != nil {
		r.refreshHead(ctx)
		return err
	}
	r.refreshHead(ctx)
	return nil
}

// validTagName checks a tag name the way CreateTag does — trimmed,
// non-empty, never flag-shaped, and a valid refs/tags/<name> ref —
// returning the trimmed name to use. Existence (or not) is git's
// to report verbatim in the operation itself.
func validTagName(ctx context.Context, r *Repo, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("tag name is empty")
	}
	if strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("tag name cannot start with '-': %q", name)
	}
	if _, err := r.runner.Run(ctx, r.Root,
		"check-ref-format", "refs/tags/"+name); err != nil {
		return "", err
	}
	return name, nil
}
