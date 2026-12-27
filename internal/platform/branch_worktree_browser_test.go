package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

type browserBranchRepo struct {
	answerWorkspace
	name, base, status string
}

func newBrowserBranchRepo(t *testing.T, name string) browserBranchRepo {
	t.Helper()
	repo := browserBranchRepo{answerWorkspace: answerWorkspace{root: filepath.Join(directProjectRoot(t), name)}, name: name}
	if err := os.Mkdir(repo.root, 0700); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "init", "-q", "--template=", "-b", "main")
	writeProjectFile(t, repo.root, "report.txt", name+"定稿")
	repo.git(t, "add", "report.txt")
	repo.git(t, "commit", "-qm", "初稿已核对")
	repo.base = repo.git(t, "rev-parse", "HEAD")
	writeProjectFile(t, repo.root, "report.txt", name+"未提交")
	writeProjectFile(t, repo.root, "draft.txt", name+"草稿")
	repo.status = repo.git(t, "status", "--porcelain")
	return repo
}

func TestBranchWorktreeBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BRANCH_WORKTREE_E2E") != "1" {
		t.Skip("设置 AW_RUN_BRANCH_WORKTREE_E2E=1 验证从历史消息创建独立代码工作树")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	main := newBrowserBranchRepo(t, "结算接口")
	web := newBrowserBranchRepo(t, "华东区月度账单复核与历史差异对照客户端")
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		var packet struct {
			Messages  []domain.Message
			Inherited []domain.Message `json:"inherited_messages"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Messages) != 1 {
			t.Error("驱动没有收到唯一的新消息", err)
			return "消息缺失"
		}
		if len(packet.Inherited) == 0 {
			return "原会话的后续答复"
		}
		id := string(packet.Messages[0].DirectChatID)
		if len(id) != 32 || filepath.Base(id) != id || req.Boundary == nil || req.CWD != filepath.Join(req.Boundary.DataDir, "direct", id, "work", "code", "checkout") {
			t.Error("分支未进入该私聊的独立检出目录")
			return "工作树不符"
		}
		root, err := os.OpenRoot(req.CWD)
		if err != nil {
			t.Error(err)
			return "工作树不可用"
		}
		defer root.Close()
		report, err := root.ReadFile("report.txt")
		if err != nil {
			t.Error(err)
			return "未找到报表"
		}
		return "读到" + string(report)
	})
	dataDir, err := filepath.EvalSymlinks(f.serviceConfig.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{
		Name: "临时账单工作树", RootPath: main.root, Description: "branch-worktree-e2e " + main.base + " " + web.base,
	}, key("branch-project"))
	if err != nil || project.RootPath != main.root || project.ID == "" {
		t.Fatal("临时项目身份不符", err)
	}
	added, err := f.s.AddProjectRepository(f.ctx, project.ID, domain.ProjectRepositoryInput{Name: web.name, RootPath: web.root}, key("branch-web"))
	if err != nil || added.ProjectID != project.ID || added.RootPath != web.root || added.ID == project.ID {
		t.Fatal("附加仓库身份不符", err)
	}
	bot := f.documentBot(t, "林星")
	source := f.directChat(t, bot, project.ID, "账单原稿")
	runChatBrowser(t, f.s, os.Getenv("AW_BRANCH_WORKTREE_EVIDENCE"), "branch-worktree")

	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 3 || chats.NextCursor != "" {
		t.Fatalf("应仅保留原私聊和两个分支，实际 %d，错误 %v", len(chats.Items), err)
	}
	byTitle := map[string]domain.DirectChat{}
	for _, chat := range chats.Items {
		if !chat.ReadOnly || chat.ProjectID != "" || chat.ProjectName != project.Name || chat.BotID != bot {
			t.Fatalf("%s 删除后没有保留原项目和 Bot 的只读历史", chat.Title)
		}
		if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "删除后发送"}, key("send-"+chat.Title)); !errors.Is(err, domain.Forbidden) {
			t.Fatal("只读会话仍可发送", err)
		}
		input := domain.BranchInput{Source: domain.BranchSource{DirectChatID: chat.ID, MessageID: chat.LastMessageID}, BotID: bot}
		if _, err := f.s.CreateBranch(f.ctx, input, key("branch-"+chat.Title)); !errors.Is(err, domain.Forbidden) {
			t.Fatal("只读会话仍可分支", err)
		}
		byTitle[chat.Title] = chat
	}
	parent, child := byTitle["客户端复核"], byTitle["接口复核"]
	if byTitle[source.Title].ID != source.ID || parent.Branch == nil || child.Branch == nil ||
		parent.Branch.Source.DirectChatID != source.ID || child.Branch.Source.DirectChatID != parent.ID {
		t.Fatal("两次分支没有保留所选来源")
	}
	original := nextRun(t, f.p)
	if original.CWD != filepath.Join(dataDir, "direct", string(source.ID), "work") ||
		original.Boundary == nil || len(original.Boundary.WorktreeMarkers) != 0 {
		t.Fatal("原私聊意外启用了工作树")
	}
	runs := []domain.RunRequest{original}
	verify := func(chat domain.DirectChat, repo browserBranchRepo, repositoryID domain.ID) {
		t.Helper()
		pin := chat.Branch.Worktree
		if pin == nil || pin.RepositoryID != repositoryID || pin.RepositoryName != repo.name || pin.BaseCommit != repo.base {
			t.Fatalf("%s 未保留所选仓库和基准提交", chat.Title)
		}
		run := nextRun(t, f.p)
		for _, prior := range runs {
			if run.SessionID == prior.SessionID || run.ClaimToken == prior.ClaimToken || run.PromptCacheKey == prior.PromptCacheKey || run.CWD == prior.CWD {
				t.Fatalf("%s 复用了其他会话的身份或目录", chat.Title)
			}
		}
		runs = append(runs, run)
		base := filepath.Join(dataDir, "direct", string(chat.ID), "work", "code")
		checkout := answerWorkspace{root: filepath.Join(base, "checkout")}
		gitDir := filepath.Join(base, "repository.git")
		b := run.Boundary
		if run.ProviderID != "test" || run.SessionID == "" || run.ClaimToken == "" || run.PromptCacheKey == "" ||
			run.NativeSessionID != "" || run.MCPToken != "" || run.CWD != checkout.root || b == nil || b.ProjectWorkDir != run.CWD ||
			len(b.WritableRoots) != 0 || !slices.Equal(b.WorktreeMarkers, []string{filepath.Join(run.CWD, ".git")}) ||
			!slices.Contains(b.ReadOnlyRoots, gitDir) || !slices.Contains(b.ProtectedHomes, main.root) || !slices.Contains(b.ProtectedHomes, web.root) {
			t.Fatalf("%s 的驱动身份、检出目录或 Git 保护范围不符", chat.Title)
		}
		if checkout.git(t, "rev-parse", "--path-format=absolute", "--git-common-dir") != gitDir ||
			checkout.git(t, "rev-parse", "HEAD") != repo.base || checkout.git(t, "status", "--porcelain") != "" ||
			projectFileText(t, checkout.root, "report.txt") != repo.name+"定稿" {
			t.Fatalf("%s 未保留所选仓库的独立副本和固定提交", chat.Title)
		}
		if _, err := os.Lstat(filepath.Join(run.CWD, "draft.txt")); !os.IsNotExist(err) {
			t.Fatalf("%s 带入了未跟踪文件，错误 %v", chat.Title, err)
		}
		if repo.git(t, "rev-parse", "HEAD") != repo.base || repo.git(t, "status", "--porcelain") != repo.status ||
			projectFileText(t, repo.root, "report.txt") != repo.name+"未提交" || projectFileText(t, repo.root, "draft.txt") != repo.name+"草稿" {
			t.Fatalf("源仓库 %s 的提交、文件或草稿改变", repo.name)
		}
	}
	verify(parent, web, added.ID)
	verify(child, main, project.ID)
	if len(f.p.runs) != 0 {
		t.Fatal("创建分支或重开历史触发了多余执行")
	}
}
