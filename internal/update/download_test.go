package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestDownloadAndVerifyWithSumsURL(t *testing.T) {
	asset := []byte("fake headlane archive")
	sums := digestOf(asset) + "  ./headlane-0.2.0-macos.zip\n" +
		digestOf([]byte("other")) + " *headlane-0.2.0-windows-amd64.zip\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/headlane-0.2.0-macos.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(asset)
	})
	mux.HandleFunc("/SHA256SUMS.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sums))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "downloads")
	path, verified, err := DownloadAndVerify(context.Background(), srv.Client(),
		srv.URL+"/headlane-0.2.0-macos.zip", srv.URL+"/SHA256SUMS.txt", dest)
	if err != nil {
		t.Fatal(err)
	}
	if !verified {
		t.Error("verified = false with a matching SHA256SUMS")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(asset) {
		t.Errorf("downloaded %q, err %v", got, err)
	}
	if filepath.Base(path) != "headlane-0.2.0-macos.zip" {
		t.Errorf("path = %q", path)
	}
}

func TestDownloadAndVerifyDigestAndMismatch(t *testing.T) {
	asset := []byte("payload")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(asset)
	}))
	defer srv.Close()
	url := srv.URL + "/headlane-setup-0.2.0-amd64.exe"

	dest := t.TempDir()
	if _, verified, err := DownloadAndVerify(context.Background(), srv.Client(),
		url, "sha256:"+digestOf(asset), dest); err != nil || !verified {
		t.Errorf("digest form: verified=%v err=%v", verified, err)
	}
	// Mismatch: error, and no artifact left behind.
	dest2 := t.TempDir()
	_, _, err := DownloadAndVerify(context.Background(), srv.Client(),
		url, digestOf([]byte("different")), dest2)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("mismatch err = %v", err)
	}
	entries, _ := os.ReadDir(dest2)
	if len(entries) != 0 {
		t.Errorf("mismatch left files behind: %v", entries)
	}
	// No checksum at all: downloads, verified=false.
	if _, verified, err := DownloadAndVerify(context.Background(), srv.Client(),
		url, "", t.TempDir()); err != nil || verified {
		t.Errorf("unverified form: verified=%v err=%v", verified, err)
	}
	// Garbage expected value refuses before downloading.
	if _, _, err := DownloadAndVerify(context.Background(), srv.Client(),
		url, "not-a-digest", t.TempDir()); err == nil {
		t.Error("garbage expected accepted")
	}
}

func TestDownloadCapAndBadURL(t *testing.T) {
	big := make([]byte, 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(big)
	}))
	defer srv.Close()
	dest := t.TempDir()
	_, _, err := downloadAndVerify(context.Background(), srv.Client(),
		srv.URL+"/big.zip", "", dest, 1024)
	if err == nil || !strings.Contains(err.Error(), "cap") {
		t.Fatalf("cap err = %v", err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Errorf("oversize left files: %v", entries)
	}
	for _, bad := range []string{
		"file:///etc/passwd", "https://example.com/", "https://example.com/.hidden",
	} {
		if _, _, err := DownloadAndVerify(context.Background(), srv.Client(),
			bad, "", t.TempDir()); err == nil {
			t.Errorf("bad asset URL %q accepted", bad)
		}
	}
}

func TestParseSumsAndAssetPick(t *testing.T) {
	body := []byte("# comment\n" + digestOf([]byte("a")) + "  a.zip\n")
	if _, err := ParseSums(body, "missing.zip"); err == nil {
		t.Error("missing entry accepted")
	}
	res := Result{Assets: []Asset{
		{Name: "SHA256SUMS.txt", URL: "https://x/SHA256SUMS.txt"},
		{Name: "headlane-0.2.0-linux-arm64.tar.gz", URL: "https://x/arm"},
		{Name: "headlane-0.2.0-linux-amd64.tar.gz", URL: "https://x/amd"},
		{Name: "headlane-0.2.0-macos.zip", URL: "https://x/mac"},
		{Name: "headlane-setup-0.2.0-amd64.exe", URL: "https://x/win"},
	}}
	for _, tc := range []struct{ goos, goarch, want string }{
		{"darwin", "arm64", "headlane-0.2.0-macos.zip"},
		{"windows", "amd64", "headlane-setup-0.2.0-amd64.exe"},
		{"linux", "amd64", "headlane-0.2.0-linux-amd64.tar.gz"},
		{"linux", "arm64", "headlane-0.2.0-linux-arm64.tar.gz"},
	} {
		asset, ok := res.AssetFor(tc.goos, tc.goarch)
		if !ok || asset.Name != tc.want {
			t.Errorf("AssetFor(%s,%s) = %v,%v want %s", tc.goos, tc.goarch, asset, ok, tc.want)
		}
	}
	if _, ok := res.AssetFor("plan9", "amd64"); ok {
		t.Error("unknown platform got an asset")
	}
	if sums, ok := res.ChecksumsAsset(); !ok || sums.Name != "SHA256SUMS.txt" {
		t.Errorf("ChecksumsAsset = %v,%v", sums, ok)
	}
	// Parse carries assets through.
	parsed, err := Parse([]byte(`{"tag_name":"v0.2.0","assets":[
		{"name":"a.zip","browser_download_url":"https://x/a.zip","size":3,"digest":"sha256:abc"},
		{"name":"","browser_download_url":"https://x/b.zip"}]}`), "0.1.0")
	if err != nil || len(parsed.Assets) != 1 || parsed.Assets[0].Digest != "sha256:abc" {
		t.Errorf("Parse assets = %+v, err %v", parsed.Assets, err)
	}
}
