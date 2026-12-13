package git

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// Batch 7 guards: the bounded reads batch 6's hardening audit
// left recorded. State files Headlane itself writes (changelist
// grouping, shelf metadata) are small JSON; a file far past its
// cap is corrupt or hostile, and must be refused by size before
// it is loaded whole — the same size-first rule FileAt and
// ShelfPatch already apply to content. Caps are generous against
// any real state: 4 MiB of changelists is tens of thousands of
// assignments, 1 MiB of shelf meta is thousands of files.
const (
	maxChangelistBytes = 4 << 20
	maxShelfMetaBytes  = 1 << 20
)

// maxShelfFileDiffBytes caps one file's shelf-diff preview, the
// same 4 MiB the text-diff guard (maxDiffBytes) applies
// elsewhere. A shelf patch may legitimately be larger (ShelfPatch
// previews up to MaxFileContentBytes), but a single file's
// section poured into a dialog is not: past the cap the preview
// is truncated with a marker, never silently cut.
const maxShelfFileDiffBytes = maxDiffBytes

// readFileCapped reads path whole, refusing anything over limit
// bytes with ErrFileTooLarge. The read itself is bounded
// (limit+1 bytes at most), so an oversize file is never loaded
// to discover it is oversize. Open/read errors pass through
// unwrapped so callers keep their errors.Is checks (ErrNotExist
// above all); callers add the path/context to the size error.
func readFileCapped(path string, limit int64) ([]byte, error) {
	data, truncated, err := readFilePrefix(path, limit)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, fmt.Errorf("exceeds the %d-byte guard: %w", limit, ErrFileTooLarge)
	}
	return data, nil
}

// readFilePrefix reads at most limit bytes of path, reporting
// whether the file held more. For previews that truncate with a
// marker instead of refusing (ShelfFileDiff's untracked copy),
// reading past what can be shown is waste.
func readFilePrefix(path string, limit int64) (data []byte, truncated bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

// capShelfFileDiff truncates a shelf-diff preview to
// maxShelfFileDiffBytes, cutting at the last line boundary
// inside the cap when there is one (a single huge line is cut
// mid-line rather than dropped whole) and appending a marker
// that says the preview was truncated. A diff at or under the
// cap returns unchanged.
func capShelfFileDiff(diff string) string {
	if len(diff) <= maxShelfFileDiffBytes {
		return diff
	}
	cut := diff[:maxShelfFileDiffBytes]
	if i := strings.LastIndexByte(cut, '\n'); i >= 0 {
		cut = cut[:i+1]
	}
	return cut + fmt.Sprintf(
		"[Headlane: preview truncated at %d bytes — the full diff is larger]\n",
		maxShelfFileDiffBytes)
}
