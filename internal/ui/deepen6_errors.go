package mainpage

import "strings"

// Git error localisation (batch 6): git's own error text stays
// verbatim by design (see i18n.go) — it names the exact ref, path
// and remote, and it is what a user pastes into a search engine.
// What a zh-CN user additionally needs is one plain sentence
// saying what happened and what to do next, because git's English
// ("non-fast-forward", "would be overwritten by checkout") does
// not say that to someone who does not read English git output
// daily. LocalizeGitError prepends that sentence and appends the
// original error untouched, so nothing git said is lost, altered
// or paraphrased away.
//
// This is a pure function and is deliberately not wired into any
// call site yet: banners/dialogs currently show err.Error()
// directly, and switching them over is a separate, reviewable
// step (the parent batch wires it). Matching is substring-based
// on the lower-cased message, because ExecRunner wraps git's
// stdout+stderr verbatim behind a "git <args>: " prefix and the
// wording around the stable core phrase varies by git version
// and operation. Rules are ordered specific-before-generic: the
// first match wins, so "untracked working tree files would be
// overwritten" gets the untracked explanation, not the generic
// local-changes one, and a rejected non-fast-forward push is not
// flattened into "push failed".

// gitErrorRule is one recognised git failure: any of needles
// (already lower-case) appearing in the lower-cased error selects
// it, provided every string in require also appears (for phrases
// like "already exists", which mean different things for a
// branch, a remote and a clone destination).
type gitErrorRule struct {
	needles []string
	require []string
	zh      string
}

