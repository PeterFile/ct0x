package platform_test

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestWorkspaceChangesRepositoriesBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_WORKSPACE_REPOSITORIES_E2E") != "1" {
		t.Skip("设置 AW_RUN_WORKSPACE_REPOSITORIES_E2E=1 运行多仓变更浏览器检查")
	}
	f, start := workspaceRepositoryFixture(t)
	previous := start("同步接口和网页")
	start("再次核对仓库")
	writeProjectFile(t, previous.RepositoryWorktrees[0].Worktree.Path, "shared.txt", "changed-after-seal")
	runChatBrowser(t, f.s, os.Getenv("AW_WORKSPACE_REPOSITORIES_EVIDENCE"), "workspace-repositories")
}

func workspaceRepositoryFixture(t *testing.T) (fixture, func(string) domain.Attempt) {
	t.Helper()
	if runtime.GOOS == "linux" && os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" {
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
			t.Skip("未安装 bubblewrap")
		}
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
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f, func(title string) domain.Attempt {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{
			Title: title, Kind: domain.CodingTask, AssigneeMemberID: member.ID, RepositoryIDs: ids,
		}, key(title))
		if err != nil {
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
					return attempt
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
	}
}

func TestWorkspaceChangesRepositories(t *testing.T) {
	f, start := workspaceRepositoryFixture(t)
	attempt := start("同步接口和网页")
	pid := f.scope.ProjectID
	ws, err := f.s.WorkspaceChanges(f.ctx, pid)
	if err != nil || ws.TurnID != attempt.TurnID || len(ws.Files) != 4 {
		t.Fatalf("workspace changes = %+v, err = %v", ws, err)
	}
	for _, run := range []domain.ID{ws.TurnID, ""} {
		got, err := f.s.WorkspaceFile(f.ctx, pid, "shared.txt", run)
		if !errors.Is(err, domain.Conflict) || got.Content != "" || got.Patch != "" {
			t.Errorf("ambiguous path returned %+v, err = %v", got, err)
		}
	}
	if got, err := f.s.WorkspaceFile(f.ctx, pid, "shared.txt", "unknown"); !errors.Is(err, domain.NotFound) || got.Content != "" || got.Patch != "" {
		t.Errorf("unknown turn returned %+v, err = %v", got, err)
	}
	api := libraryAPI(t, f)
	endpoint := fmt.Sprintf("/api/v1/projects/%s/changes/%s/file?key=", pid, ws.TurnID)
	for i, tree := range attempt.RepositoryWorktrees {
		file := ws.Files[2*i+1]
		want := fmt.Sprintf("task-%d", i)
		if file.Path != "shared.txt" || file.RunID != ws.TurnID || file.Preview == nil || len(file.Preview.Lines) != 2 || file.Preview.Lines[1].Text != want {
			t.Fatalf("preview %d = %+v", i, file)
		}
		path := endpoint + file.Key
		patch := libraryResponse[domain.WorktreeDiffPage](t, libraryRequest(t, api, "GET", path, "", "", nil), 200)
		if !strings.Contains(patch.Patch, "+"+want) {
			t.Fatalf("stored patch %d = %+v", i, patch)
		}
		type filePage struct {
			File struct {
				Key          string
				TreeID       domain.ID `json:"tree_id"`
				RepositoryID domain.ID `json:"repository_id"`
			}
			Content *string
			Patch   string
		}
		read := func() filePage {
			return libraryResponse[filePage](t, libraryRequest(t, api, "GET", path+"&content=1", "", "", nil), 200)
		}
		page := read()
		if page.File.Key != file.Key || page.File.TreeID != tree.ID || page.File.RepositoryID != tree.RepositoryID ||
			page.Content == nil || *page.Content != want || page.Patch != patch.Patch {
			t.Fatalf("wrong repository file %d = %+v", i, page)
		}
		if i == 0 {
			review, err := f.s.WorktreeReview(f.ctx, pid, tree.ID, domain.WorktreeReviewQuery{})
			if err != nil {
				t.Fatal(err)
			}
			apply := domain.WorktreeApplyInput{
				Revision: review.Revision, Message: "合回接口仓", Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"},
			}
			if _, err := f.s.ApplyWorktree(f.ctx, pid, tree.ID, apply, key("apply")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ReleaseWorktree(f.ctx, pid, tree.ID, key("release")); err != nil {
				t.Fatal(err)
			}
		} else {
			writeProjectFile(t, tree.Worktree.Path, file.Path, "changed-after-seal")
		}
		if got := read(); got.Content != nil || got.Patch != patch.Patch {
			t.Fatalf("unverified copy %d = %+v", i, got)
		}
	}
	for _, path := range []string{
		endpoint + strings.Repeat("0", 64),
		strings.Replace(endpoint, string(ws.TurnID), "unknown", 1) + ws.Files[1].Key,
		strings.Replace(endpoint, string(pid), "other", 1) + ws.Files[1].Key,
	} {
		if res := libraryRequest(t, api, "GET", path+"&content=1", "", "", nil); res.Code != 404 {
			t.Errorf("unknown identity returned %d", res.Code)
		}
	}
}
