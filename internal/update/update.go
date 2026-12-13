// Package update checks GitHub Releases for a newer Headlane.
//
// It only ever reports: Headlane ships unsigned/ad-hoc (no paid
// Apple Developer account, no Windows code-signing certificate),
// so there is no silent auto-install — the user downloads the new
// release themselves and clicks through Gatekeeper/SmartScreen
// exactly as they did for the first install. A failed check
// (offline, rate-limited, no releases yet) is an error the UI
// shows quietly in the dialog; it never blocks anything.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/arixbit/headlane/internal/version"
)

// Repo is the GitHub repository releases are published to.
const Repo = "arixbit/headlane"

// DefaultEndpoint is the GitHub API "latest release" URL. It
// excludes drafts and pre-releases, which is what an update
// check wants.
const DefaultEndpoint = "https://api.github.com/repos/" + Repo + "/releases/latest"

// Asset is one downloadable file of a release.
type Asset struct {
	Name string
	URL  string // browser_download_url
	Size int64
	// Digest is GitHub's "sha256:<hex>" asset digest when the
	// API provides one, "" otherwise.
	Digest string
}

// Result is one update check's outcome.
type Result struct {
	Current string // version this build reports
	Latest  string // latest release version, without the v prefix
	URL     string // release page to open in the browser
	Name    string // release title, may be empty
	Newer   bool   // Latest > Current
	Assets  []Asset
}

// AssetFor picks the release asset for a platform
// (runtime.GOOS/GOARCH values) by the naming scripts/release.sh
// produces: macos dmg/zip, windows setup exe/zip, linux
// tar.gz per arch. The SHA256SUMS asset is never the pick.
// ok=false when the release carries nothing for the platform —
// the UI then offers only the release page, as before.
func (r Result) AssetFor(goos, goarch string) (Asset, bool) {
	var wants []string
	switch goos {
	case "darwin":
		wants = []string{".dmg", "macos.zip", "darwin"}
	case "windows":
		wants = []string{"setup", ".exe", "windows"}
	case "linux":
		wants = []string{"linux-" + goarch + ".tar.gz", "linux_" + goarch}
	default:
		return Asset{}, false
	}
	for _, want := range wants {
		for _, a := range r.Assets {
			name := strings.ToLower(a.Name)
			if strings.Contains(name, "sha256") || strings.Contains(name, "checksums") {
				continue
			}
			if goos == "linux" && !strings.Contains(name, goarch) {
				continue
			}
			if strings.Contains(name, want) {
				return a, true
			}
		}
	}
	return Asset{}, false
}

// ChecksumsAsset is the release's SHA256SUMS.txt asset, if any.
func (r Result) ChecksumsAsset() (Asset, bool) {
	for _, a := range r.Assets {
		name := strings.ToLower(a.Name)
		if strings.Contains(name, "sha256") || strings.Contains(name, "checksums") {
			return a, true
		}
	}
	return Asset{}, false
}

// Checker queries an endpoint; tests point it at httptest.
type Checker struct {
	Endpoint string
	Client   *http.Client
}

// Default is the production checker: 15s is plenty for one small
// JSON document and bounds a dead network.
func Default() *Checker {
	return &Checker{
		Endpoint: DefaultEndpoint,
		Client:   &http.Client{Timeout: 15 * time.Second},
	}
}

type releaseJSON struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// Check fetches the latest release and compares it with current.
func (c *Checker) Check(ctx context.Context, current string) (Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	// GitHub asks API clients to identify themselves.
	req.Header.Set("User-Agent", "Headlane/"+current+" (+https://github.com/"+Repo+")")
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("checking for updates: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, fmt.Errorf("checking for updates: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return Result{}, fmt.Errorf("checking for updates: no releases published yet for %s", Repo)
	}
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("checking for updates: GitHub answered %s", resp.Status)
	}
	return Parse(body, current)
}

// Parse decodes a GitHub release document. Split from Check so
// the shape handling is testable without HTTP.
func Parse(body []byte, current string) (Result, error) {
	var rel releaseJSON
	if err := json.Unmarshal(body, &rel); err != nil {
		return Result{}, fmt.Errorf("checking for updates: unreadable release data: %w", err)
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest == "" {
		return Result{}, fmt.Errorf("checking for updates: release has no tag")
	}
	if _, _, err := version.Parse(latest); err != nil {
		return Result{}, fmt.Errorf("checking for updates: release tag %q is not a version", rel.TagName)
	}
	url := rel.HTMLURL
	if url == "" {
		url = "https://github.com/" + Repo + "/releases/tag/" + rel.TagName
	}
	res := Result{
		Current: current,
		Latest:  latest,
		URL:     url,
		Name:    rel.Name,
		Newer:   version.IsNewer(latest, current),
	}
	for _, a := range rel.Assets {
		if a.Name != "" && a.URL != "" {
			res.Assets = append(res.Assets, Asset{
				Name: a.Name, URL: a.URL, Size: a.Size, Digest: a.Digest,
			})
		}
	}
	return res, nil
}
