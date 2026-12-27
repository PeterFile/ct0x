package platform_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
	"agentworkspace/internal/webassets"
)

func TestWorktreeChangesHistory(t *testing.T) {
	repo := t.TempDir()
	git := func(root string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return string(out)
	}
	write := func(root, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git(repo, "init", "-q")
	write(repo, "note.txt", "before\n")
	write(repo, "old.txt", "rename me\n")
	write(repo, "drop.txt", "removed\n")
	git(repo, "add", "-A")
	git(repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	base := strings.TrimSpace(git(repo, "rev-parse", "HEAD"))
	write(repo, "note.txt", "private user edit\n")
	write(repo, "my-draft.txt", "private user draft\n")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo)
	worker := f.member(t, "编码", domain.Permanent)
	task, _ := f.startCodingTask(t, worker)
	a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start changes"))
	if err != nil {
		t.Fatal(err)
	}
	tree := make(chan string, 1)
	resume := make(chan struct{})
	f.p.run = func(ctx context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if strings.Contains(r.CWD, "/worktrees/") {
			if err := os.WriteFile(filepath.Join(r.CWD, "added.txt"), []byte("new\n"), 0600); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			tree <- r.CWD
			select {
			case <-resume:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
			tool := domain.ProviderToolActivity{Key: "private-edit", Kind: domain.LiveEdit, State: domain.LiveToolSucceeded}
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &tool}}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, Text: "结束"}, nil
	}
	api := libraryAPI(t, f)
	path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/changes"
	list := func(suffix string) []domain.RunChanges {
		t.Helper()
		return libraryResponse[domain.Page[domain.RunChanges]](t, libraryRequest(t, api, "GET", path+suffix, "", "", nil), 200).Items
	}
	if len(list("")) != 0 {
		t.Fatal("没有文件变化时不应出现变更记录")
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var root string
	select {
	case root = <-tree:
	case <-time.After(8 * time.Second):
		t.Fatal("工作树执行未启动")
	}
	write(root, "note.txt", "after\nsecond\n")
	choices, err := f.s.ReferenceFiles(f.ctx, f.scope, task.ID, "note.txt")
	if err != nil || len(choices.Items) != 2 || choices.Items[0].Path != choices.Items[1].Path ||
		choices.Items[0].CopyID == choices.Items[1].CopyID || choices.Items[0].CopyName == choices.Items[1].CopyName {
		t.Fatalf("未区分原目录和工作树的同名文件 %+v %v", choices, err)
	}
	write(root, "bin.dat", "\x00\x01")
	if err := os.Rename(filepath.Join(root, "old.txt"), filepath.Join(root, "新名字.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "drop.txt")); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "-A")
	want := git(root, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", base, "--", "note.txt")
	if len(list("")) != 0 {
		t.Fatal("终态前记录不应可见")
	}
	write(repo, "added.txt", "root-only\n")
	close(resume)
	waitFor(t, func() bool {
		p, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		return err == nil && len(p.Items) == 1 && p.Items[0].State == domain.RunSucceeded
	})
	rows := list("")
	if len(rows) != 1 {
		t.Fatalf("变更记录数量 %d", len(rows))
	}
	item := rows[0]
	var branch domain.WorkspaceChanges
	waitFor(t, func() bool {
		branch, err = f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		return err == nil && branch.IsGit && !branch.Live && branch.TurnID == item.RunID
	})
	found := false
	for _, file := range branch.Files {
		if file.Path != "added.txt" {
			continue
		}
		found = true
		got, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, file.Path, file.RunID)
		if err != nil || file.RunID != "" || got.Content != "root-only\n" || !strings.Contains(got.Patch, "+root-only") {
			t.Fatalf("current branch added.txt run=%q, got %+v err=%v", file.RunID, got, err)
		}
	}
	if !found {
		t.Fatal("current branch is missing added.txt")
	}
	hasChanges := func() bool {
		t.Helper()
		endpoint := "/api/v1/me/agent-runs/" + string(item.RunID)
		return libraryResponse[domain.AgentRun](t, libraryRequest(t, api, "GET", endpoint, "", "", nil), 200).HasChanges
	}
	if !hasChanges() {
		t.Fatal("运行详情没有标记可见变更")
	}
	if item.Scope != f.scope || item.AttemptID != a.ID || item.TaskID != task.ID || item.RunID == "" || item.MemberID != worker.ID ||
		item.MemberName != worker.Name || item.TriggerMessageID == "" || item.CreatedAt.IsZero() || item.Source != "worktree" ||
		item.BaseCommit != base || item.Revision == "" || item.WorktreeState != domain.WorktreeActive || item.Application != "" || len(item.Files) != 5 {
		t.Fatalf("来源或文件列表错误 %+v", item)
	}
	if item.Attribution != "observed" {
		t.Errorf("工作树运行未标明按前后差异观察，attribution=%q", item.Attribution)
	}
	files := make(map[string]domain.FileChange)
	for _, file := range item.Files {
		files[file.Path] = file
		if file.Attribution != "observed" {
			t.Errorf("工作树文件 %s 未标明按前后差异观察，attribution=%q", file.Path, file.Attribution)
		}
		if file.Preexisting == nil || *file.Preexisting != (file.Path == "note.txt") {
			t.Fatalf("已有改动归属不符 %s", file.Path)
		}
	}
	note := files["note.txt"]
	if note.Type != "modify" || note.Additions != 2 || note.Deletions != 1 || files["added.txt"].Type != "add" || files["added.txt"].Additions != 1 ||
		files["drop.txt"].Type != "delete" || files["drop.txt"].Deletions != 1 || files["新名字.txt"].Type != "rename" ||
		files["新名字.txt"].OldPath != "old.txt" || !files["bin.dat"].Binary {
		t.Fatalf("增删统计错误 %+v", files)
	}
	filter := "?run_id=" + string(item.RunID) + "&task_id=" + string(task.ID) + "&channel_id=" + string(f.scope.ChannelID)
	if len(list(filter)) != 1 || len(list("?task_id=other")) != 0 || len(list("?channel_id=other")) != 0 || len(list("?run_id=other")) != 0 ||
		len(list("?message_ids=other")) != 0 {
		t.Fatal("变更记录范围不符")
	}
	if item.ReplyMessageID == "" || len(list("?message_ids=other,"+string(item.ReplyMessageID))) != 1 {
		t.Fatal("答复未关联本次变更")
	}
	filePath := "/" + string(item.RunID) + "/file?key=" + note.Key
	if response := libraryRequest(t, api, "GET", "/api/v1/projects/other/changes"+filePath, "", "", nil); response.Code != 404 {
		t.Fatalf("越权读取 HTTP %d", response.Code)
	}
	readFile := func(name string) domain.ChangeFilePage {
		t.Helper()
		url := path + "/" + string(item.RunID) + "/file?key=" + files[name].Key + "&content=1"
		return libraryResponse[domain.ChangeFilePage](t, libraryRequest(t, api, "GET", url, "", "", nil), 200)
	}
	if got := readFile("added.txt"); got.Content == nil || *got.Content != "new\n" || !strings.Contains(got.Patch, "+new") {
		t.Fatalf("worktree added.txt = %+v", got)
	}
	if got := readFile("note.txt"); got.Content == nil || *got.Content != "after\nsecond\n" || got.Patch != want {
		t.Fatalf("single worktree file = %+v", got)
	}
	if got, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "note.txt", item.RunID); err != nil || got.Content != "after\nsecond\n" || got.Patch != want {
		t.Fatalf("single worktree by path = %+v, err = %v", got, err)
	}
	if got := readFile("drop.txt"); got.File == nil || got.File.Action != domain.LiveChangeDeleted || got.Content != nil || !strings.Contains(got.Patch, "-removed") {
		t.Fatalf("deleted file = %+v", got)
	}
	if got := readFile("bin.dat"); got.File == nil || !got.File.Binary || got.Content != nil {
		t.Fatalf("binary file = %+v", got)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive project changes")); err != nil {
		t.Fatal(err)
	}
	if res := libraryRequest(t, api, "GET", path+filePath+"&content=1", "", "", nil); res.Code != 404 {
		t.Fatalf("archived project file status = %d", res.Code)
	}
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("restore project changes")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	write(root, "note.txt", "unverified later edit\n")
	f.db, err = store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.db.Close()
	f.s, err = platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer f.s.Close()
	api = libraryAPI(t, f)
	history := channelAPI(f.scope) + "/history?message_id=" + string(item.ReplyMessageID)
	messages := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, "GET", history, "", "", nil), 200).Items
	if len(messages) != 1 || messages[0].ID != item.ReplyMessageID || messages[0].SenderID != item.MemberID {
		t.Fatalf("重启后未能定位文件变更对应的答复 %+v", messages)
	}
	if steps := messages[0].ReplySteps; steps == nil || steps.TurnID != item.RunID || steps.Count != 1 || steps.State != domain.RunSucceeded {
		t.Fatalf("答复步骤与文件变更未关联同一轮运行 %+v", steps)
	}
	patch := libraryResponse[domain.WorktreeDiffPage](t, libraryRequest(t, api, "GET", path+filePath, "", "", nil), 200)
	if patch.Patch != want || patch.Partial {
		t.Fatalf("历史差异与执行结束时 Git 不符 %q，预期 %q", patch.Patch, want)
	}
	if got := readFile("note.txt"); got.Content != nil || got.Patch != want {
		t.Fatalf("changed worktree after restart = %+v", got)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "note.txt")); err != nil || string(data) != "private user edit\n" {
		t.Fatalf("源目录已变更 %v", err)
	}
	verifyChangesBrowser(t, f.s, "changes")
	archived = true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive changes")); err != nil {
		t.Fatal(err)
	}
	if hasChanges() || len(list("")) != 0 || libraryRequest(t, api, "GET", path+filePath, "", "", nil).Code != 404 ||
		libraryRequest(t, api, "GET", path+filePath+"&content=1", "", "", nil).Code != 404 {
		t.Fatal("归档后仍能访问变更")
	}
}

