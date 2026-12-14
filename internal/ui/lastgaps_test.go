package mainpage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arixbit/headlane/internal/config"
	"github.com/arixbit/headlane/internal/git"
	"github.com/egoist/mygo/ui"
)

func TestLastGapsPureHelpers(t *testing.T) {
	if branchSortMode(branchSortLabel(config.BranchSortIntelliSort)) !=
		config.BranchSortIntelliSort {
		t.Error("branch sort label roundtrip")
	}
	if dateFormatMode(dateFormatLabel(config.DateRelative)) != config.DateRelative {
		t.Error("date format label roundtrip")
	}
	if authorDisplayMode(authorDisplayLabel(config.AuthorNameEmail)) !=
		config.AuthorNameEmail {
		t.Error("author display label roundtrip")
	}
	if languageMode(languageLabel(config.LanguageZhCN)) != config.LanguageZhCN {
		t.Error("language label roundtrip")
	}
	entries := []git.FolderEntry{
		{Rel: "a.txt", Status: "same", LeftSize: 3, RightSize: 3},
		{Rel: "b.txt", Status: "different", LeftSize: 3, RightSize: 5},
		{Rel: "c.txt", Status: "only-left", LeftSize: 1},
	}
	if got := filterFolderEntries(entries, true); len(got) != 2 {
		t.Errorf("different-only = %+v, want 2", got)
	}
	if got := folderSizes(entries[2]); got != "1 B / —" {
		t.Errorf("folderSizes(only-left) = %q", got)
	}
	if got := paneText("", false, false, "HEAD"); !strings.Contains(got, "missing") {
		t.Errorf("paneText missing = %q", got)
	}
	if got := paneText("text\n", true, true, "HEAD"); got != "text\n" {
		t.Errorf("paneText text side beside binary = %q", got)
	}
	if got := paneText("", true, true, "index"); !strings.Contains(got, "binary") {
		t.Errorf("paneText binary side = %q", got)
	}
}

func TestThreePaneCompareDialogStageUnstage(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t)) // README.md modified, unstaged
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openThreePane("README.md")
	tt.Frame()
	if !a.tpOpen.Peek() || !tt.HasText("Compare HEAD / Index / Working Tree — README.md") {
		t.Fatalf("three-pane dialog missing; texts=%q", tt.Texts())
	}
	if a.tpHead.Buffer.String() != "# demo\n" ||
		a.tpStaged.Buffer.String() != "# demo\n" ||
		!strings.Contains(a.tpWorking.Buffer.String(), "changed") {
		t.Errorf("panes head=%q index=%q working=%q",
			a.tpHead.Buffer.String(), a.tpStaged.Buffer.String(),
			a.tpWorking.Buffer.String())
	}
	if !a.tpCanStage() || a.tpCanUnstage() {
		t.Errorf("canStage=%v canUnstage=%v, want true/false",
			a.tpCanStage(), a.tpCanUnstage())
	}
	a.tpStageAll(true)
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stage all error: %s", a.errMsg.Peek())
	}
	if !strings.Contains(a.tpStaged.Buffer.String(), "changed") {
		t.Errorf("index pane after Stage All = %q", a.tpStaged.Buffer.String())
	}
	if a.tpCanStage() || !a.tpCanUnstage() {
		t.Errorf("after stage canStage=%v canUnstage=%v, want false/true",
			a.tpCanStage(), a.tpCanUnstage())
	}
	a.tpStageAll(false)
	waitIdle(t, tt, a)
	if a.tpStaged.Buffer.String() != "# demo\n" {
		t.Errorf("index pane after Unstage All = %q", a.tpStaged.Buffer.String())
	}
}

