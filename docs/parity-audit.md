# Rebased vs Headlane 完整对照审计

审计日期：2026-12-12（2026-12-13 更新：Rebased 页面结构重构后新增「页面结构」一节，并修正受影响行；功能矩阵分母不变）。基准：Rebased 1.1.13（DetachHead，IntelliJ 平台 Git 客户端；其 README 自述为「IntelliJ IDEA Community Edition 的全部 Git 功能」加自有 UI 调整，剥离其余 bundled 插件）。Headlane：main `868ec78` + 本里程碑，Go + MyGo v1.0.0-beta.11，约 26,215 行非测试 Go + 16,397 行测试（367 个 Test 函数），系统 git CLI 引擎。

## 结论先行

**Headlane 没有复刻完 Rebased，更不是工业级/企业级产品。** 本表 118 项中，剔除不适用 1 项后分母为 117 项（sparse 已实现并计入，口径同 worktree 等）：有* 97 项（83%）、浅 18 项（15%）、没有 2 项（2%）。分母变化说明：worktree、LFS、bisect、reflog 四项此前因 Rebased 1.1.13 一侧未核实而排除；本里程碑 Headlane 已实现，改按当前 IntelliJ/标准 git 行为计入分母，Rebased 一侧仍未核实并在行内注明——这是口径变化，不是凭空多出功能。「有*」的星号是关键限定：实现并有无头测试，但 **Mac 真机从未验证**——滚动手感、布局、弹窗、diff 观感全部未知。此前「操作清单走完了」的说法只覆盖了自选的里程碑清单，不等于 Rebased 对等，特此更正。

## 方法与状态定义

- Headlane 侧：逐文件读代码盘点（证据列给文件/函数），缺失项以全仓关键词搜索确认。
- Rebased 侧：Rebased 仓库 README/releases + JetBrains IntelliJ Git 官方文档；Rebased 剥离 IDE 功能，故代码智能类标「不适用」；1.1.13 具体有无无法核实的标「未核实」，不猜。
- **有***：已实现且有测试（无头），Mac 未验。**浅**：有，但深度明显不及 IntelliJ。**没有**：无此功能。**未核实**：Rebased 1.1.13 一侧无法核实（Headlane 一侧的缺失见证据列），不计入分母。百分比只统计分母内项目，且每项等权——日常高频项缺失（如部分暂存、blame）的实际影响大于百分比所示。

## 功能矩阵

### 项目与仓库

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Clone 仓库（URL/托管服务） | 有 | 有* | git/clone.go Clone；ui/projects.go Clone 对话框；deepen3 ListGitHubRepos 经 gh CLI 列自己仓库（不存 token）填 Clone 对话框 | 无 GitLab/组织仓库浏览；凭据靠系统 helper/SSH/gh，失败原文显示 |
| Init 新仓库 | 有 | 有* | git/clone.go Init；打开普通文件夹弹 Create Git Repository |  |
| 打开已有仓库（子目录解析到根） | 有 | 有* | git.go Open；ui/projects.go Open 对话框（路径+原生目录选择器）、welcome 屏 | 单窗口切换项目，非 IntelliJ 多窗口 |
| 最近项目/项目切换 | 有 | 有* | config RecentProjects（上限 12、持久化）；welcome 列表（缺失标记+移除）、File>Open Recent、顶栏项目菜单；切换全量重置每仓库状态 | 无多窗口；缺失条目不自动清理（手动移除，同 IntelliJ 灰显） |
| 多仓库/多 root 同窗口 | 有 | 浅 | File > New Window（CmdOrCtrl+Shift+N，可自定义）：每窗口独立 App（welcome/选仓库，状态/watcher/对话框隔离），原生菜单跟随焦点窗口（OnFocus 装菜单，未聚焦窗口 notifyMenu 不抢），关窗 Dispose；同仓库双开靠 git 锁+watcher 刷新（batch7） | 无同窗口多 root、无跨仓库同步操作；settings.json 多窗口 last-writer-wins；窗口标题不带项目名 |
| Shallow clone / Unshallow | 有 | 有* | Clone Shallow+Depth；Repository Maintenance 显示 shallow 深度/边界/remote、Unshallow、Deepen by N、partial-clone promisor/filter 展示（git/deepen2_perf.go，file:// 浅克隆实测） | partial filter 只展示不改；本地路径 clone 时 git 忽略 depth（原文警告） |
| .gitignore 管理（忽略文件） | 有 | 有* | git/ignore.go（IgnoreChoices 精确/同名/扩展名/整目录、根与子目录 .gitignore、glob 转义、CheckIgnore -v 解释、IgnoredFiles）；ui/everyday.go Add to .gitignore 对话框（Unversioned 行右键）+ Ignored Files 视图（点选看哪条规则忽略、任意路径 Why ignored） | 无 .gitignore 模板生成、无全局 ignore 编辑 |
| 文件监听自动刷新 | 有 | 有* | internal/watch（fsnotify，250ms 防抖，忽略目录跳过，4096 目录上限）；ui/watch.go 队列（操作/对话框期间排队） | Mac kqueue 未验；忽略列表为启动快照；超上限深层改动需手动 ↻ |
| 项目文件树+状态徽标 | 有 | 有* | buildTree/projectTree+徽标；右键 Open/Annotate/File History/Rename·Delete·New（tracked 走 git mv/git rm staged、untracked 磁盘移动、不覆盖、symlink 父目录拒绝）、Open in External Editor（Settings 命令） | 工作区源码标签页可编辑+Save（磁盘已变/符号链接拒绝）；revision 视图只读；无改动行标记 gutter |

