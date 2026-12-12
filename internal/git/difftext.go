package git

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode"
)

// WhitespaceMode is how a diff treats whitespace, IntelliJ's
// "Ignore whitespace" options with git's semantics: IgnoreAll is
// -w (whitespace changes are not changes), IgnoreBlank is -b
// (blank-line changes are not changes).
type WhitespaceMode int

const (
	WhitespaceNone WhitespaceMode = iota
	WhitespaceIgnoreAll
	WhitespaceIgnoreBlank
)

// Label names the mode for the UI, with the git flag it mirrors.
func (m WhitespaceMode) Label() string {
	switch m {
	case WhitespaceIgnoreAll:
		return "Ignore whitespace (-w)"
	case WhitespaceIgnoreBlank:
		return "Ignore blank lines (-b)"
	default:
		return "Show whitespace"
	}
}

// NormalizeDiffPair rewrites old/new so a plain line diff of the
// result shows exactly the changes git -w / -b would show, while
// keeping the original text of every line that is a real change.
// Lines that match under the mode are made identical (the new
// side's spelling wins, so a pure reindent disappears); blank
// lines that only exist on one side are dropped under -b. The
// result is for display only — patches must never be built from
// it, because line numbers no longer describe the real file.
//
// Alignment is an LCS over mode-normalized line keys. Very large
// inputs fall back to per-line normalization (display text is
// whitespace-collapsed, which the UI labels) rather than an
// O(n·m) table.
func NormalizeDiffPair(oldText, newText string, mode WhitespaceMode) (string, string) {
	if mode == WhitespaceNone {
		return oldText, newText
	}
	oldLines := diffLines(oldText)
	newLines := diffLines(newText)
	if len(oldLines)*len(newLines) > 4_000_000 {
		return normalizeLines(oldLines, mode), normalizeLines(newLines, mode)
	}
	key := func(line string) string {
		if mode == WhitespaceIgnoreBlank {
			if strings.TrimSpace(line) == "" {
				return "\x00blank"
			}
			return line
		}
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, line)
	}
	// LCS lengths, one row at a time from the end, keeping the
	// full table for the walk (bounded by the cap above).
	n, m := len(oldLines), len(newLines)
	dp := make([][]int32, n+1)
	for i := range dp {
		dp[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		ki := key(oldLines[i])
		for j := m - 1; j >= 0; j-- {
			if ki == key(newLines[j]) {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var oldOut, newOut []string
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case key(oldLines[i]) == key(newLines[j]):
			// Matched under the mode: show the new spelling on
			// both sides so the pair reads as unchanged.
			oldOut = append(oldOut, newLines[j])
			newOut = append(newOut, newLines[j])
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			if !(mode == WhitespaceIgnoreBlank && strings.TrimSpace(oldLines[i]) == "") {
				oldOut = append(oldOut, oldLines[i])
			}
			i++
		default:
			if !(mode == WhitespaceIgnoreBlank && strings.TrimSpace(newLines[j]) == "") {
				newOut = append(newOut, newLines[j])
			}
			j++
		}
	}
	for ; i < n; i++ {
		if !(mode == WhitespaceIgnoreBlank && strings.TrimSpace(oldLines[i]) == "") {
			oldOut = append(oldOut, oldLines[i])
		}
	}
	for ; j < m; j++ {
		if !(mode == WhitespaceIgnoreBlank && strings.TrimSpace(newLines[j]) == "") {
			newOut = append(newOut, newLines[j])
		}
	}
	return joinLines(oldOut, oldText), joinLines(newOut, newText)
}

func diffLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func joinLines(lines []string, original string) string {
	if len(lines) == 0 {
		return ""
	}
	out := strings.Join(lines, "\n")
	if strings.HasSuffix(original, "\n") {
		out += "\n"
	}
	return out
}

// normalizeLines is the large-input fallback: each line reduced
// to its comparison key (-w) or blank lines removed (-b).
func normalizeLines(lines []string, mode WhitespaceMode) string {
	var out []string
	for _, line := range lines {
		if mode == WhitespaceIgnoreBlank {
			if strings.TrimSpace(line) != "" {
				out = append(out, line)
			}
			continue
		}
		out = append(out, strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, line))
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// ImageInfo describes a decodable raster image side of a diff.
type ImageInfo struct {
	Format string // "png", "jpeg", "gif"
	Width  int
	Height int
	Bytes  int
}

// DetectImage reports whether data is a PNG/JPEG/GIF image (the
// formats MyGo's DecodeBitmap renders) and its dimensions. SVG is
// text and diffs as text, as in IntelliJ. WebP/BMP are not
// decodable by the UI and stay binary placeholders — honestly,
// not silently.
func DetectImage(data []byte) (ImageInfo, bool) {
	if len(data) == 0 {
		return ImageInfo{}, false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return ImageInfo{}, false
	}
	switch format {
	case "png", "jpeg", "gif":
		return ImageInfo{Format: format, Width: cfg.Width, Height: cfg.Height, Bytes: len(data)}, true
	}
	return ImageInfo{}, false
}

// IsImagePath reports whether a path names a raster image by
// extension — used only to decide whether to try DetectImage on
// binary content, never as proof on its own.
func IsImagePath(path string) bool {
	lower := strings.ToLower(path)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".tif", ".tiff"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}
