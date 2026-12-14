# 入口地图：每个功能从哪里进（Rebased 结构）

2026-12-13 页面结构重构后，Headlane 的窗口照 Rebased（IntelliJ 平台 +
Log 在主编辑区）：

```
顶栏：项目 ▾ | ↙ Update Project… | ↗ Push… | ⎇ 分支 ▾（Branches 弹窗）        ⌕ Search | ⚙ Settings
左 rail：Commit / Project（独立开关，可同时显示）        底部 Log（回 Log 标签页）
左侧工具窗口：Commit（Changes/Unversioned 勾选、message、Commit / Commit and Push…）
             下方 Project（文件树 + 状态徽标）
主编辑区（editor tabs，互斥占满）：
  Log（常驻默认标签页，不可关）：Branches 窗格 | Commits graph | Changed Files / Commit Details
  diff 标签页：本地改动 diff、提交文件 diff、比较 diff
  源码标签页：Project 文件（工作区可编辑+Save）、Annotate、File History
  merge 标签页：三栏合并编辑器
底栏：分支、modified/unversioned 数、选中提交位置、stash/submodule/LFS 计数、upstream ↑↓、操作状态、项目 · HEAD
```

文件行**单击只选中**，保留当前编辑器内容。
双击/Enter、Diff 按钮、⌘D、右键 Open/Show Diff = **固定标签页**。
选中提交只更新 Log 右侧 Changed Files + Commit Details，不跳页、不关 diff。
关标签页回到上一个用过的标签页（通常 Log）。⌘W 关当前标签页（Log 除外），
⌘⌥←/→ 切换标签页，标签页右键可 Pin/Close Others/Close All。

## 功能 → 入口