func TestFolderCompareAndCopyConfirm(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	left, right := t.TempDir(), t.TempDir()
	writeFile(t, left, "same.txt", "same\n")
	writeFile(t, right, "same.txt", "same\n")
	writeFile(t, left, "diff.txt", "left version\n")
	writeFile(t, right, "diff.txt", "right\n")
	writeFile(t, left, "only.txt", "only left\n")

	a.openFolderCompare()
	tt.Frame()
	if !tt.HasText("Compare Folders") {
		t.Fatalf("folder dialog missing; texts=%q", tt.Texts())
	}
	a.fcLeft.Set(left)
	a.fcRight.Set(right)
	a.runFolderCompare()
	tt.Frame()
	if len(a.fcEntries.Peek()) != 3 {
		t.Fatalf("entries = %+v, want 3", a.fcEntries.Peek())
	}
	if got := filterFolderEntries(a.fcEntries.Peek(), true); len(got) != 2 {
		t.Errorf("different-only entries = %+v, want diff+only", got)
	}
	// Overwrite copy, confirmed by name.
	a.fcSelected.Set("diff.txt")
	a.askFolderCopy(true)
	if !a.fcCopyOpen.Peek() || !a.fcCopyOverwrite {
		t.Fatalf("copy confirm open=%v overwrite=%v", a.fcCopyOpen.Peek(), a.fcCopyOverwrite)
	}
	title, body := a.folderCopyConfirmText()
	if !strings.Contains(title, "diff.txt") || !strings.Contains(body, "overwritten") {
		t.Errorf("confirm = %q / %q", title, body)
	}
	a.doFolderCopy()
	if data, _ := os.ReadFile(filepath.Join(right, "diff.txt")); string(data) != "left version\n" {
		t.Errorf("right diff.txt = %q, want copied left version", data)
	}
	// Create copy (no overwrite).
	a.fcSelected.Set("only.txt")
	a.askFolderCopy(true)
	if a.fcCopyOverwrite {
		t.Error("only.txt copy should not be an overwrite")
	}
	a.doFolderCopy()
	if data, _ := os.ReadFile(filepath.Join(right, "only.txt")); string(data) != "only left\n" {
		t.Errorf("right only.txt = %q", data)
	}
	// Nothing was deleted on either side.
	if _, err := os.Stat(filepath.Join(left, "only.txt")); err != nil {
		t.Errorf("left only.txt gone after copy: %v", err)
	}
}

func TestExtractFromHeadDialog(t *testing.T) {
	ownEverydayConfig(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "alice")
	runGit(t, dir, "config", "user.email", "alice@example.com")
	writeFile(t, dir, "a.txt", "a1\n")
	writeFile(t, dir, "b.txt", "b1\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")
	writeFile(t, dir, "a.txt", "a2\n")
	writeFile(t, dir, "b.txt", "b2\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "both files")

	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	head := a.commits.Peek()[0]
	a.openExtract(head)
	tt.Frame()
	if !a.exOpen.Peek() || !tt.HasText("Extract Changes from This Commit") {
		t.Fatalf("extract dialog missing; texts=%q", tt.Texts())
	}
	if len(a.exFiles.Peek()) != 2 || a.extractValid() {
		t.Fatalf("files=%+v valid=%v, want 2 files, none checked yet",
			a.exFiles.Peek(), a.extractValid())
	}
	a.exCheckFor("b.txt").Set(true)
	if !a.extractValid() || !strings.Contains(a.extractNote(), "unstaged") {
		t.Errorf("valid=%v note=%q", a.extractValid(), a.extractNote())
	}
	a.doExtract()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("extract error: %s", a.errMsg.Peek())
	}
	if a.commits.Peek()[0].Subject != "both files" {
		t.Errorf("remaining commit subject = %q", a.commits.Peek()[0].Subject)
	}
	found := false
	for _, c := range a.tracked.Peek() {
		if c.Path == "b.txt" && c.Worktree == 'M' && !c.Staged() {
			found = true
		}
		if c.Path == "a.txt" {
			t.Errorf("a.txt should stay committed, tracked=%+v", a.tracked.Peek())
		}
	}
	if !found {
		t.Errorf("b.txt not unstaged after extract; tracked=%+v", a.tracked.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(data) != "b2\n" {
		t.Errorf("b.txt content = %q, want extracted b2", data)
	}
}

func TestLocalHistoryListAndRestore(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)

	a.snapshotLocalHistory("README.md", "manual", true)
	writeFile(t, dir, "README.md", "# demo\n\nnewer edit\n")
	a.snapshotLocalHistory("README.md", "external", false)
	// Identical content does not double-record.
	a.snapshotLocalHistory("README.md", "external", false)

	a.openLocalHistory()
	tt.Frame()
	if !a.lhOpen.Peek() || !tt.HasText("Local History") {
		t.Fatalf("local history dialog missing; texts=%q", tt.Texts())
	}
	if len(a.lhList.Peek()) != 2 {
		t.Fatalf("snapshots = %+v, want 2", a.lhList.Peek())
	}
	// Select the older snapshot and restore it.
	var older git.LocalHistoryEntry
	for _, e := range a.lhList.Peek() {
		if e.Label == "manual" {
			older = e
		}
	}
	a.selectLocalHistory(older.ID)
	if !strings.Contains(a.lhEditor.Buffer.String(), "changed") ||
		strings.Contains(a.lhEditor.Buffer.String(), "newer") {
		t.Errorf("older snapshot content = %q", a.lhEditor.Buffer.String())
	}
	if !strings.Contains(a.lhNote.Peek(), "differs from the current file") {
		t.Errorf("note = %q", a.lhNote.Peek())
	}
	// An edit since the last snapshot: Restore must keep it as
	// before-restore (identical content would dedupe instead).
	writeFile(t, dir, "README.md", "# demo\n\nunsnapshotted edit\n")
	a.askRestoreLocalHistory()
	if !a.lhRestoreOpen.Peek() {
		t.Fatal("restore confirm did not open")
	}
	a.doRestoreLocalHistory()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("restore error: %s", a.errMsg.Peek())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "README.md")); !strings.Contains(string(data), "changed") ||
		strings.Contains(string(data), "newer") {
		t.Errorf("README.md after restore = %q", data)
	}
	// The overwritten content was kept as before-restore.
	found := false
	for _, e := range a.lhList.Peek() {
		if e.Label == "before-restore" {
			found = true
		}
	}
	if !found {
		t.Errorf("no before-restore snapshot in %+v", a.lhList.Peek())
	}
}

