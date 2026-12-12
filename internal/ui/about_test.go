package mainpage

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/arixbit/headlane/internal/update"
	"github.com/arixbit/headlane/internal/version"
	"github.com/egoist/mygo/ui"
)

// stubUpdateChecker points the update check at a canned GitHub
// response; no test touches the network.
func stubUpdateChecker(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	t.Cleanup(srv.Close)
	old := updateChecker
	updateChecker = func() *update.Checker {
		return &update.Checker{Endpoint: srv.URL, Client: srv.Client()}
	}
	t.Cleanup(func() { updateChecker = old })
}

func waitUpdateDone(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for a.updBusy.Peek() {
		if tt != nil {
			tt.Frame() // run the posted completion
		}
		if time.Now().After(deadline) {
			t.Fatal("update check never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAboutDialogAndUpdateCheckNewer(t *testing.T) {
	ownConfig(t)
	stubUpdateChecker(t, 200,
		`{"tag_name":"v99.0.0","html_url":"https://example.invalid/rel"}`)
	a := NewApp("")
	tt := ui.NewTester(a.View, 1642, 1015)

	// Help menu wiring: About and Check for Updates exist.
	m := a.Menu()
	if m.ItemByID("help:about") == nil || m.ItemByID("help:check-updates") == nil {
		t.Fatal("Help menu lacks About / Check for Updates")
	}
	m.ItemByID("help:about").Click(m.ItemByID("help:about"), nil)
	tt.Frame()
	for _, want := range []string{"Headlane", "Version " + version.String(),
		"Check for Updates"} {
		if !tt.HasText(want) {
			t.Errorf("About missing %q; texts=%q", want, tt.Texts())
		}
	}

	a.checkForUpdates()
	waitUpdateDone(t, a, tt)
	if !strings.Contains(a.updNote.Peek(), "99.0.0 is available") {
		t.Fatalf("note = %q", a.updNote.Peek())
	}
	if a.updURL.Peek() != "https://example.invalid/rel" {
		t.Fatalf("url = %q", a.updURL.Peek())
	}
	tt.Frame()
	if !tt.HasText("Open Release Page") {
		t.Errorf("release button missing; texts=%q", tt.Texts())
	}
}

func TestUpdateCheckUpToDateAndFailure(t *testing.T) {
	ownConfig(t)
	stubUpdateChecker(t, 200, `{"tag_name":"v`+version.Version+`"}`)
	a := NewApp("")
	tt := ui.NewTester(a.View, 1642, 1015)
	a.checkForUpdates()
	waitUpdateDone(t, a, tt)
	if !strings.Contains(a.updNote.Peek(), "latest release") ||
		a.updURL.Peek() != "" {
		t.Fatalf("note=%q url=%q", a.updNote.Peek(), a.updURL.Peek())
	}

	// Offline/failed check: honest note, no URL, dialog stays.
	old := updateChecker
	updateChecker = func() *update.Checker {
		return &update.Checker{
			Endpoint: "http://127.0.0.1:0/nope",
			Client:   &http.Client{Timeout: time.Second},
		}
	}
	t.Cleanup(func() { updateChecker = old })
	a.checkForUpdates()
	waitUpdateDone(t, a, tt)
	if !strings.Contains(a.updNote.Peek(), "Could not check") {
		t.Fatalf("failure note = %q", a.updNote.Peek())
	}
	if !a.aboutOpen.Peek() {
		t.Fatal("About dialog closed on failed check")
	}
}