| 功能 | 入口 |
|---|---|
| Update Project / Push | 顶栏按钮；Git 菜单；⌘T / ⌘⇧K；Push 按钮右侧箭头 → Force Push… |
| Fetch / Fetch…（prune/tags/清理） | Branches 弹窗 Fetch；Git 菜单 Fetch / Fetch… |
| Pull… | Git 菜单 |
| Branches 弹窗（搜索/Recent/Local/Remote/Favourites/分组） | 顶栏分支按钮；Git 菜单 Branches… |
| 分支 checkout/new/rename/delete/merge/rebase/compare/diff-with-worktree/update-ff/favourite | Branches 弹窗子菜单；Log 的 Branches 窗格右键（同一套操作） |
| 删远程分支 | Branches 弹窗远程分支子菜单；Branches 窗格远程行右键 |
| Log 分支过滤 | Branches 窗格单击分支（再点/All 清除）；Log 工具栏 Branch 下拉 |
| Tags 管理 | Branches 窗格 Manage Tags…；Git 菜单 Tags…；Log 右键 New Tag |
| 提交选中/多选操作（checkout revision、新分支/tag、cherry-pick、revert、reset、compare with local、amend message、copy revision、push up to here、undo last commit、fixup/squash into、extract、interactive rebase、bisect 预填） | Log 提交右键菜单 |
| Log 过滤/搜索（Branch/User/Date/文本/正则/大小写/range/path） | Log 标签页工具栏；⌘F / 顶栏 Search（回 Log 并聚焦） |
| Go to Hash/Ref | Log 工具栏 Go to…；Git 菜单 |
| Changed Files → 提交 diff | Log 右侧单击文件（选中）/双击（固定）；Changed Files 头 Annotate/History |
| 本地改动 diff（hunk/行暂存、discard、可编辑本地侧） | Commit 工具窗口单击文件（选中）/双击、Diff 按钮、⌘D、右键 Show Diff（固定） |
| 整文件 stage/unstage | Commit 勾选框；行右键 Stage/Unstage |
| Add（未跟踪加入 Git） | Commit 工具栏 Add；勾选 Unversioned 行 |
| Rollback/Delete | Commit 工具栏 Rollback…；行右键；Git 菜单；⌘⌥Z |
| Changelists（新建/切换 active/移动/拖拽/批量勾选） | Commit 工具栏 ⋯ New Changelist…；组头右键；行右键 Move to Changelist；⌥⇧↑/↓ |
| Group by（Changelist/Directory） | Commit 工具栏 Group by ▾ |
| Stash / Stash Silently / Unstash | Commit 工具栏 Stash Silently + ⋯ 菜单；Git 菜单；Log 中 stash 行右键 Apply/Pop/Drop |
| Shelve / Unshelve（含导出/导入） | Commit 工具栏 ⋯；行右键 Shelve；Git 菜单 |
| Commit / Commit and Push / Commit 选项（amend/author/sign-off/签名/hooks/历史/模板） | Commit 工具窗口底部 + ⚙；⌘K 或分支菜单 Commit… 聚焦消息框，Git 菜单 Commit… 打开提交对话框；⌘⌥K |
| 冲突解决（Conflicts 对话框、三栏 merge、accept side、apply non-conflicting、revert resolution、外部 merge） | 操作横幅 Resolve…；Changes 冲突行 Resolve…；Git 菜单 Resolve Conflicts…；merge 在编辑区标签页 |
| Continue/Abort（merge/rebase/cherry-pick/revert） | 操作横幅 |
| Project 文件源码/Annotate/History | Project 工具窗口单击（选中）/双击、右键 Open/Annotate/File History（固定）；源码标签页内 View/Annotate/History 切换、Lines…（选中行历史） |
| 目录历史 / 文件新建·重命名·删除 / 外部编辑器 | Project 树右键（目录/文件）；Project 头 + |
| .gitignore 添加 / Ignored Files | Unversioned 行右键；Git 菜单 Ignored Files… |
| Compare with Local / Compare with Current / Diff with Working Tree | Log 右键；分支子菜单；结果为比较标签页（✕ Compare 关闭） |
| Compare Two Commits / Compare Folders / 三栏 HEAD·Staged·Local | Git 菜单；Changes 行右键三栏 |
| Patch 创建/应用 | Git 菜单；Log/Changes 右键 |
| Submodules / Worktrees / Git LFS / Sparse Checkout | Git 菜单对应项（对话框） |
| Bisect | Git 菜单 Start Bisect…；Log 右键预填；bisect 横幅 Good/Bad/Skip/Reset |
| Reflog | Git 菜单 Reflog… |
| Remotes（define/edit/remove） | Git 菜单 Define Remote…/Edit Remote…；Settings；Push 无 remote 时引导 |
| Credentials | Git 菜单 Credentials…（只选系统 helper，不存密码） |
| Local History | Git 菜单 Local History… |
| Repository Maintenance（unshallow/deepen/commit-graph/索引） | Git 菜单 |
| Clean Untracked | Git 菜单 Clean Untracked… |
| Incoming 检查 / Apply Chunk / Edit Staged Version | Git Operations 弹窗（⌥`）；Log/Changes 相关右键 |
| Batch Branch Operations / Merge with Options / Clone from GitHub (gh) | Git 菜单 |
| Settings（主题/accent/键位/i18n/protected branches/呈现/确认开关…） | 顶栏 ⚙ → Settings…；File 菜单 Settings…；⌘, |
| Open/Clone/Recent/New Window（多窗口） | 顶栏项目菜单；File 菜单；⌘O / ⌘⇧N |
| Git Operations 弹窗 | ⌥`；Git 菜单 |
| 快捷键帮助 / About / 检查更新 | Help 菜单 |

## 持久化

每次打开或切换仓库，Branches 列表保持收起，点击后才展开。刷新当前仓库保留展开状态。Log 提交行只标出当前分支和标签。

左侧工具窗口、editor 标签页（含预览/固定与参数）、当前标签页、Branches
窗格宽度、Group by、左右分栏、选中提交、树选中：按仓库记
（per-repo layout），并记入 windowState 供下次启动恢复同一仓库。
切仓库先存出仓布局再重置，入仓恢复其布局；已失效的标签页（文件已干净、
冲突已解决）恢复时剪掉。commit message 草稿仍按 changelist 持久化，
watcher 刷新不冲草稿与未保存编辑。
