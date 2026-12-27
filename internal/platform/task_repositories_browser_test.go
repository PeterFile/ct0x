package platform_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestTaskRepositoriesBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TASK_REPOSITORIES_E2E") != "1" {
		t.Skip("设置 AW_RUN_TASK_REPOSITORIES_E2E=1 运行多仓任务浏览器检查")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	var repos []answerWorkspace
	for _, alias := range []string{"接口仓", "网页仓", "未选仓"} {
		repo := answerWorkspace{root: filepath.Join(directProjectRoot(t), alias)}
		if err := os.Mkdir(repo.root, 0700); err != nil {
			t.Fatal(err)
		}
		repo.git(t, "init", "-q", "--template=", "-b", "main")
		writeProjectFile(t, repo.root, "shared.txt", "base")
		repo.git(t, "add", "shared.txt")
		repo.git(t, "commit", "-qm", "初始版本")
		repos = append(repos, repo)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	adapter := provider.AdapterDescriptor{
		ID: "task-browser", Path: program, Version: "1.0.0", Transport: provider.TransportNonInteractive,
		NoAccount: true, Timeout: 45 * time.Second, Capabilities: domain.DriverCapabilities{Direct: true, Workspace: true},
		Args: []string{"-test.run=^TestSelectedTaskDriverProcess$", "--", "aw-task-driver", repos[0].root, repos[1].root, repos[2].root},
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repos[0].root, adapter)
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "小林", ProviderID: adapter.ID, Lifecycle: domain.Permanent, Role: "跨仓测试",
	}, key("owner"))
	if err != nil {
		t.Fatal(err)
	}
	pid := f.scope.ProjectID
	web, err := f.s.AddProjectRepository(f.ctx, pid, domain.ProjectRepositoryInput{Name: "网页仓", RootPath: repos[1].root}, key("web"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	evidence := os.Getenv("AW_TASK_REPOSITORIES_EVIDENCE")
	runChatBrowser(t, f.s, evidence, "task-repositories")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("创建任务或子区失败 %v", err)
	}
	var pair domain.Attempt
	for _, task := range tasks.Items {
		ids := []domain.ID{web.ID}
		if task.Title == "同步接口和网页" {
			ids = []domain.ID{pid, web.ID}
		} else if task.Title != "仅改网页" {
			t.Fatalf("任务名错误 %s", task.Title)
		}
		if !slices.Equal(task.RepositoryIDs, ids) || task.AssigneeMemberID != member.ID {
			t.Fatalf("任务范围或负责人错误 %s", task.Title)
		}
		page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("每个任务应只有一次执行 %s %v", task.Title, err)
		}
		attempt := page.Items[0]
		run, err := f.s.AgentRun(f.ctx, attempt.TurnID)
		if err != nil || attempt.State != domain.RunSucceeded || run.Receipt == nil ||
			run.Receipt.BoundaryEnforcement != domain.BoundaryEnforced || len(attempt.RepositoryWorktrees) != len(ids) {
			t.Fatalf("缺少系统沙箱或工作树回执 %s %v", task.Title, err)
		}
		for i, tree := range attempt.RepositoryWorktrees {
			if tree.RepositoryID != ids[i] || tree.Worktree == nil || tree.Worktree.State != domain.WorktreeActive {
				t.Fatalf("工作树归属错误 %s", task.Title)
			}
		}
		if len(ids) == 2 {
			pair = attempt
		}
	}
	if len(pair.RepositoryWorktrees) != 2 {
		t.Fatal("缺少双仓任务")
	}
	for _, repo := range repos {
		if repo.git(t, "status", "--porcelain") != "" || repo.git(t, "show", "HEAD:shared.txt") != "base" {
			t.Fatal("合回前源仓库被修改")
		}
	}
	writeProjectFile(t, repos[0].root, "shared.txt", "upstream")
	repos[0].git(t, "add", "shared.txt")
	repos[0].git(t, "commit", "-qm", "上游修改")
	before := repos[1].git(t, "rev-parse", "HEAD")
	runChatBrowser(t, f.s, evidence, "task-repository-delivery")
	if repos[1].git(t, "rev-parse", "HEAD^") != before || repos[1].git(t, "show", "HEAD:shared.txt") != "task-1" ||
		repos[1].git(t, "show", "HEAD:created.txt") != "created" || repos[0].git(t, "show", "HEAD:shared.txt") != "upstream" {
		t.Fatal("合回未限定为网页仓的一次提交")
	}
	apiTree, webTree := pair.RepositoryWorktrees[0], pair.RepositoryWorktrees[1]
	if _, err := os.Lstat(webTree.Worktree.Path); !os.IsNotExist(err) {
		t.Fatal("网页仓工作树未清理")
	}
	draft, err := os.ReadFile(filepath.Join(apiTree.Worktree.Path, "shared.txt"))
	if err != nil || string(draft) != "task-0" {
		t.Fatal("接口仓工作树草稿丢失")
	}
	t.Logf("已核对两次沙箱执行和逐仓交付。接口仓保留冲突草稿，网页仓已合回并释放。证据目录 %s", evidence)
}
