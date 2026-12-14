package mainpage

import "strings"

// UI localisation — deliberately shallow, but the dictionary
// is wide now (300+ keys, batch 5): main menus, Settings
// (headings, buttons, appearance/keymap/auto-fetch block),
// About/update, the Git Operations popup, shortcut help, the
// operation/error banners, plus dialog titles, buttons,
// section headings and common status strings swept from the
// UI source. Call-site wiring is only partial, though: the
// swept keys match source literals exactly, but many sites
// still pass the bare English string until they are wired
// through L()/lt(), so a key existing here does not mean the
// label renders in Chinese yet. Git's own error text stays
// English (shown verbatim, by design), as does the long tail
// of dialog body copy. The dictionary is keyed by the English
// label itself (including the trailing "…" where the menu
// shows one), so call sites read tr(lang, "Commit…") and an
// untranslated string degrades to the English it already was
// instead of a raw key. Settings.Language carries the choice
// ("", "en", "zh-CN"); "" and "en" are English, the
// long-standing UI language.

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

// zhCNKeyCount reports how many English labels the Simplified
// Chinese dictionary covers. It counts dictionary keys, not
// wired call sites — wiring is partial (see the package
// comment), so this is an upper bound on what can render in
// Chinese, useful for tests and coverage reporting.
func zhCNKeyCount() int { return len(zhCN) }

// a11yState composes a control's label with its disabled state
// and reason for Label()/Tooltip use: an enabled control is
// just its label (any reason is ignored — it does not apply),
// a disabled one reads "Push… (disabled: nothing to push)",
// or "Push… (disabled)" with no reason. An empty label yields
// the state alone. Callers pass already-localised label/reason
// text; the "disabled" marker itself stays English, matching
// git's verbatim error text. A label already carrying the
// composed suffix is returned unchanged.
func a11yState(label string, disabled bool, reason string) string {
	label = strings.TrimSpace(label)
	reason = strings.TrimSpace(reason)
	if !disabled {
		return label
	}
	state := "disabled"
	if reason != "" {
		state += ": " + reason
	}
	if label == "" {
		return state
	}
	suffix := " (" + state + ")"
	if strings.HasSuffix(label, suffix) {
		return label
	}
	return label + suffix
}