func TestPresentationSettingsPersistAndMenuLanguage(t *testing.T) {
	ownEverydayConfig(t)
	a := NewApp(makeRepo(t))
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openSettings()
	tt.Frame()
	if !tt.HasText("Presentation") {
		t.Fatalf("presentation section missing; texts=%q", tt.Texts())
	}
	a.settingsCompactRefs.Set(true)
	a.settingsBranchSort.Set(branchSortNameLabel)
	a.settingsDateFormat.Set(dateRelativeLabel)
	a.settingsAuthorDisplay.Set(authorEmailLabel)
	a.settingsLanguage.Set(languageZhLabel)
	a.confirmSettings()
	tt.Frame()
	if a.settingsOpen.Peek() {
		t.Fatal("settings dialog stayed open after save")
	}
	s := a.settings
	if !s.CompactRefs || s.BranchSort != config.BranchSortName ||
		s.DateFormat != config.DateRelative ||
		s.AuthorDisplay != config.AuthorEmail ||
		s.Language != config.LanguageZhCN {
		t.Errorf("settings after save = %+v", s)
	}
	data, err := os.ReadFile(os.Getenv("HEADLANE_CONFIG"))
	if err != nil || !strings.Contains(string(data), `"language": "zh-CN"`) ||
		!strings.Contains(string(data), `"compactRefs": true`) {
		t.Errorf("persisted settings = %q err=%v", data, err)
	}
	labels := strings.Join(menuLabels(a.Menu()), "|")
	if !strings.Contains(labels, "文件") || !strings.Contains(labels, "帮助") {
		t.Errorf("menu labels not zh: %s", labels)
	}
	if item := a.Menu().ItemByID("git:commit"); item == nil || item.Label != "提交…" {
		t.Errorf("git:commit label = %+v, want 提交…", item)
	}
	if item := a.Menu().ItemByID("git:compare-folders"); item == nil {
		t.Error("Compare Folders… menu item missing")
	}
	if item := a.Menu().ItemByID("git:local-history"); item == nil {
		t.Error("Local History… menu item missing")
	}
	// Compact refs reach the Log description.
	desc := a.description(git.Commit{
		Subject: "work", Refs: "HEAD -> feature/x, origin/feature/x, hidden"})
	if strings.Contains(desc, "origin/") || strings.Contains(desc, "hidden") || !strings.Contains(desc, "feature/x") {
		t.Errorf("compact description = %q", desc)
	}
}

func TestStashVsWorkingToggle(t *testing.T) {
	ownEverydayConfig(t)
	dir := makeRepo(t)
	a := NewApp(dir)
	tt := ui.NewTester(a.View, 1642, 1015)
	a.openStash()
	a.confirmStash()
	waitIdle(t, tt, a)
	if a.errMsg.Peek() != "" {
		t.Fatalf("stash error: %s", a.errMsg.Peek())
	}
	writeFile(t, dir, "README.md", "# demo\n\nworking tree version\n")
	a.load()

	a.openUnstash()
	tt.Frame()
	if !tt.HasText("Unstash Changes") {
		t.Fatalf("unstash dialog missing; texts=%q", tt.Texts())
	}
	if a.stashVsWorking.Peek() || !strings.Contains(a.stashPreviewTitle(), "Files in") {
		t.Errorf("base preview title = %q", a.stashPreviewTitle())
	}
	baseFiles := len(a.stashFiles.Peek())
	a.setStashVsWorking(true)
	tt.Frame()
	if !strings.Contains(a.stashPreviewTitle(), "vs Working Tree") {
		t.Errorf("vs-working title = %q", a.stashPreviewTitle())
	}
	if len(a.stashFiles.Peek()) == 0 || baseFiles == 0 {
		t.Errorf("files base=%d vsWorking=%d", baseFiles, len(a.stashFiles.Peek()))
	}
	if !strings.Contains(a.stashDiffEd.Buffer.String(), "README.md") {
		t.Errorf("vs-working diff = %q", a.stashDiffEd.Buffer.String())
	}
	a.setStashVsWorking(false)
	if a.stashDiffEd.Buffer.String() != "" {
		t.Errorf("base preview should clear the diff, got %q",
			a.stashDiffEd.Buffer.String())
	}
}
