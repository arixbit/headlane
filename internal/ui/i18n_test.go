package mainpage

import "testing"

// Every dictionary entry has a non-empty Chinese translation
// distinct from its English key, except the proper nouns "Git"
// and "Headlane" (the latter only appears inside a longer key).
func TestZhCNTranslations(t *testing.T) {
	if len(zhCN) < 40 {
		t.Fatalf("zhCN has %d keys, want at least 40", len(zhCN))
	}
	for key, zh := range zhCN {
		if zh == "" {
			t.Errorf("zhCN[%q] is empty", key)
		}
		if zh == key && key != "Git" {
			t.Errorf("zhCN[%q] is untranslated", key)
		}
		if got := tr(string(LangZhCN), key); got != zh {
			t.Errorf("tr(zh-CN, %q) = %q, want %q", key, got, zh)
		}
	}
	// The headline labels the settings language switch exists for.
	for key, want := range map[string]string{
		"File": "文件", "Commit…": "提交…", "Push…": "推送…",
		"Update Project…": "更新项目…", "Settings…": "设置…",
		"Check for Updates…": "检查更新…",
	} {
		if got := tr("zh-CN", key); got != want {
			t.Errorf("tr(zh-CN, %q) = %q, want %q", key, got, want)
		}
	}
}

// English, empty and unknown languages return the key; an
// unknown key falls back to itself even in Chinese.
func TestTrFallback(t *testing.T) {
	for _, lang := range []string{"", "en", string(LangEN), "fr", "bogus"} {
		if got := tr(lang, "Commit…"); got != "Commit…" {
			t.Errorf("tr(%q, Commit…) = %q, want English", lang, got)
		}
	}
	for _, lang := range []string{"zh-CN", "zh-cn", "zh_CN", "zh", " zh-CN "} {
		if got := tr(lang, "Commit…"); got != "提交…" {
			t.Errorf("tr(%q, Commit…) = %q, want 提交…", lang, got)
		}
	}
	if got := tr("zh-CN", "Some Untranslated Label"); got != "Some Untranslated Label" {
		t.Errorf("unknown key = %q, want the key itself", got)
	}
	if got := tr("zh-CN", ""); got != "" {
		t.Errorf("empty key = %q, want empty", got)
	}
}

func TestA11yLabel(t *testing.T) {
	cases := []struct{ text, shortcut, want string }{
		{"Commit…", "CmdOrCtrl+K", "Commit… (CmdOrCtrl+K)"},
		{"Refresh", "", "Refresh"},
		{"", "Alt+9", "Alt+9"},
		{"", "", ""},
		{"Commit… (CmdOrCtrl+K)", "CmdOrCtrl+K", "Commit… (CmdOrCtrl+K)"},
		{"  Push… ", " CmdOrCtrl+Shift+K ", "Push… (CmdOrCtrl+Shift+K)"},
	}
	for _, c := range cases {
		if got := a11yLabel(c.text, c.shortcut); got != c.want {
			t.Errorf("a11yLabel(%q, %q) = %q, want %q",
				c.text, c.shortcut, got, c.want)
		}
	}
}
