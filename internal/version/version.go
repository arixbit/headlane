// Package version is Headlane's single version source.
//
// Version is the release version. The default below is what a
// plain `go run`/`go build` reports; release builds override it
// with -ldflags (scripts/release.sh passes the same value to
// `mygo build -version`, which stamps the bundle/installer
// metadata, and to MYGO_LDFLAGS for this variable, so the About
// dialog, --version and the package metadata cannot disagree).
// mygo.json carries the same default for `mygo build` without
// -version; scripts/release.sh checks the two match when no
// explicit version is given.
//
// Commit is the short commit the release was built from, empty
// for development builds.
package version

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is overridden at release time via
// -X github.com/arixbit/headlane/internal/version.Version=<x.y.z>.
var Version = "0.1.0"

// Commit is overridden the same way; "" in development builds.
var Commit = ""

// String is the human version line: "0.1.0" or "0.1.0 (abc1234)".
func String() string {
	if Commit != "" {
		return Version + " (" + Commit + ")"
	}
	return Version
}

// Parse splits a version into numeric core parts and a
// pre-release suffix. A leading "v" and build metadata ("+…")
// are accepted and ignored for ordering, as in semver. Missing
// core parts count as 0 ("1.2" == "1.2.0").
func Parse(v string) (core [3]int, pre string, err error) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
		if pre == "" {
			return core, "", fmt.Errorf("version %q: empty pre-release", v)
		}
	}
	if s == "" {
		return core, "", fmt.Errorf("version %q: empty", v)
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return core, "", fmt.Errorf("version %q: too many parts", v)
	}
	for i, p := range parts {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n < 0 {
			return core, "", fmt.Errorf("version %q: bad part %q", v, p)
		}
		core[i] = n
	}
	return core, pre, nil
}

// Compare orders two versions semver-style: -1, 0 or +1. A
// release outranks its pre-releases ("1.0.0" > "1.0.0-beta.1");
// pre-release identifiers compare dot by dot, numeric ones
// numerically and below alphanumeric ones. Unparseable input
// compares below parseable input, and equal to other
// unparseable input — the update check treats that as "no
// update", never as a reason to nag.
func Compare(a, b string) int {
	ca, pa, ea := Parse(a)
	cb, pb, eb := Parse(b)
	switch {
	case ea != nil && eb != nil:
		return 0
	case ea != nil:
		return -1
	case eb != nil:
		return 1
	}
	for i := range ca {
		if ca[i] != cb[i] {
			if ca[i] < cb[i] {
				return -1
			}
			return 1
		}
	}
	return comparePre(pa, pb)
}

func comparePre(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" { // release > pre-release
		return 1
	}
	if b == "" {
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		an, aErr := strconv.Atoi(as[i])
		bn, bErr := strconv.Atoi(bs[i])
		switch {
		case aErr == nil && bErr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aErr == nil: // numeric < alphanumeric
			return -1
		case bErr == nil:
			return 1
		case as[i] < bs[i]:
			return -1
		default:
			return 1
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	}
	return 0
}

// IsNewer reports whether candidate is a strictly newer version
// than current.
func IsNewer(candidate, current string) bool {
	return Compare(candidate, current) > 0
}
