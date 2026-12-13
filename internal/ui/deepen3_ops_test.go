package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDeepen3OpsCleanAndCompare(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "junk.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openClean()
	tt.Frame()
	found := false
	for _, r := range a.d3Rows.Peek() {
		if r.Value == "junk.tmp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("clean preview missing junk.tmp: %+v", a.d3Rows.Peek())
	}
	// Without confirm, delete-all refuses and file stays.
	a.d3Action("all")
	if _, err := os.Stat(filepath.Join(dir, "junk.tmp")); err != nil {
		t.Fatalf("unconfirmed clean deleted file: %v", err)
	}
	a.d3Confirm.Set(true)
	a.d3Action("all")
	waitIdle(t, tt, a)
	if _, err := os.Stat(filepath.Join(dir, "junk.tmp")); !os.IsNotExist(err) {
		t.Errorf("confirmed clean left junk.tmp: %v", err)
	}
	a.openCompareCommits()
	a.d3Input.Set("HEAD")
	a.d3Input2.Set("HEAD")
	a.d3Action("primary")
	if !strings.Contains(a.d3Body.Peek(), "0 files") {
		t.Errorf("compare HEAD..HEAD body = %q", a.d3Body.Peek())
	}
	a.openCredentials()
	tt.Frame()
	if !strings.Contains(a.d3Body.Peek(), "never reads or stores") {
		t.Errorf("credentials body = %q", a.d3Body.Peek())
	}
	a.openSparse()
	tt.Frame()
	if !strings.Contains(a.d3Body.Peek(), "Sparse checkout is off") {
		t.Errorf("sparse body = %q", a.d3Body.Peek())
	}
}