// gitErrorRules is ordered: earlier rules win. Keep specific
// phrases above the generic ones they contain ("permission
// denied (publickey)" above "permission denied", "updates were
// rejected" above "failed to push").
var gitErrorRules = []gitErrorRule{
	{
		needles: []string{"non-fast-forward", "fetch first", "updates were rejected because the remote contains work"},
		zh:      "推送被拒绝：远程分支上有你本地还没有的新提交，直接推会把别人的提交冲掉。先拉取（Update）把远程的提交合进来，处理好冲突后再推送。",
	},
	{
		needles: []string{"untracked working tree files would be overwritten"},
		zh:      "操作被拦下：你工作区里有未跟踪的文件，和要检出/合并进来的文件同名，继续下去会把它们覆盖掉。先把这些文件移走、改名或加入版本控制，再重试。",
	},
	{
		needles: []string{"would be overwritten by checkout", "would be overwritten by merge", "please commit your changes or stash them"},
		zh:      "操作被拦下：你本地有未提交的修改，继续下去会被覆盖。先提交这些修改，或者用 Stash 把它们先存起来，再重试。",
	},
	{
		needles: []string{"not possible to fast-forward", "not possible to fast-forward, aborting"},
		zh:      "无法快进合并：本地和远程分支已经分叉（两边都有对方没有的提交）。改用合并或变基方式拉取，或者先看清两边的提交再决定怎么合。",
	},
	{
		needles: []string{"refusing to merge unrelated histories"},
		zh:      "两个仓库的历史互不相干（没有共同的祖先提交），Git 拒绝直接合并。确认这真的是同一个项目后，再考虑用允许不相关历史的方式合并。",
	},
	{
		needles: []string{"have diverged"},
		zh:      "本地分支和远程分支已经分叉：两边都有对方没有的提交。拉取时选择合并或变基把两边合到一起，处理好冲突后再推送。",
	},
	{
		needles: []string{"conflict (", "merge conflict", "automatic merge failed", "fix conflicts", "you have unmerged paths", "unmerged paths"},
		zh:      "合并出现冲突：同一处内容两边都改了，Git 不知道该留哪边。打开冲突文件（或合并工具）逐处选好保留哪边，标记解决后再提交。",
	},
	{
		needles: []string{"permission denied (publickey)", "no supported authentication methods available"},
		zh:      "SSH 认证失败：服务器不认你这台机器的密钥。检查 SSH 密钥是否已生成、公钥是否已加到代码托管平台，以及远程地址用的是不是正确的账号。",
	},
	{
		needles: []string{"authentication failed", "could not read username", "terminal prompts disabled", "invalid username or password"},
		zh:      "认证失败：远程服务器拒绝了你的凭据。检查账号/令牌是否过期或填错；Headlane 不保存密码，凭据由系统的凭据助手或 SSH 密钥提供。",
	},
	{
		needles: []string{"repository not found"},
		zh:      "远程仓库没找到：地址可能写错了，或者你的账号没有这个仓库的访问权限（私有仓库对无权限的人也显示为不存在）。核对远程地址和账号权限。",
	},
	{
		needles: []string{"does not appear to be a git repository", "could not read from remote repository"},
		zh:      "连不上远程仓库：这个地址看起来不是一个 Git 仓库，或者你没有访问它的权限。核对远程地址（Remote）是否正确、网络和凭据是否可用。",
	},
	{
		needles: []string{"no such remote"},
		zh:      "没有这个远程仓库（Remote）：名字写错了，或者它还没有被添加。先在远程仓库列表里确认名字，或新建一个远程。",
	},
	{
		needles: []string{"could not resolve host", "connection refused", "connection timed out", "operation timed out", "network is unreachable", "failed to connect to"},
		zh:      "网络连不上远程服务器：域名解析失败、连接被拒绝或超时。检查网络/代理/VPN 后重试；本地的提交和修改都还在，不会丢。",
	},
	{
		needles: []string{"ssl certificate problem", "self signed certificate", "unable to get local issuer certificate"},
		zh:      "HTTPS 证书校验失败：服务器证书不受信任（自签名、过期，或被代理拦截）。确认服务器可信后再处理证书配置，不要随手关掉校验。",
	},
	{
		needles: []string{"protected branch", "pre-receive hook declined", "gh006"},
		zh:      "推送被服务器拒绝：这个分支受保护，或服务器的钩子（hook）不允许这次推送。看原文里服务器给出的原因；通常要走合并请求（Pull Request）而不是直接推。",
	},
	{
		needles: []string{"remote rejected"},
		zh:      "推送被远程服务器拒绝了，原因写在原文里（常见的是分支保护或钩子检查没通过）。按服务器给出的提示处理后再推。",
	},
	{
		needles: []string{"src refspec", "invalid refspec"},
		zh:      "要推送的分支/引用不存在：本地没有这个分支，或者名字写错了。核对分支名后再推。",
	},
	{
		needles: []string{"failed to push some refs"},
		zh:      "推送失败：有分支没能推上去，具体原因在原文里（常见的是远程有新提交、分支受保护或没有权限）。先按原文处理，再重新推送。",
	},
	{
		needles: []string{"not a git repository"},
		zh:      "这里不是一个 Git 仓库：当前目录（以及它的上级目录）里没有 .git。换到仓库目录里打开，或者先在这里新建一个仓库。",
	},
	{
		needles: []string{"index.lock", "another git process seems to be running"},
		zh:      "Git 仓库被锁住了：可能有另一个 Git 进程正在操作这个仓库，或者上次操作中断留下了锁文件。确认没有其他 Git 程序在跑之后，再重试；不要在别的进程还活着时删锁文件。",
	},
	{
		needles: []string{"please tell me who you are", "unable to auto-detect email", "empty ident name"},
		zh:      "还没配置提交者身份：Git 不知道这次提交算谁的。先设置 user.name 和 user.email（全局或只对这个仓库），再重新提交。",
	},
	{
		needles: []string{"gpg failed to sign", "signing failed", "no secret key", "secret key not available"},
		zh:      "签名失败：找不到可用的签名密钥，或密钥不可用。检查签名密钥配置（user.signingkey）和 gpg/ssh 密钥是否还在，或者先关掉这次提交的签名。",
	},
	{
		needles: []string{"nothing to commit, working tree clean", "nothing added to commit"},
		zh:      "没有可提交的内容：工作区是干净的，或者改动还没有被勾选/暂存。先确认文件确实改了并且已选中，再提交。",
	},
	{
		needles: []string{"cannot rebase: you have unstaged changes", "cannot pull with rebase: you have unstaged changes", "cannot rebase: your index contains uncommitted changes"},
		zh:      "变基被拦下：你还有未提交的修改。先提交或 Stash 这些修改，再做变基/拉取。",
	},
	{
		needles: []string{"already exists and is not an empty directory"},
		zh:      "目标目录已经存在而且不是空的，克隆不能往里写。换一个目录名，或者先把那个目录移走。",
	},
	{
		needles: []string{"already exists"},
		require: []string{"branch"},
		zh:      "这个分支已经存在了：换一个分支名，或者直接检出已有的那个分支。",
	},
	{
		needles: []string{"already exists"},
		require: []string{"remote"},
		zh:      "这个名字的远程仓库已经存在了：换一个名字，或者先改掉/删掉已有的那个远程。",
	},
	{
		needles: []string{"cannot delete branch", "is checked out at"},
		require: []string{"branch"},
		zh:      "这个分支删不掉：它正被检出（当前分支，或某个 worktree 正在用它）。先切换到别的分支（或关掉那个 worktree），再删除。",
	},
	{
		needles: []string{"did not match any file", "pathspec", "did not match any"},
		require: []string{"pathspec"},
		zh:      "找不到这个路径：它不在仓库里，或者名字写错了。核对路径拼写，以及这个文件是否已被跟踪。",
	},
	{
		needles: []string{"unknown revision or path not in the working tree", "ambiguous argument", "not something we can merge", "is not a commit"},
		zh:      "找不到这个提交/分支：名字写错了，或者它还没有被拉取到本地。核对名字；如果是远程分支，先 Fetch 一次再试。",
	},
	{
		needles: []string{"detached head"},
		zh:      "你现在处于游离 HEAD 状态：没有站在任何分支上，在这里的新提交不属于任何分支，容易丢。想保留的话先从这里建一个分支。",
	},
	{
		needles: []string{"no space left on device"},
		zh:      "磁盘空间不够了：先清理出一些空间，再重试。刚才的操作没有完成，仓库内容没有被写坏。",
	},
	{
		needles: []string{"permission denied", "operation not permitted"},
		zh:      "没有权限：文件或目录不允许当前用户读写。检查文件权限、文件是否被其他程序占用，以及仓库目录是不是在只读位置。",
	},
}

// LocalizeGitError returns err's text for display in lang. For
// zh-CN (any spelling isZhCN accepts) a recognised git failure
// gets a plain-Chinese explanation first, then the original error
// verbatim under a 原文 heading; an unrecognised error is returned
// unchanged rather than dressed up with a guessed explanation.
// Every other language, and a nil error, get exactly err.Error()
// ("" for nil): English display is byte-identical to today.
func LocalizeGitError(lang string, err error) string {
	if err == nil {
		return ""
	}
	original := err.Error()
	if !isZhCN(lang) {
		return original
	}
	lower := strings.ToLower(original)
	for _, rule := range gitErrorRules {
		if !gitErrorRuleMatches(rule, lower) {
			continue
		}
		return rule.zh + "\n\n原始错误（git 原文）：\n" + original
	}
	return original
}

func gitErrorRuleMatches(rule gitErrorRule, lower string) bool {
	for _, req := range rule.require {
		if !strings.Contains(lower, req) {
			return false
		}
	}
	for _, needle := range rule.needles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
