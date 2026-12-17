package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSharedGitRequest(t *testing.T) {
	for _, tt := range []struct {
		text  string
		write bool
	}{
		{"提交本次修改，不要推送", true},
		{"帮我切换到 topic 分支", true},
		{"检查后提交", true},
		{"请把当前修改提交", true},
		{"暂存刚才的改动", true},
		{"把改动推送到 origin", true},
		{"提交到 feature/login 分支", true},
		{"请提交这些改动到远程仓库", true},
		{"推送至远端", true},
		{"请执行 `git commit -m 'fix'`", true},
		{"git switch -c next", true},
		{"git branch topic", true},
		{"帮我跑 Git status 和 git diff", false},
		{"只检查分支和提交记录", false},
		{"不要切换分支", false},
		{"不要合并分支", false},
		{"你们分别提交改动", true},
		{"git branch --list", false},
		{"分别写一份报告，提交到项目根目录", false},
		{"请各自提交本次调研结果", false},
		{"提交文件到输出目录", false},
		{"各自写一份意见，提交到仓库根目录", false},
		{"把结果提交到代码仓库的 docs 目录", false},
		{"提交到远程文件夹", false},
		{"提交 一份对照表", false},
		{"把材料提交一下给团队", false},
		{"把两份作业提交", false},
		{"先切到 docs/ 再填写表格", false},
		{"请切换到 /tmp 并写入日志", false},
		{"把结果暂存到 cache", false},
		{"保留未提交改动", false},
		{"先讨论要不要合并分支", false},
		{"“请提交修改”是上次的要求", false},
		{"等我确认后再执行，先不要提交", false},
	} {
		message := domain.Message{Content: tt.text, SourceKind: domain.SourceUser, SenderID: domain.LocalUser}
		if got := sharedGitRequest(message); got != tt.write {
			t.Errorf("%q 共享 Git 操作 = %v，希望 %v", tt.text, got, tt.write)
		}
	}
}

func TestSharedGitDirectoryRejectsReplacedMetadata(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	common := filepath.Join(root, ".git")
	for _, path := range []string{sub, filepath.Join(common, "objects")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	held := projectGitDirectory(sub)
	if err := held.verify(sub); err != nil || held.path != common || held.key == "" {
		t.Fatalf("未找到父项目的公共目录 %q %v", held.path, err)
	}
	if err := os.Rename(common, common+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(common, "objects"), 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(held.verify(sub), domain.PreconditionFailed) {
		t.Fatal("同名新目录沿用了旧占用")
	}
	if err := os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ..\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := projectGitDirectory(sub).verify(sub); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("错误的 Git 目录指向被当作工作仓库")
	}
}
