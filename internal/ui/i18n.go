package mainpage

import "strings"

// UI localisation — deliberately shallow, but wider than the
// main menus now: Settings (headings, buttons, appearance/
// keymap/auto-fetch block), About/update, the Git Operations
// popup, shortcut help, and the operation/error banners go
// through L()/lt(); most other dialog bodies, git's own error
// text, and the long tail of labels stay English, exactly as
// the parity audit's "i18n/a11y 浅" line says. The dictionary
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

// L translates key into the app's configured language. Use it
// where the label is computed at action time (status text) or
// rebuilt with the menu; for view labels built once, lt keeps
// them live across a language change.
func (a *App) L(key string) string { return tr(a.settings.Language, key) }

// lt is L as a reactive text binding: reading presRev (bumped
// by applyPresentation on a Settings save) re-renders the label
// in the new language without rebuilding the view.
func (a *App) lt(key string) func() string {
	return func() string {
		_ = a.presRev.Get()
		return a.L(key)
	}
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

	// Settings dialog (deepen3 + presentation + remotes).
	"Save":                         "保存",
	"Use":                          "使用",
	"Appearance":                   "外观",
	"Theme":                        "主题",
	"Accent":                       "强调色",
	"Presentation":                 "显示",
	"Compact ref labels":           "紧凑引用标签",
	"Branch sort":                  "分支排序",
	"Date format":                  "日期格式",
	"Author":                       "作者",
	"Language":                     "语言",
	"Update Project default":       "更新项目默认方式",
	"Merge incoming changes":       "合并传入的更改",
	"Rebase onto incoming changes": "变基到传入的更改之上",
	"Protected branches":           "受保护分支",
	"External diff":                "外部差异工具",
	"External editor":              "外部编辑器",
	"Commit identity:":             "提交身份：",
	"Remotes":                      "远程仓库",
	"No remotes defined for this repository.": "此仓库未定义远程仓库。",
	"Stored in":                     "存储于",
	"Settings saved":                "设置已保存",
	"Auto-fetch (minutes, 0 = off)": "自动获取（分钟，0 = 关闭）",
	"Git executable":                "Git 可执行文件",
	"Auto-fetch only fetches remote-tracking refs; it never merges or updates the working tree.": "自动获取仅获取远程跟踪引用；不会合并，也不会更新工作区。",
	"Keyboard shortcuts": "键盘快捷键",
	"cmd is ⌘ on macOS, Ctrl elsewhere; ctrl is the literal Ctrl key. Blank restores the default, none unbinds.":                                                        "cmd 在 macOS 上是 ⌘，在其他系统上是 Ctrl；ctrl 是字面 Ctrl 键。留空恢复默认，none 解除绑定。",
	"One per line; * and ? are globs (release/*). Force push, hard reset, branch deletion and interactive rebase on a protected branch warn inside their confirmation.": "每行一个；* 和 ? 是通配符（release/*）。对受保护分支的强制推送、硬重置、删除分支和交互式变基会在确认框中警告。",
	"Maintain commit-graph after fetches (off = never write .git/objects silently)":                                                                                     "获取后维护 commit-graph（关闭 = 永不静默写入 .git/objects）",
	"Branch sort orders the Branches popup's local list; date/author/compact refs shape the Log; language covers the main menus and key items, not every dialog.":       "分支排序决定分支弹窗中本地分支的顺序；日期/作者/紧凑引用影响日志显示；语言覆盖主菜单、设置和关键操作，并非所有对话框。",

	// Banners and operation state.
	"Retry":       "重试",
	"Continue":    "继续",
	"Abort":       "中止",
	"Merge":       "合并",
	"Rebase":      "变基",
	"Cherry-pick": "挑选提交",
	"Revert":      "还原",
	"in progress": "进行中",

	// About / updates.
	"Open Release Page":     "打开发布页面",
	"Download Update":       "下载更新",
	"Show in Folder":        "在文件夹中显示",
	"Checking for updates…": "正在检查更新…",
	"Downloading update…":   "正在下载更新…",

	// Dialog titles and common buttons wired through L()/lt().
	"Interactive Rebase":  "交互式变基",
	"Start Rebasing":      "开始变基",
	"Push Commits":        "推送提交",
	"New Branch":          "新建分支",
	"Rename Branch":       "重命名分支",
	"Create":              "创建",
	"Rename":              "重命名",
	"Delete":              "删除",
	"Go to Parent Commit": "转到父提交",
	"Go to Child Commit":  "转到子提交",
	"IntelliJ defaults (JetBrains Git documentation), customisable in Settings. cmd is ⌘ on macOS, Ctrl elsewhere.": "IntelliJ 默认键位（JetBrains Git 文档），可在设置中自定义。cmd 在 macOS 上是 ⌘，在其他系统上是 Ctrl。",

	// Git Operations popup entries.
	"Fetch… (prune/tags/cleanup)": "获取…（清理/标签）",
	"Ignored Files…":              "被忽略的文件…",
	"Go to Hash/Ref…":             "转到哈希/引用…",
	"Shelve Changes…":             "搁置更改…",
	"Unshelve Changes…":           "恢复搁置…",
	"New Changelist…":             "新建变更列表…",
	"Start Bisect…":               "开始二分查找…",

	// Keymap action labels (Settings list + shortcut help).
	"Next Change (diff)":                         "下一处更改（差异）",
	"Previous Change (diff)":                     "上一处更改（差异）",
	"Go to Parent Commit / move rebase step up":  "转到父提交 / 上移变基步骤",
	"Go to Child Commit / move rebase step down": "转到子提交 / 下移变基步骤",

	// Deepen batch 4 dialogs and Settings section.
	"Apply Chunk to Working Tree":            "将代码块应用到工作区",
	"Apply":                                  "应用",
	"Append":                                 "追加",
	"Load":                                   "加载",
	"Edit Staged Version":                    "编辑暂存版本",
	"Save to Index":                          "保存到索引",
	"Incoming Changes":                       "传入的更改",
	"Check again":                            "重新检查",
	"Reset to Remote…":                       "重置到远程…",
	"Protected branch enforcement":           "受保护分支执行方式",
	"Warn inside the confirmation (default)": "在确认框中警告（默认）",
	"Block force push / hard reset / delete / rebase outright": "直接阻止强制推送/硬重置/删除/变基",
	"External merge":               "外部合并工具",
	"Annotate columns":             "标注列",
	"Date":                         "日期",
	"Revision":                     "修订号",
	"Detect moves (-M)":            "检测移动 (-M)",
	"Detect copies (-C)":           "检测复制 (-C)",
	"Build / refresh search index": "构建/刷新搜索索引",
	"Delete search index":          "删除搜索索引",
	"External tool rules by file type — one per line: pattern | diff command | merge command (first match wins; empty command falls back to the defaults above)": "按文件类型的外部工具规则——每行一条：模式 | diff 命令 | merge 命令（第一条匹配生效；命令为空则用上面的默认）",
	"Log search index (opt-in: builds .git/headlane/searchindex.json; text search then answers from the index while refs are unchanged)":                         "Log 搜索索引（可选开启：构建 .git/headlane/searchindex.json；引用未变化时文本搜索走索引）",
	"Dialog widths are remembered per dialog (−/+ in the dialog; MyGo dialogs cannot be drag-resized yet).":                                                      "对话框宽度按对话框记住（用对话框里的 −/+ 调整；MyGo 对话框暂时不能拖拽缩放）。",
	"Stash local changes first (including untracked) and keep the stash entry":                                                                                   "先贮藏本地更改（含未跟踪文件）并保留贮藏条目",
	"Reset to remote discards local commits on this branch and makes it exactly match its upstream (fetch + reset --hard).":                                      "重置到远程会丢弃本分支的本地提交，使其与上游完全一致（fetch + reset --hard）。",
}
