package platform_test

import (
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestWorkspaceChangesRepositoriesBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_WORKSPACE_REPOSITORIES_E2E") != "1" {
		t.Skip("设置 AW_RUN_WORKSPACE_REPOSITORIES_E2E=1 运行多仓变更浏览器检查")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := directProjectRoot(t)
	writeProjectFile(t, root, "shared.txt", "root-only")
	roots := []string{directProjectRoot(t), directProjectRoot(t)}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	adapter := provider.AdapterDescriptor{
		ID: "changes-browser", Path: program, Version: "1.0.0", Transport: provider.TransportNonInteractive,
		NoAccount: true, Timeout: 45 * time.Second, Capabilities: domain.DriverCapabilities{Direct: true, Workspace: true},
		Args: []string{"-test.run=^TestSelectedTaskDriverProcess$", "--", "aw-task-driver", roots[0], roots[1], root},
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root, adapter)
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "小林", ProviderID: adapter.ID, Lifecycle: domain.Permanent, Role: "跨仓测试",
	}, key("owner"))
	if err != nil {
		t.Fatal(err)
	}
	pid := f.scope.ProjectID
	var ids []domain.ID
	for i, name := range []string{"接口仓", "网页仓"} {
		repo := answerWorkspace{root: roots[i]}
		repo.git(t, "init", "-q", "--template=", "-b", "main")
		writeProjectFile(t, repo.root, "shared.txt", "base")
		repo.git(t, "add", "shared.txt")
		repo.git(t, "commit", "-qm", "初始版本")
		bound, err := f.s.AddProjectRepository(f.ctx, pid, domain.ProjectRepositoryInput{Name: name, RootPath: repo.root}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, bound.ID)
	}
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{
		Title: "同步接口和网页", Kind: domain.CodingTask, AssigneeMemberID: member.ID, RepositoryIDs: ids,
	}, key("changes"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(80 * time.Second); ; {
		page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 0 {
			attempt := page.Items[0]
			if attempt.State == domain.RunSucceeded {
				break
			}
			if attempt.State != domain.RunStarting && attempt.State != domain.RunRunning {
				run, _ := f.s.AgentRun(f.ctx, attempt.TurnID)
				t.Fatalf("state=%s reason=%q", attempt.State, run.Reason)
			}
		}
		if time.Now().After(end) {
			t.Fatal("未完成多仓变更")
		}
		time.Sleep(70 * time.Millisecond)
	}
	ws, err := f.s.WorkspaceChanges(f.ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range ws.Files {
		if file.Path == "shared.txt" {
			patch, err := f.s.ChangeFile(f.ctx, pid, file.RunID, file.Key)
			t.Logf("path=%s key=%s preview=%+v patch=%q err=%v", file.Path, file.Key, file.Preview, patch.Patch, err)
		}
	}
	for _, run := range []domain.ID{ws.TurnID, ""} {
		res, err := f.s.WorkspaceFile(f.ctx, pid, "shared.txt", run)
		t.Logf("path-only run=%s content=%q patch=%q err=%v", run, res.Content, res.Patch, err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_WORKSPACE_REPOSITORIES_EVIDENCE"), "workspace-repositories")
}
