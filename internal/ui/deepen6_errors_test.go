package mainpage

import (
	"errors"
	"strings"
	"testing"
)

// Every recognised failure: zh-CN output leads with a Chinese
// explanation naming the situation (wantZh), then carries the
// original error byte-for-byte at the end. Samples mimic
// ExecRunner's wrapping ("git <args>: <stderr+stdout verbatim>").
func TestLocalizeGitErrorZhCN(t *testing.T) {
	cases := []struct {
		name string
		err  string
		want string // substring of the Chinese explanation
	}{
		{"non-fast-forward",
			"git push origin main: To github.com:a/b.git\n ! [rejected]        main -> main (non-fast-forward)\nerror: failed to push some refs to 'github.com:a/b.git'\nhint: Updates were rejected because the tip of your current branch is behind",
			"远程分支上有你本地还没有的新提交"},
		{"fetch first",
			"git push: ! [rejected] main -> main (fetch first)",
			"先拉取"},
		{"untracked overwritten",
			"git checkout feature: error: The following untracked working tree files would be overwritten by checkout:\n\tnotes.txt\nPlease move or remove them before you switch branches.",
			"未跟踪的文件"},
		{"local changes overwritten",
			"git checkout feature: error: Your local changes to the following files would be overwritten by checkout:\n\ta.go\nPlease commit your changes or stash them before you switch branches.",
			"未提交的修改"},
		{"merge overwritten",
			"git merge feature: error: Your local changes to the following files would be overwritten by merge:\n\ta.go",
			"未提交的修改"},
		{"not fast-forward pull",
			"git pull --ff-only: fatal: Not possible to fast-forward, aborting.",
			"无法快进"},
		{"unrelated histories",
			"git pull origin main: fatal: refusing to merge unrelated histories",
			"互不相干"},
		{"diverged",
			"git status: Your branch and 'origin/main' have diverged,\nand have 1 and 1 different commits each, respectively.",
			"已经分叉"},
		{"merge conflict",
			"git merge feature: CONFLICT (content): Merge conflict in a.txt\nAutomatic merge failed; fix conflicts and then commit the result.",
			"合并出现冲突"},
		{"unmerged paths",
			"git commit: error: Committing is not possible because you have unmerged paths.",
			"合并出现冲突"},
		{"publickey",
			"git fetch origin: git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.",
			"SSH 认证失败"},
		{"auth failed",
			"git push origin main: remote: Invalid username or password.\nfatal: Authentication failed for 'https://github.com/a/b.git/'",
			"认证失败"},
		{"terminal prompts disabled",
			"git fetch: fatal: could not read Username for 'https://github.com': terminal prompts disabled",
			"认证失败"},
		{"repo not found",
			"git fetch origin: remote: Repository not found.\nfatal: repository 'https://github.com/a/b.git/' not found",
			"远程仓库没找到"},
		{"not a git repo remote",
			"git fetch upstream: fatal: 'upstream' does not appear to be a git repository\nfatal: Could not read from remote repository.",
			"连不上远程仓库"},
		{"no such remote",
			"git fetch upstream: fatal: No such remote 'upstream'",
			"没有这个远程仓库"},
		{"dns",
			"git fetch origin: fatal: unable to access 'https://example.invalid/b.git/': Could not resolve host: example.invalid",
			"网络连不上"},
		{"connection refused",
			"git fetch origin: ssh: connect to host example.com port 22: Connection refused",
			"网络连不上"},
		{"ssl",
			"git fetch origin: fatal: unable to access 'https://example.com/b.git/': SSL certificate problem: self signed certificate",
			"证书校验失败"},
		{"protected branch",
			"git push origin main: remote: error: GH006: Protected branch update failed for refs/heads/main.\n ! [remote rejected] main -> main (protected branch hook declined)",
			"分支受保护"},
		{"pre-receive declined",
			"git push origin main: ! [remote rejected] main -> main (pre-receive hook declined)",
			"钩子"},
		{"remote rejected generic",
			"git push origin main: ! [remote rejected] main -> main (some server rule)",
			"被远程服务器拒绝"},
		{"failed to push generic",
			"git push origin main: error: failed to push some refs to 'origin'",
			"推送失败"},
		{"not a git repository",
			"git rev-parse --show-toplevel: fatal: not a git repository (or any of the parent directories): .git",
			"不是一个 Git 仓库"},
		{"index lock",
			"git add -A: fatal: Unable to create '/repo/.git/index.lock': File exists.\n\nAnother git process seems to be running in this repository",
			"被锁住了"},
		{"no identity",
			"git commit -m x: *** Please tell me who you are.\n\nfatal: unable to auto-detect email address (got 'a@host.(none)')",
			"提交者身份"},
		{"signing",
			"git commit -S -m x: error: gpg failed to sign the data:\nfatal: failed to write commit object",
			"签名失败"},
		{"nothing to commit",
			"git commit -m x: nothing to commit, working tree clean",
			"没有可提交的内容"},
		{"rebase dirty",
			"git rebase main: error: cannot rebase: You have unstaged changes.\nerror: Please commit or stash them.",
			"变基被拦下"},
		{"clone dest exists",
			"git clone url dir: fatal: destination path 'dir' already exists and is not an empty directory.",
			"目标目录已经存在"},
		{"branch exists",
			"git branch feature: fatal: a branch named 'feature' already exists",
			"分支已经存在"},
		{"remote exists",
			"git remote add origin url: error: remote origin already exists.",
			"远程仓库已经存在"},
		{"delete checked out branch",
			"git branch -D feature: error: Cannot delete branch 'feature' checked out at '/repo'",
			"正被检出"},
		{"pathspec",
			"git checkout -- nope.txt: error: pathspec 'nope.txt' did not match any file(s) known to git",
			"找不到这个路径"},
		{"src refspec",
			"git push origin nope: error: src refspec nope does not match any\nerror: failed to push some refs to 'origin'",
			"要推送的分支/引用不存在"},
		{"unknown revision",
			"git log nope: fatal: ambiguous argument 'nope': unknown revision or path not in the working tree.",
			"找不到这个提交/分支"},
		{"detached head",
			"git checkout abc123: Note: switching to 'abc123'.\n\nYou are in 'detached HEAD' state. You can look around, make experimental",
			"游离 HEAD"},
		{"no space",
			"git commit -m x: fatal: write error: No space left on device",
			"磁盘空间不够"},
		{"permission generic",
			"git checkout feature: error: unable to create file a.txt: Permission denied",
			"没有权限"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := LocalizeGitError("zh-CN", errors.New(tc.err))
			if !strings.Contains(got, tc.want) {
				t.Errorf("explanation missing %q:\n%s", tc.want, got)
			}
			if !strings.HasSuffix(got, "\n\n原始错误（git 原文）：\n"+tc.err) {
				t.Errorf("original not appended verbatim:\n%s", got)
			}
			if strings.HasPrefix(got, tc.err) {
				t.Errorf("explanation must come before the original:\n%s", got)
			}
		})
	}
}

