# 主窗口交互验收 · 2026-12-14

在 macOS 上用 Rebased 1.1.13 与 Headlane 本地工作版分别打开同一份无远端样例仓库。主窗口为 1440 × 900。样例含一个提交、两个指向同一提交的本地分支、已修改的 README.md 和未跟踪文件。使用隔离配置，分别记录窗口、焦点和操作后的截图。Rebased 还记录了 Swing 表格与树的选中项。

验收单位是一次操作及其返回路径。两端采用相同的入口和打开方式才算这一步匹配。下列结果不代表整页视觉一致。

| 入口和动作 | Rebased 实测 | Headlane 结果 |
|---|---|---|
| 顶栏项目 | 项目下方浮层，Open…、Clone Repository…、Open Projects | 对齐克隆入口名。项目分组仍为最近项目 |
| 顶栏齿轮 → Settings… | 右上角浮层 → 独立的非模态设置窗口 | 已加中间菜单，仍只有设置入口，第二步为应用内对话框 |
| 顶栏搜索 | 居中 Search Everywhere 浮层，焦点进搜索框 | 仍跳到 Log 搜索，未对齐 |
| Commit 已开，点击 Project | 上方 Commit、下方 Project，可单独收起 | 双窗同显、独立切换和保存恢复通过。初始默认仍为 Commit |
| ⌘K，分别从 Commit 打开和关闭时触发 | 聚焦 Commit 消息框，Log 保留 | 快捷键聚焦面板，保留 Project。按用户要求 Git 菜单 Commit… 仍打开提交对话框 |
| Log 单击提交 | 留在 Log，右侧显示文件树和详情 | 选择提交不切页。样例初始状态仍有差异，Headlane 默认选中 HEAD |
| 单击、双击 Commit 的 README.md | 单击选中，双击开 Commit: README.md | 实机复核，⌘W 只关闭标签并返回 Log |
| 单击、双击 Log 右侧 README.md | 单击选中，双击开 Repository Diff: README.md | 实机复核，⌘W 返回 Log |
| 单击、双击 Project 的 README.md | 单击选中，双击开 README.md 源码标签 | 实机复核，⌘W 返回 Log |
| 顶栏分支 → 非当前本地分支 | 搜索浮层 → 右侧二级菜单，Esc 逐层退出 | 补 Commit… 入口，调整 Rebase、Merge、Rename、Delete 顺序。Checkout and Rebase、从该分支建工作树、单分支 Push 等入口仍有差异 |
| Compare with 当前分支 | Compare 标签内上下两组提交列表，各带文件和详情 | 仍是文件差异比较。未验证分叉历史下的 Rebased 行为 |
| Update Project | 独立对话框，Merge / Rebase，下方 Cancel、OK | 应用内对话框，确认文字已对齐，重置远端和不再提示入口未对齐 |
| Push 无远端 | 对话框左上分支 → Define remote，底部右侧 Cancel、Push 和箭头 | 已调整目标行和按钮组。仍缺右侧预览。Rebased 无远端时不能验证箭头菜单内容，Headlane 强推通过本地临时远端测试 |

测试覆盖见 internal/ui/editor_test.go、menu_test.go、branches_test.go、settings_test.go、sync_test.go 和 layout_overflow_test.go。真实操作复核不能由测试器取代。本次发现原生 File 菜单的 Close 默认占用 ⌘W，导致测试器能关标签而 macOS 实际关闭整个窗口，修正后重放了三条文件路径。

未验收深色主题、多仓窗口、远端分支菜单全部动作、实际联网更新与推送、全部焦点回退细节。操作证据保存在本机 dist/ui-audit/routes，截图和测试仓库不纳入版本控制。
