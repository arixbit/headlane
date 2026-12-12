package mainpage

import "strings"

// UI localisation — deliberately shallow. Only the main menu bar
// and the key actions below are translated; every dialog body,
// banner, error and long tail of labels stays English, exactly
// as the parity audit's "i18n/a11y 浅" line says. The dictionary
// is keyed by the English label itself (including the trailing
// "…" where the menu shows one), so call sites read
// tr(lang, "Commit…") and an untranslated string degrades to
// the English it already was instead of a raw key. Settings.
// Language carries the choice ("", "en", "zh-CN"); "" and "en"
// are English, the long-standing UI language.

// Lang is a UI language code, matching config.Language's values.
type Lang string

const (
	LangEN   Lang = "en"
	LangZhCN Lang = "zh-CN"
)

// tr translates key (an English menu/action label) into lang.
// lang is the raw settings value, so callers pass
// settings.Language directly; string(LangZhCN) works too.
// "zh-CN" in any casing (and "zh_CN"/"zh") selects Simplified
// Chinese; anything else — "", "en", an unknown code — is
// English. A key with no translation falls back to the key
// itself, which for English keys is the English label.
func tr(lang, key string) string {
	if !isZhCN(lang) {
		return key
	}
	if zh, ok := zhCN[key]; ok {
		return zh
	}
	return key
}

// isZhCN reports whether a raw language setting selects
// Simplified Chinese. Config normalisation already canonicalises
// to "zh-CN"; the extra spellings keep tr forgiving for values
// that bypass it.
func isZhCN(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh-cn", "zh_cn", "zh":
		return true
	}
	return false
}

// a11yLabel combines a control's visible label with its keyboard
// shortcut for the places MyGo exposes an accessibility/tooltip
// string (Button.Label, Tooltip): "Commit… (CmdOrCtrl+K)". An
// empty shortcut returns the label alone, an empty label the
// shortcut alone, and a label already containing the shortcut is
// returned unchanged so call sites cannot double it up. This is
// the whole a11y story beyond MyGo's own Label support — no
// roles, no live regions — and the audit marks it 浅 for that
// reason.
func a11yLabel(text, shortcut string) string {
	text = strings.TrimSpace(text)
	shortcut = strings.TrimSpace(shortcut)
	switch {
	case shortcut == "":
		return text
	case text == "":
		return shortcut
	case strings.Contains(text, shortcut):
		return text
	default:
		return text + " (" + shortcut + ")"
	}
}

// zhCN is the Simplified Chinese dictionary for the main menus
// and key actions, keyed by English label. "Git" and "Headlane"
// stay untranslated proper nouns. Adding a key here is the whole
// cost of localising another label; anything absent renders in
// English (see the package comment above — shallow by design).
var zhCN = map[string]string{
	// Menu bar.
	"File":   "文件",
	"Edit":   "编辑",
	"Git":    "Git",
	"View":   "视图",
	"Window": "窗口",
	"Help":   "帮助",

	// File menu.
	"Open…":                 "打开…",
	"Open":                  "打开",
	"Clone…":                "克隆…",
	"Clone":                 "克隆",
	"Open Recent":           "打开最近项目",
	"No Recent Projects":    "没有最近的项目",
	"Clear Recent Projects": "清除最近项目列表",
	"Settings…":             "设置…",
	"Settings":              "设置",

	// Git menu and key actions.
	"Commit…":                    "提交…",
	"Commit":                     "提交",
	"Commit and Push…":           "提交并推送…",
	"Commit and Push":            "提交并推送",
	"Update Project…":            "更新项目…",
	"Update Project":             "更新项目",
	"Pull…":                      "拉取…",
	"Pull":                       "拉取",
	"Push…":                      "推送…",
	"Push":                       "推送",
	"Fetch":                      "获取",
	"Branches…":                  "分支…",
	"Branches":                   "分支",
	"New Branch…":                "新建分支…",
	"Tags…":                      "标签…",
	"Stash Changes…":             "贮藏更改…",
	"Stash":                      "贮藏",
	"Stash Silently":             "静默贮藏",
	"Unstash Changes…":           "恢复贮藏…",
	"Unstash":                    "恢复贮藏",
	"Rollback…":                  "回滚…",
	"Resolve Conflicts…":         "解决冲突…",
	"Define Remote…":             "定义远程仓库…",
	"Submodules…":                "子模块…",
	"Worktrees…":                 "工作树…",
	"Reflog…":                    "引用日志…",
	"Create Patch…":              "创建补丁…",
	"Apply Patch…":               "应用补丁…",
	"Git Operations Popup…":      "Git 操作弹出窗口…",
	"Git Operations":             "Git 操作",
	"Compare Folders…":           "比较文件夹…",
	"Local History…":             "本地历史…",
	"Compare HEAD/Staged/Local…": "比较 HEAD/暂存区/本地…",

	// View menu, panels and toolbar.
	"Search Commits":     "搜索提交",
	"Search":             "搜索",
	"Show Log":           "显示日志",
	"Log":                "日志",
	"Show Commit Window": "显示提交窗口",
	"Changes":            "更改",
	"Project":            "项目",
	"Terminal":           "终端",
	"Refresh":            "刷新",

	// Help menu.
	"Keyboard Shortcuts…": "键盘快捷键…",
	"Check for Updates…":  "检查更新…",
	"Check for Updates":   "检查更新",
	"About Headlane":      "关于 Headlane",
	"About":               "关于",

	// Shared dialog buttons.
	"Close":  "关闭",
	"Cancel": "取消",
}