// Specific rules beat the generic ones they contain, regardless
// of which phrase git prints first.
func TestLocalizeGitErrorRuleOrder(t *testing.T) {
	// Untracked-overwrite must not get the local-changes text.
	got := LocalizeGitError("zh-CN", errors.New(
		"error: The following untracked working tree files would be overwritten by checkout: x"))
	if strings.Contains(got, "先提交这些修改") {
		t.Errorf("untracked overwrite got local-changes advice:\n%s", got)
	}
	// Publickey must not get the filesystem-permission text.
	got = LocalizeGitError("zh-CN", errors.New("Permission denied (publickey)."))
	if strings.Contains(got, "文件或目录不允许") {
		t.Errorf("publickey got generic permission advice:\n%s", got)
	}
	// Non-fast-forward must not flatten into generic push failure.
	got = LocalizeGitError("zh-CN", errors.New(
		"! [rejected] main -> main (non-fast-forward)\nerror: failed to push some refs"))
	if !strings.Contains(got, "先拉取") {
		t.Errorf("non-fast-forward lost its advice:\n%s", got)
	}
	// A branch literally named "conflict-fix" in an unrelated
	// error must not be explained as a merge conflict.
	orig := "fatal: a branch named 'conflict-fix' already exists"
	got = LocalizeGitError("zh-CN", errors.New(orig))
	if strings.Contains(got, "合并出现冲突") || !strings.Contains(got, "分支已经存在") {
		t.Errorf("branch named conflict-fix misexplained:\n%s", got)
	}
}

// Non-Chinese languages and unrecognised errors pass through
// byte-identical; nil is empty; zh spellings all select Chinese.
func TestLocalizeGitErrorPassthrough(t *testing.T) {
	err := errors.New("git push: ! [rejected] main -> main (non-fast-forward)")
	for _, lang := range []string{"", "en", "en-US", "fr", "bogus"} {
		if got := LocalizeGitError(lang, err); got != err.Error() {
			t.Errorf("lang %q = %q, want verbatim", lang, got)
		}
	}
	for _, lang := range []string{"zh-CN", "zh-cn", "zh_CN", "zh", " ZH-CN "} {
		if got := LocalizeGitError(lang, err); !strings.Contains(got, "原始错误") {
			t.Errorf("lang %q did not localise:\n%s", lang, got)
		}
	}
	unknown := errors.New("git frobnicate: fatal: something entirely new went wrong")
	if got := LocalizeGitError("zh-CN", unknown); got != unknown.Error() {
		t.Errorf("unknown error = %q, want verbatim (no guessed explanation)", got)
	}
	if got := LocalizeGitError("zh-CN", nil); got != "" {
		t.Errorf("nil error = %q, want empty", got)
	}
	if got := LocalizeGitError("", nil); got != "" {
		t.Errorf("nil error (en) = %q, want empty", got)
	}
	// Case-insensitivity: git shouts CONFLICT, hints are lower.
	got := LocalizeGitError("zh-CN", errors.New("CONFLICT (add/add): Merge conflict in x"))
	if !strings.Contains(got, "合并出现冲突") {
		t.Errorf("uppercase CONFLICT not recognised:\n%s", got)
	}
}

// The rule table itself stays sane: every rule has needles and a
// non-empty Chinese explanation, and no explanation accidentally
// embeds the 原文 heading (which would break the suffix shape).
func TestGitErrorRulesWellFormed(t *testing.T) {
	if len(gitErrorRules) < 20 {
		t.Fatalf("only %d rules, want the common-failure set", len(gitErrorRules))
	}
	for i, rule := range gitErrorRules {
		if len(rule.needles) == 0 || strings.TrimSpace(rule.zh) == "" {
			t.Errorf("rule %d malformed: %+v", i, rule)
		}
		if strings.Contains(rule.zh, "原始错误") {
			t.Errorf("rule %d explanation contains the heading", i)
		}
		for _, needle := range rule.needles {
			if needle != strings.ToLower(needle) {
				t.Errorf("rule %d needle %q not lower-case (matching lower-cases input)", i, needle)
			}
		}
	}
}