// zhCN is the Simplified Chinese dictionary for the main menus,
// key actions, dialog titles/buttons/headings and common
// status strings, keyed by English label. "Git" and "Headlane"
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
	// Batch 5 widening: dialog titles, buttons, headings and
	// common status strings swept from internal/ui source.
	// Keys match source literals exactly; call-site wiring is
	// partial — parent wires L()/lt() at these sites.
	"+ New Branch…":                        "+ 新建分支…",
	"Group by Prefix":                      "按前缀分组",
	"Delete Merged Branches…":              "删除已合并分支…",
	"Favourites":                           "收藏",
	"Recent":                               "最近",
	"Local Branches":                       "本地分支",
	"Remote Branches":                      "远程分支",
	"No branches match":                    "没有匹配的分支",
	"Add to Favourites":                    "添加到收藏",
	"Remove from Favourites":               "从收藏中移除",
	"Delete Remote Branch…":                "删除远程分支…",
	"This is the current branch":           "这是当前分支",
	"The current branch cannot be deleted": "当前分支不能删除",
	"Search branches":                      "搜索分支",
	"Checkout":                             "检出",
	"Checkout branch":                      "检出分支",
	"Compare with Current":                 "与当前分支比较",
	"Show Diff with Working Tree":          "显示与工作区的差异",
	"Update (ff-only)":                     "更新（仅快进）",
	"Unset upstream":                       "取消上游跟踪",
	"Rename…":                              "重命名…",
	"Delete…":                              "删除…",
	"Branch name":                          "分支名",
	"New branch name":                      "新分支名",
	"Force Checkout":                       "强制检出",
	"It is not fully merged. Its commits will no longer be reachable from any branch.": "它尚未完全合并。其提交将无法再从任何分支到达。",
	"Copy Revision Number":                      "复制修订号",
	"Checkout Revision…":                        "检出修订版本…",
	"Checkout Revision":                         "检出修订版本",
	"Reset Current Branch to Here…":             "将当前分支重置到此处…",
	"Reset Current Branch to Here":              "将当前分支重置到此处",
	"New Tag…":                                  "新建标签…",
	"New Tag":                                   "新建标签",
	"Create Tag":                                "创建标签",
	"Tag name":                                  "标签名",
	"Tag message":                               "标签消息",
	"Tag message (optional)":                    "标签消息（可选）",
	"Sign tag":                                  "签署标签",
	"Force tag":                                 "强制创建标签",
	"Push All up to Here…":                      "推送截至此处的所有提交…",
	"Show Repository at Revision…":              "显示该修订版本下的仓库…",
	"Undo Last Commit…":                         "撤销上一个提交…",
	"Extract Changes from This Commit…":         "从此提交中提取更改…",
	"Edit Commit Message…":                      "编辑提交消息…",
	"Interactively Rebase from Here…":           "从此处开始交互式变基…",
	"Fixup Staged Changes into This Commit…":    "将已暂存更改 fixup 到此提交…",
	"Squash Staged Changes into This Commit…":   "将已暂存更改 squash 到此提交…",
	"Start Bisect (this commit good)…":          "开始二分查找（此提交为 good）…",
	"Select a single commit for this operation": "请选择单个提交来执行此操作",
	"Drop Stash…":                               "丢弃贮藏…",
	"Revert Commit":                             "还原提交",
	"Compare with Local":                        "与本地比较",
	"Changes vs Local":                          "与本地的差异",
	"Compare with Base":                         "与基线比较",
	"Compare with Working Tree":                 "与工作区比较",
	"Search commits":                            "搜索提交",
	"All users":                                 "所有用户",
	"Clear filters":                             "清除筛选",
	"Last 7 days":                               "最近 7 天",
	"Last 30 days":                              "最近 30 天",
	"Last 90 days":                              "最近 90 天",
	"Last year":                                 "最近一年",
	"Changed files":                             "已更改文件",
	"Load more":                                 "加载更多",
	"Stash Changes":                             "贮藏更改",
	"Unstash Changes":                           "恢复贮藏",
	"Create Stash":                              "创建贮藏",
	"No stashes":                                "没有贮藏",
	"Stashes":                                   "贮藏列表",
	"Stash message":                             "贮藏消息",
	"Keep index":                                "保留索引",
	"Include untracked files":                   "包含未跟踪文件",
	"Pop Stash":                                 "弹出贮藏",
	"Apply Stash":                               "应用贮藏",
	"Reinstate index":                           "恢复索引",
	"As new branch":                             "作为新分支",
	"Branch name (optional)":                    "分支名（可选）",
	"Drop…":                                     "丢弃…",
	"Drop stash":                                "丢弃贮藏",
	"Clear…":                                    "清空…",
	"Clear stashes":                             "清空贮藏",
	"Create Branch":                             "创建分支",
	"Files in selected stash":                   "所选贮藏中的文件",
	"Nothing to stash: the working tree is clean": "没有可贮藏的内容：工作区是干净的",
	"Open a repository first":                     "请先打开一个仓库",
	"Resolve conflicts first":                     "请先解决冲突",
	"Force Push…":                                 "强制推送…",
	"Set upstream":                                "设置上游",
	"Push tags:":                                  "推送标签：",
	"Current branch":                              "当前分支",
	"Update by merge":                             "通过合并更新",
	"Update by rebase":                            "通过变基更新",
	"Check Incoming (no fetch)":                   "检查传入更改（不获取）",
	"Remote branch":                               "远程分支",
	"Commits to push":                             "待推送提交",
	"Type a valid remote branch name.":            "请输入有效的远程分支名。",
	"Merge the incoming changes into the current branch":       "将传入的更改合并到当前分支",
	"Rebase the current branch on top of the incoming changes": "将当前分支变基到传入更改之上",
	"Define Remote":               "定义远程仓库",
	"Fetch after defining":        "定义后获取",
	"Annotate":                    "标注",
	"Open File":                   "打开文件",
	"File History":                "文件历史",
	"Stage selected lines":        "暂存所选行",
	"Unstage selected lines":      "取消暂存所选行",
	"Side by side":                "并排",
	"Open in External Editor":     "在外部编辑器中打开",
	"Deleted in the working tree": "已在工作区中删除",
	"File content":                "文件内容",
	"Load more versions":          "加载更多版本",
	"Working Tree":                "工作区",
	"Left folder":                 "左侧文件夹",
	"Right folder":                "右侧文件夹",
	"Filter paths":                "筛选路径",
	"Merge…":                      "合并…",
	"Apply Anyway":                "仍然应用",
	"Rebase in progress — Continue or Abort": "变基进行中——继续或中止",
	"Commit message":                         "提交消息",
	"Shelve Changes":                         "搁置更改",
	"Unshelve Changes":                       "恢复搁置",
	"New Changelist":                         "新建变更列表",
	"Changelist name":                        "变更列表名称",
	"Shelf name":                             "搁置名称",
	"Set Active":                             "设为活动",
	"Remove shelf after successful unshelve": "恢复搁置成功后删除搁置",
	"Amend commit":                           "修订提交",
	"Author name":                            "作者名",
	"Sign-off":                               "添加 Signed-off-by",
	"Sign commit":                            "签署提交",
	"Message history…":                       "消息历史…",
	"Recent Projects":                        "最近的项目",
	"Open Repository":                        "打开仓库",
	"Shallow clone":                          "浅克隆",
	"Browse…":                                "浏览…",
	"Submodules":                             "子模块",
	"Worktrees":                              "工作树",
	"Add…":                                   "添加…",
	"Remove…":                                "移除…",
	"Add Submodule":                          "添加子模块",
	"Add Worktree":                           "添加工作树",
	"Lock":                                   "锁定",
	"Unlock":                                 "解锁",
	"Prune…":                                 "清理…",
	"Untrack":                                "取消跟踪",
	"Pointer vs content":                     "指针与内容",
	"Reset Bisect":                           "重置二分查找",
	"Start Bisect":                           "开始二分查找",
	"Apply Patch":                            "应用补丁",
	"Patch files":                            "补丁文件",
	"Stage applied changes":                  "暂存已应用的更改",
	"Nothing was pruned.":                    "没有清理任何内容。",
	"Cherry-Pick":                            "挑选提交",
	"Add to .gitignore":                      "添加到 .gitignore",
	"Preview stale branches":                 "预览过期分支",
	"Pushing":                                "正在推送",
	"Committing":                             "正在提交",
	"Updating":                               "正在更新",
	"Fetching":                               "正在获取",
	"Fetched":                                "已获取",
	"Auto-fetched":                           "已自动获取",
	"Stashing":                               "正在贮藏",
	"Stashed changes":                        "已贮藏更改",
	"Confirm destructive action":             "确认破坏性操作",
	"Reset to remote":                        "重置到远程",

	// Batch 6 round 2: dialog body texts wired through L()/lt()
	// in deepen6.go, deepen2.go (extract hunks), lastgaps.go
	// (three-pane, folder compare, extract, Local History) and
	// changelist.go (shelve/unshelve). Keys with %d/%s are
	// fmt templates; the Chinese keeps the same verbs in the
	// same order. Leading-space keys are sentence suffixes
	// appended to a note.
	"This repository has %d commits. Build the Log search index to make text search faster? It writes .git/headlane/searchindex.json and only runs when you say so.": "此仓库有 %d 个提交。构建 Log 搜索索引以加快文本搜索？它会写入 .git/headlane/searchindex.json，且只在你确认后运行。",
	"Build search index":                  "构建搜索索引",
	"Not now":                             "以后再说",
	"Don't ask again for this repository": "此仓库不再询问",
	"Overwrite %s?":                       "覆盖 %s？",
	"%s already exists. Exporting shelf '%s' will replace it.": "%s 已存在。导出搁置“%s”将替换它。",
	"Overwrite":               "覆盖",
	"Export Shelf":            "导出搁置",
	"Import Shelf":            "导入搁置",
	"Extract Hunks — %s (%s)": "提取代码块 — %s (%s)",
	"Checked hunks leave the HEAD commit and return unstaged; the rest is recommitted with the same message and author. The working tree must be clean.": "勾选的代码块将离开 HEAD 提交并以未暂存状态返回；其余部分以相同的消息和作者重新提交。工作区必须干净。",
	"Hunk %d":               "代码块 %d",
	"Extract Checked Hunks": "提取勾选的代码块",
	"Compare HEAD / Index / Working Tree — %s":            "比较 HEAD / 索引 / 工作区 — %s",
	"A binary side shows no text; text sides still show.": "二进制一侧不显示文本；文本侧仍会显示。",
	"Not in HEAD (new file).":                             "不在 HEAD 中（新文件）。",
	"Not in the index (nothing staged).":                  "不在索引中（未暂存任何内容）。",
	"Missing from the working tree (deleted).":            "工作区中缺失（已删除）。",
	"Index and Working Tree panes are editable (Save buttons below, fingerprint-guarded); HEAD is read-only. Stage hunk moves one Index → Working Tree hunk into the index; Unstage hunk removes one HEAD → Index hunk from it. Line-level staging stays in the Changes diff.": "索引和工作区窗格可编辑（用下方保存按钮，有指纹保护）；HEAD 只读。暂存代码块将一个索引 → 工作区代码块移入索引；取消暂存代码块将一个 HEAD → 索引代码块从索引中移除。行级暂存仍在更改差异中。",
	"Compare two folders, then copy single files across. Nothing is deleted — this is not a sync.": "比较两个文件夹，然后逐个复制文件。不会删除任何内容——这不是同步。",
	"Both folders are needed — fill in left and right, then Compare.":                              "两个文件夹都必填——填好左侧和右侧，然后比较。",
	"Compare failed: %s": "比较失败：%s",
	"%d file(s), %d different. Copy moves one file at a time and never deletes.": "%d 个文件，%d 个不同。复制每次移动一个文件，永不删除。",
	"Copy %s from %s to %s?": "将 %s 从%s复制到%s？",
	"The %s copy of %s will be overwritten. Nothing else is touched, and nothing is deleted.":               "%s 的%s副本将被覆盖。不会触碰其他内容，也不会删除任何内容。",
	"%s does not exist on the %s yet; it will be created. Nothing else is touched, and nothing is deleted.": "%s 在%s尚不存在；将创建它。不会触碰其他内容，也不会删除任何内容。",
	"left":  "左侧",
	"right": "右侧",
	"Check the files to extract from %s '%s'. The remaining files are recommitted with the same message; the extracted files return to the working tree unstaged, ready to commit separately. A non-HEAD commit is split via interactive-rebase edit; if a later commit touches an extracted file the rebase stops for you to resolve or abort. %d of %d file(s) checked.": "勾选要从 %s“%s”中提取的文件。其余文件以相同消息重新提交；提取的文件以未暂存状态返回工作区，可单独提交。非 HEAD 提交通过交互式变基 edit 拆分；若后续提交触及提取的文件，变基会停下来让你解决或中止。已勾选 %d/%d 个文件。",
	" This is a root commit — there is no parent to split against.":                                                                                                   " 这是根提交——没有可拆分的父提交。",
	" The working tree must be clean to split a commit (%d uncommitted change(s) now) — commit or stash them first.":                                                  " 拆分提交要求工作区干净（当前 %d 处未提交更改）——请先提交或贮藏。",
	" This commit touches fewer than two files, so there is nothing to split.":                                                                                        " 此提交涉及的文件少于两个，无可拆分。",
	" Extracting every file would leave an empty commit — leave at least one file behind.":                                                                            " 提取全部文件会留下一个空提交——至少留下一个文件。",
	" This commit has already been pushed — splitting it rewrites published history; the next push will need force-with-lease and anyone who pulled it will diverge.": " 此提交已推送——拆分它会重写已发布历史；下次推送需要 force-with-lease，拉取过它的人将产生分叉。",
	"Stage hunk:":                      "暂存代码块：",
	"Unstage hunk:":                    "取消暂存代码块：",
	"Stage All":                        "全部暂存",
	"Unstage All":                      "全部取消暂存",
	"Save Index Pane":                  "保存索引窗格",
	"Save Working Pane":                "保存工作区窗格",
	"Index":                            "索引",
	"Compare Folders":                  "比较文件夹",
	"Left":                             "左侧",
	"Right":                            "右侧",
	"Compare":                          "比较",
	"Different only":                   "仅显示不同",
	"No file selected.":                "未选择文件。",
	"Copy →":                           "复制 →",
	"Copy ←":                           "复制 ←",
	"Synchronize…":                     "同步…",
	"Copy":                             "复制",
	"Extract Changes from This Commit": "从此提交中提取更改",
	"binary":                           "二进制",
	"Extract Hunks…":                   "提取代码块…",
	"Extract":                          "提取",
	"Local History":                    "本地历史",
	"Snapshots of tracked files, recorded only while Headlane runs — edits saved here and external changes the watcher sees. This is not a backup and does not replace commits.": "已跟踪文件的快照，仅在 Headlane 运行期间记录——包括在此保存的编辑和监视器看到的外部更改。这不是备份，也不能替代提交。",
	"Label for selected snapshot":     "所选快照的标签",
	"Set Label":                       "设置标签",
	"Restore Directory at This Time…": "将目录恢复到此时间点…",
	"Snapshot Now":                    "立即快照",
	"Restore…":                        "恢复…",
	"Restore %s from Local History?":  "从本地历史恢复 %s？",
	"The current %s will be overwritten with the %s snapshot from %s. The current content is snapshotted first (label before-restore, unless it already is the latest snapshot), so this restore can itself be undone from the same list.": "当前 %s 将被 %s 快照（%s）覆盖。当前内容会先快照（标签 before-restore，除非它已是最新快照），因此这次恢复本身也可从同一列表撤销。",
	"Restore": "恢复",
	"A %s is in progress — Continue or Abort it first":             "一个 %s 正在进行——请先继续或中止它",
	"Conflicted files cannot be shelved — resolve them first":      "冲突文件不能搁置——请先解决冲突",
	"Nothing selected to shelve":                                   "未选择要搁置的内容",
	"%d file(s) will be shelved and removed from the working tree": "%d 个文件将被搁置并从工作区移除",
	"On branch %s":                "在分支 %s 上",
	"Name (optional)":             "名称（可选）",
	"Apply to branch %s":          "应用到分支 %s",
	"No shelves":                  "没有搁置",
	"Files in shelf  %d":          "搁置中的文件  %d",
	"Unshelve to changelist:":     "恢复搁置到变更列表：",
	"Arrive unstaged (unchecked)": "以未暂存状态到达（未勾选）",
	"Partial unshelve: %d of %d files — the shelf keeps the rest": "部分恢复搁置：%d/%d 个文件——搁置保留其余部分",
	"Export…": "导出…",
	"Import…": "导入…",
	"A %s is in progress — Continue or Abort it before unshelving.": "一个 %s 正在进行——恢复搁置前请先继续或中止它。",
	"Rename Shelf":       "重命名搁置",
	"Name":               "名称",
	"Delete shelf '%s'?": "删除搁置“%s”？",
	"The shelved changes will be permanently deleted. Unlike a stash, a shelf has no reflog behind it.": "搁置的更改将被永久删除。与贮藏不同，搁置背后没有 reflog。",
	"(current)":                            "（当前）",
	"(no image on this side)":              "（此侧无图片）",
	"Accept Both":                          "接受两侧",
	"Accept Left Chunk":                    "接受左侧块",
	"Accept Right Chunk":                   "接受右侧块",
	"Accept Theirs":                        "接受对方",
	"Accept Theirs (whole file)":           "接受对方（整个文件）",
	"Accept Yours":                         "接受己方",
	"Accept Yours (whole file)":            "接受己方（整个文件）",
	"Advanced":                             "高级",
	"Apply Non-Conflicting Changes":        "应用无冲突更改",
	"As new branch:":                       "作为新分支：",
	"Author (blank = configured identity)": "作者（留空 = 配置的身份）",
	"Bad":                                  "坏",
	"Bad revision:":                        "坏版本：",
	"Batch Branch Operations":              "批量分支操作",
	"Branch:":                              "分支：",
	"Cancel Clone":                         "取消克隆",
	"Check Patch":                          "检查补丁",
	"Checkout…":                            "检出…",
	"Clear Compare":                        "清除比较",
	"Clear":                                "清除",
	"Stage lines":                          "暂存行",
	"Discard lines…":                       "丢弃行…",
	"Unstage lines":                        "取消暂存行",
	"Clear selection":                      "清除选择",
	"Click an annotation to select its commit in the Log": "点击注释可在 Log 中选中其提交",
	"Clone Repository":               "克隆仓库",
	"Commit Options":                 "提交选项",
	"Conflicts":                      "冲突",
	"Copy Hash":                      "复制哈希",
	"Copy to Clipboard":              "复制到剪贴板",
	"Create Patch":                   "创建补丁",
	"Date:":                          "日期：",
	"Deepen":                         "加深",
	"Delete Merged Branches":         "删除已合并分支",
	"Delete on Remote…":              "在远程删除…",
	"Depth:":                         "深度：",
	"Directory:":                     "目录：",
	"Disable / Remove":               "禁用 / 移除",
	"Discard hunk…":                  "丢弃块…",
	"Discard selected lines…":        "丢弃选中行…",
	"Edit Commit Message":            "编辑提交消息",
	"Every branch has its own lane.": "每个分支都有自己的车道。",
	"External":                       "外部",
	"External Merge":                 "外部合并",
	"Fix Line Endings":               "修复行尾",
	"Fix…":                           "修复…",
	"Force Checkout…":                "强制检出…",
	"Force Unlock…":                  "强制解锁…",
	"From Clipboard":                 "从剪贴板",
	"From File…":                     "从文件…",
	"Get This Version…":              "获取此版本…",
	"Git LFS":                        "Git LFS 管理",
	"Go to Hash/Ref":                 "跳转到哈希/引用",
	"Go to…":                         "跳转到…",
	"Good":                           "好",
	"Good revision:":                 "好版本：",
	"History":                        "历史",
	"Ignored Files":                  "被忽略的文件",
	"Init":                           "初始化",
	"LFS pointer":                    "LFS 指针",
	"Lines":                          "行",
	"Lines…":                         "行…",
	"Loading merged branches…":       "正在加载已合并分支…",
	"Lock Worktree":                  "锁定工作树",
	"Lock…":                          "锁定…",
	"Mark Compare Base":              "标记比较基准",
	"Name:":                          "名称：",
	"New File":                       "新建文件",
	"New Folder":                     "新建文件夹",
	"New Window":                     "新建窗口",
	"New Window is unavailable in this context.":                     "此上下文中无法新建窗口。",
	"Next Conflict File":                                             "下一个冲突文件",
	"No LFS tracking patterns declared yet.":                         "尚未声明 LFS 跟踪模式。",
	"No commits match the filters":                                   "没有提交匹配过滤条件",
	"No commits yet":                                                 "尚无提交",
	"No pointer files — every LFS file here holds its real content.": "无指针文件——这里的每个 LFS 文件都是真实内容。",
	"No recent projects yet. Open or clone a repository to begin.":   "尚无最近项目。打开或克隆一个仓库开始。",
	"No reflog entries for this ref.":                                "此引用无 reflog 记录。",
	"No submodules in this repository. Add… clones one in.":          "此仓库无子模块。添加…会克隆一个进来。",
	"Not Now":                     "暂不",
	"Onto:":                       "变基到：",
	"Open as Project":             "作为项目打开",
	"Path:":                       "路径：",
	"Pointer (what git stores)":   "指针（git 存储的内容）",
	"Prune":                       "修剪",
	"Push All up to Here":         "推送全部到此处",
	"Push Rejected":               "推送被拒绝",
	"Push Tag":                    "推送标签",
	"Real content (working tree)": "真实内容（工作区）",
	"Ref:":                        "引用：",
	"Reflog":                      "引用日志",
	"Remote":                      "远程",
	"Remote branch cleanup":       "远程分支清理",
	"Remote:":                     "远程：",
	"Rename / All":                "重命名 / 全部",
	"Rename / Move":               "重命名 / 移动",
	"Rename Changelist":           "重命名变更列表",
	"Repository Maintenance":      "仓库维护",
	"Resolved in this session — Revert Resolution makes a file conflicted again": "本会话已解决——撤销解决会使文件再次冲突",
	"Resolve…":            "解决…",
	"Revert Resolution…":  "撤销解决…",
	"Save to File…":       "保存到文件…",
	"Select":              "选择",
	"Selected Commit(s)":  "选中的提交",
	"Shelve…":             "搁置…",
	"Signing key:":        "签名密钥：",
	"Skip":                "跳过",
	"Stage hunk":          "暂存块",
	"Staged":              "已暂存",
	"Start point:":        "起点：",
	"Stash…":              "贮藏…",
	"Sync":                "同步",
	"Synchronize Folders": "同步文件夹",
	"Tags":                "标签",
	"Template":            "模板",
	"These uncommitted changes will be discarded. This cannot be undone — there is no safety stash.": "这些未提交的更改将被丢弃。此操作无法撤销——没有安全贮藏。",
	"Track":                          "跟踪",
	"Undo Last Commit":               "撤销上次提交",
	"Unshallow (fetch full history)": "取消浅克隆（获取完整历史）",
	"Unshelve…":                      "恢复搁置…",
	"Unstage hunk":                   "取消暂存块",
	"Unstaged":                       "未暂存",
	"Unstash…":                       "恢复贮藏…",
	"Update":                         "更新",
	"Update All":                     "全部更新",
	"User:":                          "用户：",
	"Why ignored?":                   "为什么被忽略？",
	"Working Changes":                "工作区更改",
	"Write Commit-Graph":             "写入提交图",
	"protected — kept":               "受保护——保留",
	"pushed":                         "已推送",
	"to":                             "到",
	"↑ Change":                       "↑ 上一处更改",
	"↑ Previous Conflict":            "↑ 上一个冲突",
	"↓ Change":                       "↓ 下一处更改",
	"↓ Next Conflict":                "↓ 下一个冲突",
	"✕ Compare":                      "✕ 比较",
	"Changed Files":                  "已更改文件",
	"Commits":                        "提交列表",
	"Diff":                           "差异",
	"Add":                            "添加",
	"Group by ▾":                     "分组 ▾",
	"Branches ⟩":                     "分支 ⟩",
	"Manage Tags…":                   "管理标签…",
	"No tags":                        "无标签",
	"Show Project Window":            "显示项目窗口",
	"Show Diff":                      "显示差异",
	"Close Window":                   "关闭窗口",
	"Close Editor Tab":               "关闭编辑器标签页",
	"Next Editor Tab":                "下一个编辑器标签页",
	"Previous Editor Tab":            "上一个编辑器标签页",
	"↙ Update Project…":              "↙ 更新项目…",
	"↗ Push…":                        "↗ 推送…",
	"⌕ Search":                       "⌕ 搜索",
}
