package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Downloading a release asset, verify-only: the file lands in a
// directory the user can see (Downloads), its SHA-256 is checked
// against the release's SHA256SUMS (or an expected digest), and
// nothing is installed, extracted, or executed — Headlane is
// unsigned/ad-hoc, so installing stays the user's own click
// through Gatekeeper/SmartScreen, exactly as the first install.

// MaxDownloadBytes caps one asset download (256 MiB — far above
// a Headlane archive, far below a disk-filling surprise).
const MaxDownloadBytes = 256 << 20

// maxSumsBytes caps the checksums document.
const maxSumsBytes = 1 << 20

// DownloadAndVerify downloads assetURL into destDir (created if
// needed) under the URL's base name, verifying its SHA-256.
// expected is either a hex digest (optionally "sha256:"-prefixed,
// as GitHub's asset digest spells it) or the URL of a
// SHA256SUMS document listing the file; "" downloads without a
// checksum to check against and the caller must say so — the
// returned verified flag is false then. The download is capped
// at MaxDownloadBytes, written to a temp file in destDir and
// renamed only after verification, so a failed or mismatched
// download never leaves a plausible-looking artifact behind.
// The file is never made executable and never run.
func DownloadAndVerify(ctx context.Context, client *http.Client,
	assetURL, expected, destDir string) (path string, verified bool, err error) {
	return downloadAndVerify(ctx, client, assetURL, expected, destDir,
		MaxDownloadBytes)
}

func downloadAndVerify(ctx context.Context, client *http.Client,
	assetURL, expected, destDir string, maxBytes int64,
) (string, bool, error) {
	name, err := assetFileName(assetURL)
	if err != nil {
		return "", false, err
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	want := ""
	if expected != "" {
		want, err = expectedDigest(ctx, client, expected, name)
		if err != nil {
			return "", false, err
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", "Headlane-update (+https://github.com/"+Repo+")")
	resp, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("downloading update: server answered %s", resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return "", false, fmt.Errorf(
			"downloading update: %s is %d bytes, over the %d-byte cap",
			name, resp.ContentLength, maxBytes)
	}
	tmp, err := os.CreateTemp(destDir, ".headlane-download-*")
	if err != nil {
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after the rename
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hash),
		io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		tmp.Close()
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	if written > maxBytes {
		tmp.Close()
		return "", false, fmt.Errorf(
			"downloading update: %s exceeds the %d-byte cap", name, maxBytes)
	}
	if err := tmp.Close(); err != nil {
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	if want != "" {
		got := hex.EncodeToString(hash.Sum(nil))
		if got != want {
			return "", false, fmt.Errorf(
				"downloading update: checksum mismatch for %s (got sha256:%s, want sha256:%s) — download discarded",
				name, got, want)
		}
	}
	dest := filepath.Join(destDir, name)
	if err := os.Rename(tmpName, dest); err != nil {
		return "", false, fmt.Errorf("downloading update: %w", err)
	}
	return dest, want != "", nil
}

// assetFileName is the safe base name of an asset URL: no
// directories, no traversal, nothing hidden.
func assetFileName(assetURL string) (string, error) {
	u, err := url.Parse(assetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("downloading update: not an http(s) asset URL: %q", assetURL)
	}
	name := path.Base(u.Path)
	if name == "" || name == "." || name == "/" ||
		strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("downloading update: asset URL has no usable file name: %q", assetURL)
	}
	return name, nil
}

// expectedDigest resolves expected to a lowercase hex digest:
// a bare/"sha256:"-prefixed digest passes through (validated),
// an http(s) URL is fetched as a SHA256SUMS document and the
// line for name is taken from it.
func expectedDigest(ctx context.Context, client *http.Client,
	expected, name string) (string, error) {
	if digest, ok := parseDigest(expected); ok {
		return digest, nil
	}
	if !strings.HasPrefix(expected, "http://") &&
		!strings.HasPrefix(expected, "https://") {
		return "", fmt.Errorf(
			"downloading update: expected checksum is neither a sha256 digest nor a checksums URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, expected, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Headlane-update (+https://github.com/"+Repo+")")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading update checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading update checksums: server answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSumsBytes))
	if err != nil {
		return "", fmt.Errorf("downloading update checksums: %w", err)
	}
	return ParseSums(body, name)
}

// parseDigest validates a hex sha256, with optional prefix.
func parseDigest(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	if len(s) != sha256.Size*2 {
		return "", false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", false
	}
	return s, true
}

// ParseSums finds name's digest in a SHA256SUMS document
// ("<hex>  <name>" or "<hex> *<name>" per line, as sha256sum
// and scripts/release.sh write it; a leading "./" on the name
// is ignored). Exported for tests and the UI's own checks.
func ParseSums(body []byte, name string) (string, error) {
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		digest, ok := parseDigest(fields[0])
		if !ok {
			continue
		}
		entry := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
		if entry == name {
			return digest, nil
		}
	}
	return "", fmt.Errorf(
		"downloading update: checksums file has no entry for %s", name)
}
