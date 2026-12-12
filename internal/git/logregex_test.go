package git

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Regex and case-sensitive variants of SearchLog, over the same
// searchRepo history as logpage_test.go:
//
//	c1 Alice "initial import" body "the needle in body"
//	c2 bob   "fix parser"
//	c3 Alice "parser cleanup" body "more Needle work" (main)
//	c4 Carol "feature work needle" (feature, parent c2)

func TestSearchLogRegex(t *testing.T) {
	_, repo, hash := searchRepo(t)
	ctx := context.Background()
	search := func(q LogQuery) []Commit {
		t.Helper()
		commits, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatalf("SearchLog(%+v): %v", q, err)
		}
		return commits
	}

	// The dot is a wildcard now (fixed-string mode matches
	// nothing for this text).
	if got := search(LogQuery{Text: "pars.r", Regex: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c2"]}) {
		t.Fatalf("regex pars.r = %v", logSubjects(got))
	}
	// Anchors and alternation against the message.
	if got := search(LogQuery{Text: "^(fix|parser)", Regex: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c2"]}) {
		t.Fatalf("regex ^(fix|parser) = %v", logSubjects(got))
	}
	// Case-insensitive by default, body included.
	if got := search(LogQuery{Text: "NEEDLE", Regex: true}); !equalStrings(
		logHashes(got), []string{hash["c4"], hash["c3"], hash["c1"]}) {
		t.Fatalf("regex NEEDLE = %v", logSubjects(got))
	}
	// The author pattern matches the whole "Name <email>"
	// header: anchored on the name, and able to reach the email
	// (fixed-string mode never matches the email).
	if got := search(LogQuery{Text: "^ali", Regex: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("regex ^ali = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^Alice <alice@example\\.com>", Regex: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("regex author header = %v", logSubjects(got))
	}

	// Invalid regex: a clear error naming the pattern, before
	// any query runs.
	if _, err := repo.SearchLog(ctx, LogQuery{Text: "[unclosed", Regex: true}); err == nil ||
		!strings.Contains(err.Error(), "[unclosed") {
		t.Fatalf("invalid regex err = %v, want naming the pattern", err)
	}
	// The same text is a harmless fixed string without Regex.
	if got := search(LogQuery{Text: "[unclosed"}); len(got) != 0 {
		t.Fatalf("fixed [unclosed = %v, want none", logSubjects(got))
	}

	// Plain hex still resolves as a hash prefix in regex mode;
	// a pattern built from hex digits does not.
	if got := search(LogQuery{Text: hash["c2"][:8], Regex: true}); len(got) != 1 ||
		got[0].Hash != hash["c2"] {
		t.Fatalf("regex hash prefix = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^" + hash["c2"][:8] + "$", Regex: true}); len(got) != 0 {
		t.Fatalf("regex anchored hash = %v, want none", logSubjects(got))
	}

	// Filters still combine: branch, since, and the exact author
	// filter (the regex author field is filtered in Go, so a
	// pattern matching Alice's header matches her commits under
	// Author=Alice and none under Author=bob).
	if got := search(LogQuery{Text: "pars.r", Regex: true, Branch: "feature"}); !equalStrings(
		logHashes(got), []string{hash["c2"]}) {
		t.Fatalf("regex pars.r+feature = %v", logSubjects(got))
	}
	if got := search(LogQuery{
		Text: "needle", Regex: true,
		Since: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC),
	}); !equalStrings(logHashes(got), []string{hash["c4"]}) {
		t.Fatalf("regex needle+since = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^Alice", Regex: true, Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("regex ^Alice+Author Alice = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^Alice", Regex: true, Author: "bob"}); len(got) != 0 {
		t.Fatalf("regex ^Alice+Author bob = %v, want none", logSubjects(got))
	}
	if got := search(LogQuery{Text: "pars.r", Regex: true, Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"]}) {
		t.Fatalf("regex pars.r+Author Alice = %v", logSubjects(got))
	}
}

func TestSearchLogCaseSensitive(t *testing.T) {
	_, repo, hash := searchRepo(t)
	ctx := context.Background()
	search := func(q LogQuery) []Commit {
		t.Helper()
		commits, err := repo.SearchLog(ctx, q)
		if err != nil {
			t.Fatalf("SearchLog(%+v): %v", q, err)
		}
		return commits
	}

	// Fixed string, case-sensitive: only c3's body has "Needle"
	// capitalised; c4 and c1 have lowercase "needle".
	if got := search(LogQuery{Text: "Needle", CaseSensitive: true}); !equalStrings(
		logHashes(got), []string{hash["c3"]}) {
		t.Fatalf("case Needle = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "needle", CaseSensitive: true}); !equalStrings(
		logHashes(got), []string{hash["c4"], hash["c1"]}) {
		t.Fatalf("case needle = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "NEEDLE", CaseSensitive: true}); len(got) != 0 {
		t.Fatalf("case NEEDLE = %v, want none", logSubjects(got))
	}
	// Author name substring is case-sensitive too.
	if got := search(LogQuery{Text: "Ali", CaseSensitive: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("case Ali = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "ali", CaseSensitive: true}); len(got) != 0 {
		t.Fatalf("case ali = %v, want none", logSubjects(got))
	}
	// The Author-filter shortcut respects case: "ali" does not
	// decide Alice's commits in case-sensitive mode, "Ali" does.
	if got := search(LogQuery{Text: "Ali", CaseSensitive: true, Author: "Alice"}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("case Ali+Author Alice = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "ali", CaseSensitive: true, Author: "Alice"}); len(got) != 0 {
		t.Fatalf("case ali+Author Alice = %v, want none", logSubjects(got))
	}

	// Regex + case-sensitive.
	if got := search(LogQuery{Text: "Needle", Regex: true, CaseSensitive: true}); !equalStrings(
		logHashes(got), []string{hash["c3"]}) {
		t.Fatalf("regex case Needle = %v", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^ali", Regex: true, CaseSensitive: true}); len(got) != 0 {
		t.Fatalf("regex case ^ali = %v, want none", logSubjects(got))
	}
	if got := search(LogQuery{Text: "^Ali", Regex: true, CaseSensitive: true}); !equalStrings(
		logHashes(got), []string{hash["c3"], hash["c1"]}) {
		t.Fatalf("regex case ^Ali = %v", logSubjects(got))
	}

	// Hash prefixes stay case-insensitive.
	if got := search(LogQuery{
		Text: strings.ToUpper(hash["c2"][:8]), CaseSensitive: true,
	}); len(got) != 1 || got[0].Hash != hash["c2"] {
		t.Fatalf("case hash prefix = %v", logSubjects(got))
	}
}
