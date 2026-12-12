package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Reflog: where HEAD and each branch have been — the recovery
// map behind IntelliJ's reflog view. Read-only here; recovering
// is a checkout/reset the user picks from an entry, through the
// operations that already exist.

// ReflogEntry is one reflog record, newest first in Reflog.
type ReflogEntry struct {
	// Ref is the reflog read ("HEAD" or a branch name).
	Ref string
	// Selector is the entry's selector ("HEAD@{0}", "main@{2}").
	Selector string
	Hash     string
	Short    string
	// Subject is the commit's subject line.
	Subject string
	// Action is what moved the ref, from the reflog message:
	// "commit", "commit (amend)", "reset", "checkout", …
	Action string
	// Date is when the reflog entry was written.
	Date time.Time
}

// validReflogRef accepts "HEAD" or a branch name. Anything with
// spaces, "..", a leading '-' or selector syntax is refused
// before it can reach argv as something other than a ref.
func validReflogRef(ref string) error {
	if ref == "HEAD" {
		return nil
	}
	if ref == "" || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") ||
		strings.Contains(ref, "@{") || strings.HasPrefix(ref, "/") ||
		strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".lock") {
		return fmt.Errorf("reflog: %q is not HEAD or a branch name", ref)
	}
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '.' || r == '_' || r == '-' || r == '/') {
			return fmt.Errorf("reflog: %q is not HEAD or a branch name", ref)
		}
	}
	return nil
}

// Reflog returns up to limit entries of ref's reflog ("HEAD" or
// a branch name), newest first. limit <= 0 means all entries. A
// ref with no reflog — unknown branch, or reflogging off — is an
// empty list, not an error.
func (r *Repo) Reflog(ctx context.Context, ref string, limit int) ([]ReflogEntry, error) {
	if err := validReflogRef(ref); err != nil {
		return nil, err
	}
	// Missing reflog file = empty. Checking the file first keeps
	// "unknown revision" git errors from masquerading as a
	// failure for what is simply no history.
	logPath := "logs/HEAD"
	if ref != "HEAD" {
		logPath = "logs/refs/heads/" + ref
	}
	out, err := r.runner.Run(ctx, r.Root, "rev-parse", "--git-path", logPath)
	if err != nil {
		return nil, err
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	if _, err := os.Stat(p); err != nil {
		return nil, nil
	}

	args := []string{"log", "-g", "--format=%H%x00%h%x00%gd%x00%gs%x00%s%x1e"}
	if limit > 0 {
		args = append(args, "-n", fmt.Sprint(limit))
	}
	args = append(args, ref)
	out, err = r.runner.Run(ctx, r.Root, args...)
	if err != nil {
		return nil, err
	}
	var entries []ReflogEntry
	for _, record := range strings.Split(string(out), "\x1e") {
		record = strings.Trim(record, "\n")
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if len(fields) != 5 {
			return nil, fmt.Errorf("git log -g: malformed record %q", record)
		}
		action := fields[3]
		if before, _, ok := strings.Cut(action, ": "); ok {
			action = before
		}
		entries = append(entries, ReflogEntry{
			Ref: ref, Selector: fields[2], Hash: fields[0],
			Short: fields[1], Subject: fields[4], Action: action,
		})
	}

	// Entry dates need a second pass: %gd is the index selector
	// by default and the date form under --date, never both.
	// Zip by position, verifying the hash still matches.
	dateArgs := []string{"log", "-g", "--date=iso-strict", "--format=%H%x00%gD%x1e"}
	if limit > 0 {
		dateArgs = append(dateArgs, "-n", fmt.Sprint(limit))
	}
	dateArgs = append(dateArgs, ref)
	if dateOut, err := r.runner.Run(ctx, r.Root, dateArgs...); err == nil {
		i := 0
		for _, record := range strings.Split(string(dateOut), "\x1e") {
			record = strings.Trim(record, "\n")
			if record == "" || i >= len(entries) {
				continue
			}
			fields := strings.Split(record, "\x00")
			if len(fields) == 2 && fields[0] == entries[i].Hash {
				if _, inside, ok := strings.Cut(fields[1], "@{"); ok {
					if date, err := time.Parse(time.RFC3339, strings.TrimSuffix(inside, "}")); err == nil {
						entries[i].Date = date
					}
				}
			}
			i++
		}
	}
	return entries, nil
}

// ReflogExpiry is the human line for how long reflog entries
// live before git gc expires them: the configured
// gc.reflogExpire / gc.reflogExpireUnreachable values verbatim,
// or git's defaults (90 days, 30 for unreachable). Never errors;
// unreadable config reads as the defaults.
func (r *Repo) ReflogExpiry(ctx context.Context) string {
	expire := r.configValue(ctx, "gc.reflogExpire")
	unreachable := r.configValue(ctx, "gc.reflogExpireUnreachable")
	if expire == "" && unreachable == "" {
		return "Reflog entries expire after 90 days, unreachable entries after 30 days (git defaults)."
	}
	if expire == "" {
		expire = "90 days (default)"
	}
	if unreachable == "" {
		unreachable = "30 days (default)"
	}
	return fmt.Sprintf("Reflog entries expire after %s, unreachable entries after %s (gc.reflogExpire / gc.reflogExpireUnreachable).",
		expire, unreachable)
}

// configValue reads one config key, "" when unset or unreadable.
func (r *Repo) configValue(ctx context.Context, key string) string {
	out, err := r.runner.Run(ctx, r.Root, "config", "--get", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