### Commit 面板

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Changes/Unversioned 列表+计数 | 有 | 有* | git.go Status/ParseStatus；mainpage commitPanel |  |
| 整文件暂存/取消暂存（勾选） | 有 | 有* | ops.go Stage/Unstage |  |
| 部分暂存：按 hunk | 有 | 有* | git/partial.go StageHunk/UnstageHunk/DiscardHunk（生成 patch + git apply --cached/--reverse，指纹防过期）；ui/changes.go hunk 列表；混合勾选框表示部分暂存 | 新建/删除/重命名/模式变更/二进制/>4MiB/未跟踪/冲突整文件 only（明示原因）；Mac 未验 |
| 部分暂存：按行 | 有 | 有* | git/partial.go LineSelection（old/new 多 range 混合、全局行号跨 hunk）Stage/Unstage/DiscardLinesSelection，no-newline marker 按两侧末行状态重导（字节级矩阵测试）；ui/changes.go gutter 双侧累积选区+Clear+Discard 确认 | gutter 拖选手感 Mac 未验 |
| 三栏 Compare HEAD/Staged/Local 可编辑暂存 | 有 | 浅 | ThreePaneCompare 三侧对照 + 整文件 Stage/Unstage All + 栏下逐 hunk Stage（指纹校验）；staged 侧可经 Edit Staged Version 对话框编辑写回 index（git/deepen4_apply.go WriteStagedContent，指纹防覆盖、保 mode） | Index/Working 栏内可编辑+Save（指纹守卫，HEAD 只读）；逐 hunk stage/unstage 均在栏下（batch6） |
| Changelists（命名分组独立提交） | 有 | 浅 | git/changelist.go（持久化、active、移动、每 list 草稿、CommitScoped 临时 index）；git/deepen_cl.go Stage/UnstageChanges 批量勾选；ui 头菜单 Check/Uncheck All + Commit Changelist (stage all) 显式动作 | 仍建立在 index 模型上：普通 Commit 只提交已勾选（stage-all 是显式动作非默认语义）、staged/unstaged 两部分不能分属两 list、拖拽移动已有（DragRows→header OnDrop，batch6）+ 右键多选 + Alt+Shift+↑/↓ |
| Shelve/Unshelve | 有 | 浅 | git/shelve.go + deepen_cl.go UnshelveWithOptions（逐文件 partial、unstaged 到达：plain apply 优先、HEAD 移动走 --3way 后 unstage 且已暂存目标拒绝、RenameShelf）；ui 逐文件勾选+Arrive unstaged+Rename | shelf 导出/导入单文件 zip 可跨 clone（batch6，校验防 zip-slip/bomb）；逐文件 diff 已有 |
| Commit 勾选文件+message 守卫 | 有 | 有* | ops.go Commit；ErrEmptyMessage/ErrNothingStaged |  |
| Commit and Push… | 有 | 有* | ui/sync.go 经 Push 对话框 |  |
| Amend（追加改动到已有提交） | 浅 | 有* | commitopts.go CommitOptions.Amend；CommitScopedWithOptions 临时 index 只折入 active list 已暂存（含部分暂存），无暂存时改消息；ui/commitopts.go 齿轮对话框预填 HEAD 消息、已推送警告 | 非 HEAD 靠 rebase reword（同 IntelliJ） |
| Author 覆盖 | 有 | 有* | CommitOptions.AuthorName/Email（校验、--author）；齿轮对话框，持久化 settings |  |
| Sign-off trailer | 有 | 有* | CommitOptions.SignOff（-s，committer 署名）；齿轮对话框，持久化 |  |
| GPG 签名配置与状态显示 | 有 | 有* | git/signing.go SigningKeys（gpg --list-secret-keys 解析/SSH ~/.ssh/*.pub、configured 标记）；CommitOptions.SigningKey -S<key>、TagOptions -u；Commit.Signature/Signer（%G?/%GS 全 log 路径）Log 作者列徽标+详情；齿轮 key 下拉 override 持久化 | 无生成/import key、X.509 不列 key；%G? 每签名提交一次 gpg 子进程、全签名页加载较慢无缓存；SSH 签名无 allowedSignersFile 时 git 报 N |
| Commit message 历史/模板 | 有 | 有* | RecentCommitMessages（近 20 条去重）+ CommitTemplate（commit.template，剥注释）；齿轮对话框历史下拉+Template 按钮 |  |
| Git hooks 运行与开关 | 有 | 有* | 系统 git 自动跑 hook；CommitOptions.NoVerify（--no-verify）齿轮 Advanced 区带警告、不持久化、提交后重置 | hook 失败原文错误；无 hook 管理 UI |
| Before-commit 检查（reformat/检查/跑测试） | IDE 功能，Rebased 已剥离 | 不适用 | Rebased 移除语言插件 | 代码智能类，不属 Git 客户端 |
| Rollback/Discard 未提交改动 | 有 | 有* | git/partial.go Rollback（restore HEAD 双侧、staged-new/rename 删除、冲突拒绝）；ui/changes.go 行右键菜单+多选+确认对话框逐文件列明、明示不可撤销无安全 stash；Discard hunk 同确认 | merge/rebase 等操作进行中拒绝（先 Continue/Abort）；无安全 stash 兜底 |
| Clean untracked / 删除未跟踪 | 有 | 有* | git/deepen3.go CleanPreview/CleanSelected（untracked+ignored 预览含大小/嵌套 repo、整单复查拒绝、symlink 不跟随）；ui Clean 对话框确认后逐行/全部删 |  |
| Commit 面板内看单文件 diff | 有 | 有* | ui/changes.go+editor.go：单击 Changes/Unversioned 行在主编辑区开 diff 预览标签页整屏顶掉 Log（双击/Diff/⌘D 固定），Unstaged（Index→Working Tree）/Staged（HEAD→Index）双侧切换并标注，部分暂存明示；二进制/>4MiB 守卫；watcher 外部编辑自动刷新、文件变干净自动关标签页 | 单击预览为已定语义（IntelliJ 默认双击开 diff、单击预览可设）；Mac 未验 |
| Stash Silently | 有 | 有* | git/stash.go StashSilently（tracked+untracked、自动消息含分支与时间）；Git 菜单/Operations popup 一键 |  |

### Diff

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 提交文件列表+diff | 有 | 有* | Log 右侧 Changed Files + Commit Details；单击文件开提交 diff 标签页（editor.go commitDiffPanel）；files.go CommitFiles/FileAt | 选中提交不自动选文件（IntelliJ 同）；Mac 未验 |
| Side-by-side / unified 切换 | 有 | 有* | ui/diffbar.go 共享选项条（三表面统一）：editor DiffSplit/DiffUnified+Connectors 同步滚动、选项持久化 | Mac 未验 |
| 可编辑 diff（改本地侧/回滚 chunk） | 有 | 有* | unstaged 本地侧可编辑+Save（磁盘已变拒绝、watcher 不冲、symlink 不可编辑）；staged 侧 Edit Staged Version 写回 index（hash-object+update-index 保 mode、指纹拒绝过期、binary/LFS/symlink/unmerged 拒绝）；Discard hunk/line reverse apply；HunkActions Revert/Keep | staged 编辑在独立对话框非三栏栏内；Mac 未验 |
| Apply/Append chunk 跨栏 | 有 | 有* | git/deepen4_apply.go CommitFileHunks/ApplyCommitChunk：提交 diff 逐 chunk Apply 到工作区（plain→3way 预检，冲突不动树、永不 stage、already-present 明示）/Append 追加 added 行；指纹防过期；root/merge 第一父；ui Apply Chunk 对话框 | 3way 冲突不进 merge tool（报错不动树）；binary/rename/mode chunk 拒绝 |
| 空白/高亮粒度/折叠未改动/同步滚动选项 | 有 | 有* | diffbar 选项条：空白 Show/-w/-b（git/difftext.go LCS 对齐，显示原文；空白忽略时部分暂存禁用明示）、行内高亮 Word/Char/None、Wrap、All context 折叠、F7/Shift+F7 上下 change+计数 | 大文件空白对齐走归一化回退；Mac 未验 |
| Compare with Local（提交 vs 工作区） | 有 | 有* | logops.go CompareFiles |  |
| 任意两提交比较 | 有 | 有* | git/deepen3.go CompareCommits（-M、A/M/D/R+numstat）；ui Compare Two Commits 对话框 | 文件级列表，无逐文件 diff 跳转 |
| 文件夹比较/同步 | 有 | 有* | CompareFolders SHA-256 比较 + Synchronize 计划（newer wins、等时冲突永不执行、空目录、copy 预勾选/delete 永不预勾选且应用前逐条列明确认、保 mtime） | 无三方基线（单侧文件默认 copy，删除需手动翻行勾选）；权限位不比较 |
| 外部 diff 工具 | 有 | 有* | LaunchExternalDiff + 预设注册表 + 按文件类型规则（pattern | diff | merge，第一条匹配，** 跨目录）；外部 merge 工具（stage1/2/3 临时文件、{merged} 真实文件、无 shell、Conflicts 对话框入口，解决后手动 Mark as Resolved） | 工具退出后不自动 stage/标记（刻意，人工确认） |
| 二进制/大文件 diff 守卫 | 有 | 有* | >4MiB 占位；PNG/JPEG/GIF 图片 diff（side-by-side/swipe/onion+尺寸/字节数，三表面统一） | WebP/BMP 不可解码占位明示；SVG 按文本 diff |

### Log 与 Graph

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 全分支 Log+Graph lane | 有 | 有* | git.go LogPage 分页（首屏 500，Load more 追加，lane 按累计重算）；internal/graph Compute | MyGo Table 无滚动位置，分页为显式按钮而非滚动渐进 |
| 分支/tag 标签、HEAD 高亮 | 有 | 有* | decorations 解析；graph.go |  |
| 过滤：Branch/User/Date/文本搜索 | 有 | 有* | ui/logfilter.go | 过滤时 graph 只画节点 |
| 正则/大小写/range 过滤、Go to Hash | 有 | 有* | Regex/Case + Range（A..B/A...B，端点解析为 hash 防注入）+ Path（字面 pathspec，目录=子树，已删文件可查）工具栏输入，全 AND；Go to Hash/Ref | stash 行不参与 range/path（内存匹配仅文本/作者/日期） |
| 排序（Author/Date/Description） | 有 | 有* | mainpage.go sorted | 乱序时 graph 节点 only |
| IntelliSort/引用紧凑显示等呈现设置 | 有 | 浅 | 呈现设置持久化 + blame 列开关 + 主题/accent + graph 颜色主题（default/colorblind/muted/vivid）/lane 宽/ref 标签样式（pill/plain/bracket）/Log 列显隐/行密度/UI 字号/tab 宽（config/deepen5.go） | 仍为子集（密度/字号下次启动生效），IntelliJ 几十项仍更多 |
| Graph 键盘导航（父/子跳转） | 有 | 有* | Alt+Up 父/Alt+Down 子（View 菜单+快捷键），父提交自动翻页加载后选中 | MyGo Table 无滚动 API，选中不滚到行（同 Go to Hash） |
| Show Repository at Revision | 有 | 有* | Log 右键 Show Repository at Revision…：ls-tree 树（可过滤）+ 只读文件内容 | 上限 10000 条目；二进制/超大只标注 |
| Log 索引加速过滤/历史 | 有 | 浅 | 作者索引 + commit-graph opt-in + Log 倒排索引（opt-in 显式构建 .git/headlane/searchindex.json，refs 指纹失效，v2 trigram 子串匹配（fix 命中 fixes，CJK 子串，<3 字符非 CJK 词回退 walk）+ 增量刷新复用未变提交分词（RefreshSearchIndexIfStale）+ opt-in 自动刷新；2k 提交 2032 tokens/1150 trigrams/1.3MB、搜索 ~65ms | 索引仍 opt-in（IntelliJ 自动）；短词回退 walk |
| Stash 条目进 Log | 有 | 有* | insertStashes；Apply/Pop/Drop 右键 | stash untracked 文件不在 Log diff |

### Branches 与 Tags

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Branches 弹窗（搜索/Recent/Local/Remote） | 有 | 有* | ui/branches.go branchesMenu，含 Favourites 区与前缀分组 |  |
| Checkout 本地/远程（建 tracking） | 有 | 有* | branches.go Checkout/CheckoutRemote |  |
| Smart/Force Checkout（脏树处理） | 有 | 有* | git/checkout.go CheckoutConflicts/SmartCheckout/ForceCheckout；ui/checkout.go 对话框列冲突文件，Smart=stash（含 untracked）→checkout→apply --index，冲突保 stash 并在横幅点名、进 merge tool；Force 二次确认列文件后 switch -f；本地/远程/新分支/revision 全入口 | 相同内容 untracked 靠 identical 判定干净收尾；Mac 未验 |
| New Branch（从分支/提交，可选 checkout） | 有 | 有* | NewBranch；Log 右键 | 无名字前缀建议 |
| Rename 分支 | 有 | 有* | RenameBranchWithUpstream + Rename 对话框 Unset upstream 勾选 |  |
| Delete 分支（未合并确认） | 有 | 有* | DeleteBranch safe-first | 无删除后恢复通知、无顺带删远程 |
| Merge/Rebase into/onto 当前分支 | 有 | 有* | MergeBranchWithOptions --no-ff/--squash/message（message 蕴含 no-ff）+ Merge with Options 对话框 | rebase into 选项仍基础 |
| Compare with Current / Diff with Working Tree | 有 | 有* | compare.go CompareBranch tip-to-tip | 无 Swap Branches |
| Favourite 分支/按前缀分组 | 有 | 有* | 按仓库持久化收藏（settings.json），弹窗 Favourites 区+★；Group by Prefix 开关持久化 |  |
| 批量分支操作 | 有 | 有* | Delete Merged 多选 + Batch Branch Operations 对话框多选 Push（显式 refspec、不 force、不设 upstream）/Update ff-only，成功与失败聚合报告 | 无批量 merge/rebase（IntelliJ 亦无） |
| Tag 创建（轻量/annotated） | 有 | 有* | CreateTag；Log 右键 |  |
| Tag 管理（列表/删除/checkout/merge/单推） | 有 | 有* | git/tags.go（列表 peeled/annotated、CreateTagWithOptions 签名/force、删本地/远程、单推 refs/tags/<name>、checkout detached、merge）；ui/everyday.go Tags 对话框 + New Tag 签名/force 勾选 | 无 tag 推送后自动 fetch 校验 |
| Incoming/outgoing 计数与未 fetch 提示 | 有 | 有* | upstream ↑↓ + CheckIncoming（ls-remote 不 fetch、不动 tracking ref，incoming/diverged/behind 判定）+ Incoming 对话框与指示；auto-fetch 可选 | 无后台定时 ls-remote 轮询（手动检查/auto-fetch） |

### 历史编辑

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Cherry-pick（多选/merge mainline） | 有 | 有* | logops.go CherryPick | 无 cherry-pick 选中文件到 changelist |
| Revert 提交（多选） | 有 | 有* | logops.go Revert | 无 revert 选中改动 |
| Reset soft/mixed/hard/keep+预览 | 有 | 有* | ResetTo/ResetPreview |  |
| Interactive Rebase（pick/reword/edit/squash/fixup/drop/重排） | 有 | 浅 | rebase.go + InteractiveRebaseMerges（--rebase-merges label/reset/merge -C todo，merge 拓扑保留、段内 reorder、reword/drop、onto/keep-empty/root/嵌套 merge 实测）；ui 自动路由 | 拖拽重排已有（List.Reorder，batch6）；graph 预览已有（结果 lane 顺序/drop/fold 标记，PreviewInteractiveRebase）；merge 在范围内不支持 squash/fixup/edit/autosquash/update-refs（明示拒绝）；octopus/criss-cross 拒绝 |
| Rebase 选项（--onto/autosquash/update-refs/keep-empty） | 有 | 有* | RebasePlan Onto/Autosquash/UpdateRefs/KeepEmpty；AutosquashSteps（fixup!/squash!/amend! 匹配与重排）；ui/rebase.go Onto 输入+三勾选 | onto 为文本输入，无分支选择器 |
| Squash/Fixup 选中提交（Log 直接） | 有 | 有* | git/rebase_ext.go FixupCommit（仅 staged）+ SquashIntoCommit（fixup 提交+autosquash rebase，脏树先拒不留半成品）；Log 右键 Fixup/Squash Staged Changes into This Commit… 确认对话框 | 作用于 staged 改动，非多选提交合并（那走 interactive rebase） |
| Undo last commit 到 changelist | 有 | 有* | Log HEAD 右键 Undo Last Commit…：soft reset（root 删 ref 保 index，detached root 拒绝），文件入 active changelist、message 成草稿，已推送警告 | merge HEAD 拒绝 |
| Drop/Extract 选中改动拆分提交 | 有 | 有* | Extract 整文件任意分支内提交（非 HEAD 走 interactive-rebase edit 自动化，冲突停横幅可 Continue/Abort，已推送警告）+ HEAD 逐 hunk Extract（reverse-apply 到 index、抽出部分 unstaged、失败软回滚） | root/merge 提交拒绝；后续提交触及抽出文件时需先移走抽出文件再 Continue（错误明示） |
| Edit commit message（未推送） | 有 | 有* | HEAD amend；祖先 reword |  |
| Checkout Revision（detached） | 有 | 有* | CheckoutRevision+确认 |  |
| Continue/Abort（merge/rebase/pick/revert） | 有 | 有* | OperationState/Abort/Continue banner |  |
| Copy Revision Number | 有 | 有* | 剪贴板 |  |

### Stash

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Stash（message/keep-index/include-untracked） | 有 | 有* | stash.go StashPush |  |
| Unstash 列表/预览/Pop/Apply/Reinstate | 有 | 有* | StashApply；ui/stash.go |  |
| Stash as new branch / Drop / Clear | 有 | 有* | StashBranch/Drop/Clear |  |
| Stash diff 与本地比较选项 | 有 | 有* | git/lastgaps.go StashDiffVsWorking/StashFilesVsWorking（stash 树 vs 工作区）；Unstash 对话框 Compare with Working Tree 开关 | untracked 不在比较内（git diff 语义） |

### Push/Pull/Fetch

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Push 对话框（目标/upstream/tags/force-with-lease） | 有 | 有* | sync.go PushTo/PreviewPush；ui/sync.go |  |
| Push All up to Here / 预览每提交 | 有 | 有* | Log 右键 Push All up to Here… 预览 upstream..目标提交，显式 refspec 推送不 force 不设 upstream | 目标须在 HEAD 已加载历史内 |
| Force push 保护（protected branches） | 有 | 有* | config IsProtected + Settings 执行方式 Warn/Block：Block 时 force push/硬重置/删分支（本地+远程）/interactive rebase/reset-to-remote 直接拒绝并说明 | 无 GitHub 规则同步（本地模式） |
| Push 被拒后自动 Update 流程 | 有 | 有* | git.IsPushRejected 识别 non-fast-forward；ui/sync.go+everyday.go Push Rejected 对话框：Update（记忆方法）后重试同一 push，Not Now 才进横幅；绝不自动 force |  |
| Update Project（merge/rebase/reset-to-remote） | 有 | 有* | PullWith merge/rebase + ResetToRemote（fetch+reset --hard，dirty 先 stash 含 untracked 并保留条目/拒绝、protected block 守卫、确认对话框）+ Incoming 检查入口 | 无独立 Update Info 页（结果在状态栏/横幅） |
| Pull 对话框（选 remote/分支/选项） | 有 | 有* | git/sync_ext.go PullFrom（remote/分支显式、merge/rebase/ff-only、no-commit、squash、组合校验）；ui/everyday.go Pull 对话框 |  |
| Fetch / 自动后台 fetch | 有 | 有* | Fetch --all/--prune/--tags + AutoFetchMinutes ticker（仅 fetch、busy 跳过、永不 merge） |  |
| 更新单个非当前分支 | 有 | 有* | 分支子菜单 Update (ff-only)：fetch upstream refspec 到本地分支，非 ff 原文拒绝；current/worktree 占用拒绝 |  |
| Remote 管理（define/edit/remove） | 有 | 有* | AddRemote + deepen3 SetRemoteURL/RenameRemote/RemoveRemote + Edit Remote 对话框（remove 确认） |  |
| 删远程分支 | 有 | 有* | DeleteRemoteBranch+确认 |  |

### 冲突解决

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Conflicts 对话框 Accept Yours/Theirs/Merge | 有 | 有* | ui/merge.go | 无 Resolve All Simple |
| 三栏 Merge tool 逐 chunk accept | 有 | 浅 | git/merge.go ParseChunks/ApplyResolution | 自由滚动轮询同步（batch7：50ms 轮询三栏 ScrollY、领跑栏传播、基线重置防反馈；等偏移非行对应，长文件语义漂移，chunk 导航仍精确）；中心非 base 起点 |
| Merge tool extras（apply non-conflicting/queue/revert resolution） | 有 | 有* | Conflicts 对话框 Apply Non-Conflicting（stage 相等侧）、解决后自动打开下一冲突文件、已解决列表 Revert Resolution（守卫防误删干净文件） | 已解决追踪仅本 session；rename/stash-pop 冲突 revert 拒绝 |
| 二进制/delete-modify/子模块冲突选边 | 有 | 有* | side-choice+原因 |  |
| CRLF 警告与修复 | 有 | 有* | Commit 面板 CRLF 横幅（check-attr eol、autocrlf/eol 标注）+ Fix… 确认后 git add --renormalize | 扫描上限 2000 候选 |

### Blame 与文件历史

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| Annotate/Blame | 有 | 有* | git/blame.go Blame（--line-porcelain -M -C，rename 跟随，未提交行标注）；ui/fileview.go 分组标注+年龄着色，点击选 Log 提交；工作区与指定 revision 两种 | MyGo 编辑器 gutter 无文本列，标注为行列表（无语法高亮、长行截断）；Mac 未验 |
| Blame 选项（-w/-M/-C/隐藏 revision） | 有 | 有* | BlameWithOptions -w/-M/-C/-C -C（Settings 开关）+ 作者/日期/revision 列显示开关持久化；空白重排/移动块归属实测 | annotate 仍行列表非编辑器 gutter（MyGo 限制） |
| 文件历史（版本列表+diff 预览） | 有 | 有* | git/blame.go FileHistory（log --follow -M + numstat，rename 链、分页）；ui/fileview.go 版本列表+逐版 diff、与本地比较、标记 compare base 两版比较 | Mac 未验 |
| 目录历史/选中代码历史 | 有 | 有* | 树目录右键 Directory History…；文件查看器 History for Lines…（git log -L 行范围） |  |
| Get from Revision / 与本地比较单文件 | 有 | 有* | git/blame.go RestoreFile（原子写、保留可执行位、版本无此文件则删除）；历史面板 Get This Version… 确认框明示丢失未提交改动；Compare with Local | Mac 未验 |
| Local History（IDE 本地历史） | Rebased 有（release notes 提及） | 浅 | 快照 .git/headlane/localhistory + Set Label（改名/清空）+ Restore Directory at This Time（每路径取该时点前最新快照、当前内容先快照、未记录文件不动） | 只记录 Headlane 运行期间观察到的改动（IntelliJ 全程 VFS）；非备份 |

### 高级仓库

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 子模块管理（init/update/状态） | 部分（clone 递归+注册 root 已核实，日常管理未核实） | 有* | git/submodule.go（.gitmodules+index gitlink+status 前缀合并状态、init/update/sync/add/remove、递归、流式进度）；ui/advanced.go Submodules 对话框、状态栏计数、Commit 面板标记、Open as Project；打开仓库绝不 auto-init，生产代码不设 protocol.file.allow | 无 update --remote 跟踪远端分支、无 foreach；gitlink 冲突并入 dirty 标签；项目树无子模块徽标 |
| Worktree 管理 | 当前 IntelliJ 有；1.1.13 平台版本未核实 | 有* | git/worktree.go（list --porcelain -z、add 既有/新分支/detached、remove 引擎拒绝 main/current、locked 双 --force、lock/unlock、prune dry-run 预览）；ui/advanced.go Worktrees 对话框、Open 切换全量重置、dirty 删需显式 Force 勾选；changelist/shelve 的 .git/headlane per-worktree 隔离有测试 | 无 repair/move；切换为单窗口换项目，非多窗口 |
| Git LFS 管理 UI | 未核实（JetBrains 文档无） | 浅 | git/lfs.go + lfs_ext.go（track/untrack、locks --json/文本回退、lock/unlock/force、LFSContentDiff pointer vs 工作区真实内容有界）；ui/advanced.go 对话框全套+缺工具禁用；pointer 文件 hunk/编辑拒绝 | 无 migrate（刻意：历史重写）；子目录 .gitattributes pattern untrack 可能不匹配（原文报错）；pointer 对照为双栏对话框非共享 diff 表面；locks 刷新同步、慢服务器拖慢打开 |
| Sparse/partial clone | 未核实 | 有* | git/deepen3.go sparse-checkout init/set/add/disable（cone/non-cone、pattern 校验）+ partial-clone promisor/filter 展示；ui Sparse 对话框 | Rebased 一侧仍未核实；clone 时 filter 选项未做 |
| Bisect UI | 未核实（无官方文档） | 有* | git/bisect.go（start 拒 dirty/操作进行中、good/bad/skip、候选数与步数、first bad 判定、reset 回原分支）；ui/advanced.go Start Bisect 对话框、Log 右键预填 good、bisect 横幅 Good/Bad/Skip/Reset | 无 bisect run（GUI 里执行任意命令，刻意不做）；skip 致多候选时无法点名单一 first bad（同 git） |
| Reflog 浏览/恢复 | 未核实（无官方文档） | 有* | git/reflog.go（HEAD/分支 reflog、selector/action/subject/date、gc 过期配置行）；ui/advanced.go Reflog 对话框：Checkout Revision/Reset to Here/Cherry-Pick/Copy Hash 复用既有流程 | 列表上限 200 条（明示）；无 reflog expire 手动清理 |
| Patch 创建/应用/剪贴板 | 有 | 有* | git/patch.go（format-patch 单提交/范围含根提交、工作区 patch 含 untracked/binary、apply --check/--numstat、--3way/--index 经 stdin）；ui/advanced_patch.go Create/Apply 对话框（预览、复制剪贴板、存文件、从文件/剪贴板/粘贴、check 后 apply、3way 冲突进 merge tool）、Log/Changes 右键入口 | 多选范围含中间提交（明示）；无 patch 逐文件勾选应用 |

### 凭据/设置/快捷键

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 凭据管理（Keychain/helper/SSH） | 有 | 浅 | 系统 git helper 被动；GIT_TERMINAL_PROMPT=0 | deepen3 CredentialInfo/SetCredentialHelper（helper 列表含 per-host、SSH 公钥名、gh 状态、只选已知 helper）+ Credentials 对话框；无 Keychain 条目浏览/密码输入（刻意不存） |
| Settings（Git 路径/选项全集） | 有 | 浅 | config 全集 + deepen4/5 块（确认开关×4/fetch-push 默认/commit cleanup/呈现深度/索引自动刷新/per-repo layout）；Settings 分区对话框 | IntelliJ 仍更多（无 SSH 变体/代理/hook 路径等） |
| 快捷键体系（Commit/Push/Update/Rollback 等） | 有 | 有* | 21 action keymap 自定义（冲突检测保留默认并报错、none 解绑、保存即时重注册、菜单加速键同步）+ F7/Shift+F7；含 Project ⌥1/Commit ⌥0/Log ⌥9、Diff ⌘D、关标签页 ⌘W、切标签页、Save ⌘S | ⌘K 为 Commit 对话框（Mac 实测后决定）；工具窗口键为 Alt 系（IntelliJ Win/Linux 形，Mac ⌘0/1/9 可在 keymap 改） |
| 菜单结构（Git 主菜单等） | 有 | 有* | ui/menu.go 原生菜单栏 File/Edit/Git/View/Window/Help（MyGo App.SetMenu，禁用态随状态重建）；Git Operations popup 对话框 | 菜单栏真机观感 Mac 未验 |
| 主题（深/浅） | 有 | 有* | Light/Dark/System（MyGo SetThemes 真跟随系统）+ accent 预设/自定义 hex，保存即时生效 | 无完整自定义主题编辑器 |
| i18n/无障碍 | 有（平台级） | 浅 | zh-CN 词典 537 键、接线 330+ 处调用点（菜单/对话框标题/按钮/状态，batch7 再扫 146 处）+ a11yLabel/a11yState | git 错误 zh-CN 解释+原文；长尾正文说明仍英文；无 roles/live regions |

### 工程化

| 功能 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 大仓库性能（10万+提交/monorepo） | 有（索引/分页/平台优化） | 浅 | 分页 500 + commit-graph opt-in（200k 首屏 2.91s→478ms）+ 作者/签名缓存 + 文本搜索倒排索引 opt-in（见 Log 索引行） | 索引 opt-in；monorepo 探针 100k 文件/5k 目录：Status clean 744ms、TrackedFiles 117ms、10 dirty 431ms、watcher 4096 目录上限截断明示（deepen5_probe_test.go） |
| 崩溃恢复/状态持久化（窗口/布局/选中） | 有 | 浅 | windowState + 对话框宽度 + per-repo layout（左侧工具窗口/editor 标签页含预览与参数/当前标签/Branches 窗格/Group by/splits/选中按仓库存取，切仓先存出仓再恢复入仓，失效标签页剪掉） | 多窗口已有（batch7）但窗口状态单槽、settings last-writer-wins；对话框高度不记；标签页内滚动/光标不记 |
| 打包/签名/公证/自动更新 | 有（dmg/Homebrew/winget/AppImage） | 浅 | mygo.json + scripts/release.sh + Makefile（mygo build：.app/dmg、exe/NSIS、tar.gz/deb/rpm/PKGBUILD、SHA256SUMS）；internal/version 单源版本 + internal/update 查 GitHub Releases（Help/Settings 入口，只报告开下载页）；docs/releasing.md | 刻意 ad-hoc/未签名（YiYi 不要付费开发者账号）：无公证、无 Homebrew/winget、Download Update 下载+SHA256 校验（不安装/不执行）；无静默自动安装；PNG 图标未进仓库，release 构建需先本地放入；dmg/NSIS 需在 Mac/Windows 上打，未验 |
| 跨平台验证（Win/Linux） | 有 | 浅 | make crosscheck 五目标编译通过（darwin/arm64+amd64、windows/amd64、linux/amd64+arm64，CGO=0）；Linux amd64 二进制 --version/--help 冒烟通过且 release 脚本自动校验 | Windows/Linux GUI 从未运行；macOS .app/dmg 与 Windows 安装器未在对应平台产出验证 |
| Mac 真机 UI 验证 | 有（真实用户群） | 没有 | README 明记未验 | 所有 有* 均为无头测试结论 |
| 真实用户硬化（多年 issue/边界） | 有（IntelliJ 平台十余年） | 没有 | 2026-12-12 一天内建成 | 边界情况必然大量未暴露 |

## 页面结构（2026-12-13 新增，单独计分）

此前审计量的是操作清单，页面结构从 Arbor spike 继承、从没拿 Rebased 画面量过——YiYi 2026-12-13 本机对照判定「页面没有还原」：Commit 与 Project 上下叠在同一左列、Log 永远占主区一块、diff 挤在右侧 inspector 小窗格、inspector 里还有一份与 Commit 重复的 Changes。本节按 Rebased 结构（IntelliJ 平台 + Log 在主编辑区，Rebased README 自述的独有改动）逐项量，2026-12-13 重构后状态。入口全图见 docs/entry-points.md。

| 结构项 | Rebased/IntelliJ | Headlane | 证据 | 差距说明 |
|---|---|---|---|---|
| 顶栏（项目/分支 widget/Update/Push/Search/Settings） | 有 | 有* | ui/mainpage.go topBar；Fetch 移入 Branches 弹窗+Git 菜单（IntelliJ 同） | 无 Run/Debug 等 IDE 控件（Rebased 亦剥离）；Mac 未验 |
| 左 rail 工具窗口切换（一次一个、可收起） | 有 | 有* | ui/editor.go activityRail/toggleLeftTool；Project/Commit/Log，死按钮 Git/Terminal 已删 | 无 Terminal 工具窗口（刻意：Git 客户端定位）；rail 图标为字形非 IntelliJ 图标集 |
| Editor tab 模型（Log 常驻默认、diff/源码整屏替换、关回上一个） | 有 | 有* | ui/editor.go tabStrip/editorArea；Log 不可关，rail Log/⌥9 返回 | Log 不能关/不能移回底部 tool window（Rebased 可在 Settings 关）；无分屏编辑区、无拖拽排序标签页 |
| 预览 vs 固定标签页 | 有 | 有* | 单击预览（斜体、被下一次预览替换）；双击/Enter、Diff、⌘D、右键固定；标签页右键 Pin/Close Others/All | 预览不因编辑自动固定（未保存编辑时切走被拒绝并说明，而非 IntelliJ 的提示保存） |
| Log 标签页四窗格（Branches/Commits/Changed Files/Details） | 有 | 有* | ui/editor.go logTab/branchesPaneView；Branches 单击过滤、右键全套分支操作、Tags 选中提交、可隐藏可拖宽 | Branches 窗格无 Favourites/Recent 区（弹窗有）；Changed Files 无文件状态字母（引擎 FileChange 无 status code，只有 ± 行数） |
| 选中提交只更新右侧 | 有 | 有* | loadCommitFiles 不自动选文件、不关 diff 标签页；editor_test.go 覆盖 |  |
| Commit 工具窗口（changelist 勾选/工具栏序/message/Commit+Push 位置） | 有 | 有* | 工具栏 Diff/Refresh/Add/Rollback/Stash Silently/Group by/⋯（Stash/Unstash/Shelve/Unshelve/New Changelist）；Group by Directory 子组头 | Changes 与 Unversioned 仍是两个列表（IntelliJ 一棵树）；工具栏为文字按钮非图标 |
| Project 工具窗口（树/徽标/单击开源码/右键） | 有 | 有* | 单击预览源码标签页、双击固定；类型字形+状态徽标；头工具 New/Refresh/Collapse All 真实可用；展开状态跨切换保留 | 无文件改动行标记、无打开文件定位（scroll from source）、无树内搜索 |
| 源码标签页可编辑 | 有 | 浅 | 工作区文件可编辑+Save（磁盘已变/符号链接拒绝、watcher 不冲未保存编辑、⌘S）；revision 只读 | 无自动保存、无改动标记 gutter、无语法级导航（Rebased 剥离语言插件后亦弱） |
| Blame/History/Compare/Merge 进编辑区 | 有 | 有* | Annotate/History 为文件标签页模式；Compare 独立标签页（不劫持 Log 的 Changed Files）；Merge 三栏为标签页，Conflicts 仍对话框（IntelliJ 同） | Annotate 仍行列表非 gutter；History 为标签页内列表+diff（IntelliJ 为底部 tool window） |
| 菜单/快捷键归位 | 有 | 有* | View 菜单 Project/Commit/Log/Diff/关·切标签页；keymap 21 action 可自定义 | 工具窗口键 Alt 系 vs Mac ⌘ 系（可改）；⌘W 关标签页与 macOS 关窗口习惯冲突时以 keymap 为准 |
| 结构持久化（rail/标签页/布局按仓库） | 有 | 浅 | windowState+per-repo layout；切仓存出仓/恢复入仓；失效标签页剪掉；旧设置 480px 堆叠左列不迁移 | 标签页滚动/光标/展开的 outline 不记；多窗口 last-writer-wins |
| 皮肤密度（深色紧凑、IntelliJ 密度） | 有 | 浅 | 深/浅/系统主题+accent；工具栏 wrap/shrink 防裁切（Mac check 修复保留） | 字形图标、文字按钮与 IntelliJ 图标体系差距明显；Mac 真机观感未验 |

页面结构 13 项：有* 9 项、浅 4 项、没有 0 项（与功能矩阵 117 项分开计，不合并百分比）。「有*」同前：无头测试覆盖（editor_test.go 流程测试），Mac 真机未验——YiYi 验收为准。


## 日常影响最大的差距（按程序员日常使用排序）

1. **Mac 真机从未验证** — 所有界面结论都是无头测试；手感/布局可能整体不对。
2. **大仓库性能浅** — 分页+commit-graph opt-in（200k 首屏 2.91s→478ms），但文本搜索仍全历史 walk（200k ~3.2s），无倒排索引，monorepo 未测。
3. **打包/签名/更新/跨平台浅** — 打包脚本与更新检查已有且 Linux 包实打成功，但 ad-hoc/未签名（刻意）、dmg/NSIS 未在对应平台验证、PNG 图标没进仓库。

（部分暂存、Rollback、Commit 面板 diff、Blame、文件历史、Clone/Open/Recent、Git 菜单、快捷键、Changelists、Shelve、Smart Checkout、Commit 选项已于 2026-12-12 完成并从上表移除；按行暂存、Blame 选项、Shallow、快捷键体系、GPG 仍为浅，见矩阵。）

## 「工业级/企业级」还差什么

| 维度 | Rebased/IntelliJ | Headlane 现状 |
|---|---|---|
| 大仓库性能 | 索引、分页、平台级优化、多年调优 | 分页 500 + commit-graph opt-in（200k 首屏 478ms）；文本搜索无索引 ~3.2s |
| 文件监听 | VFS + 自动刷新 | fsnotify 自动刷新（防抖/排队/忽略跳过/4096 上限），Mac 未验 |
| 崩溃恢复 | 平台级状态持久化 | windowState 持久化窗口/布局/选中（浅） |
| 打包签名更新 | dmg/Homebrew/winget/AppImage，Windows 签名 | mygo build 打包 + ad-hoc/未签名（刻意不买账号）+ 手动更新检查；无公证/渠道/静默更新 |
| 跨平台 | macOS/Windows/Linux 发行 | 五目标编译验证 + Linux 二进制冒烟；Win/Linux GUI 与 Mac 打包未运行验证 |
| 真实用户硬化 | IntelliJ 平台十余年 + Rebased 用户群 | 一天建成，零真实用户 |
| 凭据/企业环境 | Keychain/SSH/GPG/代理/企业 Git 服务 | 系统 git 被动，未测 HTTPS 密码等场景 |

## 建议的后续里程碑顺序

1. **Mac 真机验证与手感修复**（先证明现有界面站得住，再加功能）。
2. ~~文件监听自动刷新 + Log 分页/大仓库性能探针~~（2026-12-12 完成，见上）。
3. ~~Commit 面板单文件 diff + Rollback/Discard + 部分暂存（hunk/行）~~（2026-12-12 完成，见上；按行/Clean/可编辑 diff 仍浅）。
4. ~~Blame + 文件历史~~（2026-12-12 完成，见上；标注为行列表非编辑器 gutter）。
5. ~~Clone/打开/最近项目 + Git 菜单 + 快捷键~~（2026-12-12 完成，见上；快捷键/Shallow 仍浅）。
6. ~~Changelists/Shelve~~（2026-12-12 完成，均为浅：index 模型分组、unshelve 顺带 stage，见矩阵）。
7. ~~Smart Checkout、commit 选项（amend/author/sign-off/GPG）~~（2026-12-12 完成；GPG 仍浅：无选 key/Log 签名状态）。
8. ~~Diff 深度（side-by-side/空白/图片/可编辑本地侧/F7）~~（2026-12-12 完成；可编辑/apply chunk 仍浅，见矩阵）。
9. ~~打包签名更新 + 跨平台编译验证~~（2026-12-12 完成：ad-hoc/未签名为刻意决定；剩 Mac 上打 dmg、Windows 上打 NSIS 并真机验证，PNG 图标进仓库）。
10. ~~子模块/worktree/LFS/bisect/reflog/patch~~（2026-12-12 完成；LFS 仍浅：无 track/lock UI；sparse/partial clone 仍未核实未做）。
11. ~~日常差距打包~~（2026-12-12 完成：.gitignore 管理、Tag 管理、rebase --onto/autosquash/update-refs/keep-empty、Log Fixup/Squash into、Push 被拒 Update 重试、Pull 对话框、Stash Silently、Log 正则/大小写/Go to Hash、外部 diff、Fetch prune/tags+远程分支清理；外部 diff 与正则/range 仍浅，见矩阵）。
12. ~~最后可实现缺口~~（2026-12-12 完成：三栏对照、文件夹比较、呈现设置、Extract 拆分 HEAD 提交、Stash vs 工作区、Local History、zh-CN 主菜单；除 Stash vs 本地为有* 外均浅，见矩阵。剩余没有：多仓库同窗口（刻意）、Mac 真机验证、真实用户硬化）。
13. ~~深化浅层批次 1~~（2026-12-12：按行暂存/GPG 升有*，changelists/shelve/LFS 加深仍浅，审计 76/37/3）。
15. ~~深化浅层批次 4~~（2026-12-13：apply/append chunk、staged 侧编辑、外部工具按类型+外部 merge、incoming ls-remote+reset-to-remote、rebase-merges、protected block、blame 选项/列开关、Log 倒排索引 opt-in、i18n 扩键、对话框宽度持久化；可编辑 diff/apply chunk/外部 diff/incoming/protected/update/blame 升有*，审计 97/17/3）。
17. ~~深化浅层批次 6~~（2026-12-13：三栏逐 hunk unstage、shelve 导出/导入 zip、大仓库索引构建提示、i18n 402 键+git 错误本地化、parser fuzz/损坏恢复/内容守卫、monorepo Status 优化取证无安全收益、MyGo API 取证纠正拖拽/多窗口/滚动三项误判并接线 changelist 拖拽+rebase 拖拽重排；无行升级，审计仍 97/17/3）。
16. ~~深化浅层批次 5（长尾）~~（2026-12-13：Settings 确认开关/fetch-push 默认/cleanup、呈现深度、i18n 318 键+185 接线、索引 v2 子串+增量/自动刷新、rebase graph 预览、shelve 逐文件 diff、changelist 快捷键、三栏栏内编辑、per-repo layout、monorepo 100k 探针；无行升级——剩余浅均为结构性/长尾，审计仍 97/17/3）。
14. ~~深化浅层批次 2~~（2026-12-13：commit-graph opt-in+200k 探针、作者/签名/Status 缓存、Unshallow/Deepen/partial 展示、项目树文件操作+外部编辑器、三栏逐 hunk stage、文件夹同步计划、非 HEAD/逐 hunk Extract、批量分支 push/update、diff 预设注册表、Log range/path 过滤、选中深恢复、Local History 标签/目录恢复；Shallow/项目树/文件夹同步/range-path/批量分支/Extract 升有*，审计 82/31/3）。

## 来源

- Rebased 仓库与 releases：https://github.com/DetachHead/rebased （README 自述范围、剥离插件、log 在主编辑区、打包渠道；1.1.13 为 IntelliJ 2026.2.1 基线，其后已有 1.1.25，基准仍按 1.1.13）
- JetBrains IntelliJ Git 文档（2026-12-12 抓取）：set-up-a-git-repository、commit-and-push-changes、managing-changelists、shelving-and-unshelving-changes、comparing-file-versions、investigate-changes、log-tab、manage-branches、use-tags-to-mark-specific-commits、apply-changes-from-one-branch-to-another、undo-changes、edit-project-history、sync-with-a-remote-repository、resolve-conflicts、use-git-worktrees、using-patches、settings-version-control-git、set-up-GPG-commit-signing、main-version-control-shortcuts（均在 https://www.jetbrains.com/help/idea/ 下）
- Headlane 代码：本仓库 internal/git、internal/ui、internal/graph、internal/config、cmd/headlane，及 README/AGENTS 自述限制。

## 未能核实

- Rebased 1.1.13 是否含 worktree 管理、子模块日常管理、LFS UI、bisect/reflog UI（JetBrains 文档无或为更新平台版本）——Headlane 已实现并计入分母（见结论口径说明），Rebased 一侧仍未核实；sparse Headlane 已实现计入分母，Rebased 一侧仍未核实。
- Rebased 的 GitHub/GitLab PR 集成是否随附（可能依赖已剥离组件）。
- Headlane 在大仓库、HTTPS 凭据场景、Windows/Linux 上的实际行为——从未运行验证；含子模块/LFS 仓库仅无头真仓库测试，Mac 真机未验。