func verifyChangesBrowser(t *testing.T, service *platform.Service, flow string) {
	t.Helper()
	if os.Getenv("AW_RUN_CHANGES_E2E") != "1" {
		return
	}
	runChatBrowser(t, service, os.Getenv("AW_CHANGES_EVIDENCE"), flow)
}

func runChatBrowser(t *testing.T, service *platform.Service, evidence, flow string) {
	t.Helper()
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, service, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, flow)
	cmd.Dir = evidence
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	} else {
		cmd.Dir = filepath.Join(cmd.Dir, flow)
	}
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验收失败 %v\n%s", err, out)
	}
}

func TestWorkspaceFileRejectsPrivateWorktreePath(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := answerWorkspace{root: directProjectRoot(t)}
	repo.git(t, "init", "-q", "--template=", "-b", "main")
	repo.git(t, "commit", "--allow-empty", "-qm", "初始版本")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	task, _ := f.startCodingTask(t, f.member(t, "文档成员", domain.Permanent))
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "private-path"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		err := os.WriteFile(filepath.Join(req.CWD, ".env"), []byte("fixture-only"), 0600)
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, Text: "完成"}, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var run domain.RunChanges
	waitForLaunchTest(t, func() bool {
		page, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: task.ID})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		run = page.Items[0]
		return true
	})
	if run.Source != "worktree" || len(run.Files) != 1 || run.Files[0].Path != ".env" {
		t.Fatal("expected a stored worktree change for the private path")
	}
	got, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, ".env", run.RunID)
	if !errors.Is(err, domain.Invalid) || got.Content != "" || got.Patch != "" {
		t.Fatalf("private file returned content=%t, patch=%t, err=%v", got.Content != "", got.Patch != "", err)
	}
}
