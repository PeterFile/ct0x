package platform_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func directProjectRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestChatProjectChanges(t *testing.T) {
	root := directProjectRoot(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v", out, err)
		}
		return string(out)
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("copy.txt", "base\nold\n")
	git("add", "copy.txt")
	git("commit", "-qm", "base")
	write("copy.txt", "draft\nold\n")
	write("other.txt", "private\n")
	write(".env", "TOKEN=old\n")
	if err := os.Symlink("other.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "执行成员", domain.Permanent)
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "direct"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		case <-finish:
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "direct", Text: "已更新"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "改文案", RecipientMemberIDs: []domain.ID{worker.ID}}, key("direct-edit"))
	req := nextRun(t, f.p)
	if req.CWD != root {
		t.Fatalf("主频道没有进入当前项目，工作目录为 %s", filepath.Base(req.CWD))
	}
	write("copy.txt", "draft\nnew\nconcurrent\n")
	write(".env", "TOKEN=new\n")
	close(finish)
	var row domain.RunChanges
	waitFor(t, func() bool {
		rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.Items) != 1 {
			return false
		}
		row = rows.Items[0]
		return true
	})
	if row.TaskID != "" || row.AttemptID != "" || row.TriggerMessageID != msg.Message.ID || row.ReplyMessageID == "" || row.MemberID != worker.ID || row.Attribution != "observed" || len(row.Files) != 1 {
		t.Fatalf("错误的聊天变更来源 %+v", row)
	}
	file := row.Files[0]
	if file.Path != "copy.txt" || file.Preexisting == nil || !*file.Preexisting || file.Attribution != "observed" || file.Additions != 2 || file.Deletions != 1 {
		t.Fatalf("没有区分原有草稿和运行期间的修改 %+v", file)
	}
	patch, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, row.RunID, file.Key)
	if err != nil || !strings.Contains(patch.Patch, "-old\n+new\n+concurrent") || strings.Contains(patch.Patch, "+draft") {
		t.Fatalf("变更基线有误 %q %v", patch.Patch, err)
	}
	if git("diff", "--cached") != "" || !strings.Contains(git("diff"), "+draft") {
		t.Fatal("用户修改或暂存区改变")
	}
}

func TestChatProjectIsolatesSeparateMessages(t *testing.T) {
	root := directProjectRoot(t)
	writeProjectFile(t, root, "shared", "a\nunchanged\nb\nunchanged\nc\n")
	f, a, b, ready := independentProject(t, root)
	send := func(member domain.Member, text string) budgetedDiscussionRun {
		f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(string(member.ID)))
		r := takeBudgetedDiscussionRuns(t, ready, f.scope, member)[member.ID]
		if r.request.CWD == root || !strings.Contains(r.request.Prompt, text) {
			t.Fatal("指定成员没有在独立副本收到自己的输入")
		}
		return r
	}
	first := send(a, "修正文案的首行和中间一行")
	second := send(b, "调整文案的首尾")
	if first.request.CWD == second.request.CWD {
		t.Fatal("两位成员同时进入同一目录")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.AllClaimedExecutionRoots()
		if err != nil {
			return err
		}
		if len(claims) != 4 {
			t.Fatalf("每人应保留副本和来源占用 %+v", claims)
		}
		for _, held := range claims {
			if held.SharedSource != (held.ResolvedRoot == root) || held.AttemptID != "" {
				t.Fatalf("项目来源与实际工作位置不符 %+v", held)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, first.request.CWD, "shared", "A\nunchanged\nB\nunchanged\nc\n")
	writeProjectFile(t, second.request.CWD, "shared", "A\nunchanged\nb\nunchanged\nC\n")
	for _, r := range []budgetedDiscussionRun{first, second} {
		writeProjectFile(t, r.request.CWD, "same", "相同内容")
		r.finish <- "文案已更新"
		awaitProjectReceipt(t, f, r.id.TurnID)
	}
	if projectFileText(t, root, "shared") != "A\nunchanged\nB\nunchanged\nC\n" || projectFileText(t, root, "same") != "相同内容" {
		t.Fatal("非重叠修改没有合并")
	}
	rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: second.id.TurnID})
	if err != nil || len(rows.Items) != 1 || len(rows.Items[0].Files) != 1 || rows.Items[0].Files[0].Path != "shared" {
		t.Fatalf("相同结果被重复归属 %+v %v", rows, err)
	}
	file := rows.Items[0].Files[0]
	early := artifactsByRun(t, f, first.id.TurnID)["shared"]
	latest := artifactsByRun(t, f, second.id.TurnID)["shared"]
	if early.ArtifactID != latest.ArtifactID || latest.Version != 2 || latest.Attribution != "isolated" || latest.FileKey != file.Key || artifactText(t, f, early.ID, "") != "A\nunchanged\nB\nunchanged\nc\n" || artifactText(t, f, latest.ID, "") != projectFileText(t, root, "shared") {
		t.Fatalf("并发写入历史没有保留实际合并结果 %+v %+v", early, latest)
	}
	patch, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, second.id.TurnID, file.Key)
	if err != nil || file.Additions != 1 || !strings.Contains(patch.Patch, "+C") || strings.Contains(patch.Patch, "+A") || strings.Contains(patch.Patch, "+B") {
		t.Fatalf("第二人应只计入自己新增的修改 %q %v", patch.Patch, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.AllClaimedExecutionRoots()
		if len(claims) != 0 {
			t.Fatal("终态仍占用目录")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDirectProjectBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHANGES_E2E") != "1" {
		t.Skip("需要浏览器")
	}
	root := directProjectRoot(t)
	other := t.TempDir()
	git := func(path, stdin string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", path, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	check := func(args ...string) string {
		t.Helper()
		out, err := git(root, "", args...)
		if err != nil {
			t.Fatalf("git %s: %v", out, err)
		}
		return out
	}
	check("init", "-q")
	const base = "旧说明\n1\n2\n3\n4\n旧标题\n"
	const draft = "我的草稿\n1\n2\n3\n4\n旧标题\n"
	const edited = "我的草稿\n1\n2\n3\n4\n新标题\n"
	name := filepath.Join(root, "copy.txt")
	if err := os.WriteFile(name, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	check("add", "copy.txt")
	check("commit", "-qm", "base")
	if err := os.WriteFile(name, []byte(draft), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scratch.txt"), []byte("私人笔记"), 0600); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	member := f.member(t, "执行成员", domain.Permanent)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &member.ID}, key("choose default")); err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunFailed, Process: process, AcceptedAt: &at, NativeSessionID: "direct", FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "direct"}); err != nil {
			return receipt, err
		}
		if req.CWD != root {
			return receipt, errors.New("主频道没有进入原目录")
		}
		switch {
		case strings.Contains(req.Prompt, "把旧说明改成新说明"):
			path := filepath.Join(other, "conflict")
			if _, err := git(root, "", "worktree", "add", "-q", "-b", "conflict", path, "HEAD"); err != nil {
				return receipt, err
			}
			patch := "--- a/copy.txt\n+++ b/copy.txt\n@@ -1,4 +1,4 @@\n-我的草稿\n+新说明\n 1\n 2\n 3\n"
			if out, err := git(path, patch, "apply", "--check", "--index", "-"); err == nil || !strings.Contains(out, "copy.txt") {
				return receipt, errors.New("重叠修改未识别")
			}
			receipt.Text = "说明行和用户草稿冲突，未提交"
		case strings.Contains(req.Prompt, "单独开树提交"):
			path := filepath.Join(other, "selected")
			if _, err := git(root, "", "worktree", "add", "-q", "-b", "selected", path, "HEAD"); err != nil {
				return receipt, err
			}
			patch := "--- a/copy.txt\n+++ b/copy.txt\n@@ -3,4 +3,4 @@\n 2\n 3\n 4\n-旧标题\n+新标题\n"
			if _, err := git(path, patch, "apply", "--index", "-"); err != nil {
				return receipt, err
			}
			if _, err := git(path, "", "commit", "-qm", "selected"); err != nil {
				return receipt, err
			}
			receipt.Text = "已单独提交标题"
		case strings.Contains(req.Prompt, "把标题改成新标题"):
			if err := os.WriteFile(name, []byte(edited), 0600); err != nil {
				return receipt, err
			}
			receipt.Text = "标题已更新"
		default:
			return receipt, errors.New("意外请求")
		}
		done := time.Now().UTC()
		receipt.FinishedAt, receipt.State = &done, domain.RunSucceeded
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	verifyChangesBrowser(t, f.s, "direct-project")
	if actual := check("show", "selected:copy.txt"); actual != strings.Replace(base, "旧标题", "新标题", 1) {
		t.Fatalf("单独提交包含其他改动 %q", actual)
	}
	if check("diff", "--name-only", "HEAD", "selected") != "copy.txt\n" || check("diff", "--cached") != "" || check("rev-parse", "conflict") != check("rev-parse", "HEAD") {
		t.Fatal("原目录或冲突树产生未授权提交")
	}
	if actual, err := os.ReadFile(name); err != nil || string(actual) != edited {
		t.Fatalf("原文案或草稿丢失 %q %v", actual, err)
	}
	if actual, err := os.ReadFile(filepath.Join(root, "scratch.txt")); err != nil || string(actual) != "私人笔记" {
		t.Fatal("无关草稿丢失")
	}
	t.Logf("临时仓库提交差异 %s，原目录差异 %s", check("diff", "--unified=0", "HEAD", "selected"), check("diff", "--unified=0"))
}

func TestChatAlongsidePrivateProjectCopies(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := answerWorkspace{root: root}
	repo.git(t, "init", "-q")
	write := func(dir, file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "note.txt", "base\n")
	repo.git(t, "add", "note.txt")
	repo.git(t, "commit", "-qm", "base")
	write(root, "draft.txt", "private draft\n")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	f.serviceConfig.MaxActive = 3
	reopenFixture(t, &f)
	owner := f.member(t, "负责人", domain.Permanent)
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: string(req.SessionID)}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-finish:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: string(req.SessionID), Text: "已处理"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := func() string {
		t.Helper()
		select {
		case req := <-f.p.runs:
			return req.CWD
		case <-time.After(24 * time.Second):
			t.Fatal("并行轮次未启动")
			return ""
		}
	}
	copies := map[domain.ID]string{}
	seen := map[string]bool{root: true}
	for _, body := range []string{"版本甲", "版本乙"} {
		task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: body, AssigneeMemberID: owner.ID, Kind: domain.CodingTask}, key(body))
		if err != nil {
			t.Fatal(err)
		}
		dir := next()
		if dir == "" || seen[dir] {
			t.Fatal("任务没有使用独立副本")
		}
		seen[dir] = true
		if _, err := os.Stat(filepath.Join(dir, "draft.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("工作树带入了用户草稿")
		}
		write(dir, "note.txt", body+"\n")
		copies[task.ID] = body
	}
	source := f.message(t, domain.MessageInput{Content: "只查进度", RecipientMemberIDs: []domain.ID{owner.ID}}, key("parallel chat"))
	chat := next()
	if seen[chat] || projectFileText(t, chat, "draft.txt") != "private draft\n" || projectFileText(t, chat, "note.txt") != "base\n" {
		t.Fatal("查询进度未隔开任务工作树和当前项目，或遗漏了已有草稿")
	}
	write(chat, "chat-only", "do not install")
	close(finish)
	run := waitForContextRun(t, f, f.scope, owner.ID, source.Message.ID)
	if _, err := os.Stat(filepath.Join(root, "chat-only")); !os.IsNotExist(err) || run.HasChanges {
		t.Fatal("查询进度时写入了项目")
	}
	var changes []domain.RunChanges
	for deadline := time.Now().Add(25 * time.Second); ; {
		page, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 2 {
			changes = page.Items
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("两份独立差异未到达 %+v", page)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, run := range changes {
		if run.Source != "worktree" || len(run.Files) != 1 || run.Files[0].Path != "note.txt" || copies[run.TaskID] == "" {
			t.Fatalf("工作树差异来源错误 %+v", run)
		}
		patch, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, run.RunID, run.Files[0].Key)
		if err != nil || !strings.Contains(patch.Patch, "+"+copies[run.TaskID]) {
			t.Fatalf("任务读取了别人的修改 %q %v", patch.Patch, err)
		}
		delete(copies, run.TaskID)
	}
	first, second := changes[0], changes[1]
	in := domain.WorktreeApplyInput{Revision: first.Revision, Message: "合回一份修改", Author: domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}}
	if result, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, first.AttemptID, in, key("dirty apply")); !errors.Is(err, domain.Conflict) || result.Applied {
		t.Fatalf("存在未跟踪草稿时直接合回没有受阻 %+v %v", result, err)
	}
	ready, err := f.s.WorktreeThreeWay(f.ctx, f.scope.ProjectID, first.AttemptID, first.Revision)
	if err != nil || ready.State != domain.WorktreeMergeReady {
		t.Fatalf("无关草稿不应妨碍三方合回 %+v %v", ready, err)
	}
	in.Mode, in.MergeVersion = domain.WorktreeApplyThreeWay, ready.Version
	result, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, first.AttemptID, in, key("apply"))
	if err != nil || !result.Applied {
		t.Fatalf("首个任务未合回 %+v %v", result, err)
	}
	plan, err := f.s.WorktreeThreeWay(f.ctx, f.scope.ProjectID, second.AttemptID, second.Revision)
	if err != nil || plan.State != domain.WorktreeMergeConflict || len(plan.Paths) != 1 || plan.Paths[0].Path != "note.txt" {
		t.Fatalf("同一行冲突未识别 %+v %v", plan, err)
	}
	if draft, err := os.ReadFile(filepath.Join(root, "draft.txt")); err != nil || string(draft) != "private draft\n" {
		t.Fatal("用户草稿已改变")
	}
}

func TestChatWorkHandoff(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := answerWorkspace{root: root}
	repo.git(t, "init", "-q")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("label.txt", "before")
	repo.git(t, "add", "label.txt")
	repo.git(t, "commit", "-qm", "base")
	write("draft.txt", "private draft")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	admin := f.member(t, "默认接话人", domain.Permanent)
	owner := f.member(t, "接手成员", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	ready := budgetedDiscussionProvider(f)
	if err = f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "修复导出文案并核对关联页面"}, key("source")).Message
	chat := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
	if chat.request.CWD == root || projectFileText(t, chat.request.CWD, "label.txt") != "before" {
		t.Fatal("主频道没有使用当前项目的独立副本")
	}
	writeProjectFile(t, chat.request.CWD, "label.txt", "after")
	in := domain.ToolCreateTaskInput{SourceMessageID: source.ID, Title: "导出文案", AssigneeMemberID: owner.ID, Handoff: "已调整导出按钮，待同步详情页", HandoffFiles: []string{"label.txt"}}
	call := func(k string) (domain.ID, error) {
		in.IdempotencyKey = k
		raw, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: in, PayloadSHA256: key(k).PayloadSHA256})
		if err != nil {
			return "", err
		}
		task := raw.(domain.MessageResult).Task
		if task == nil {
			t.Fatal("没有创建子区")
		}
		return task.ID, nil
	}
	in.HandoffFiles = []string{"../label.txt"}
	if _, err := call("unsafe"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("未拒绝项目外路径 %v", err)
	}
	in.HandoffFiles = []string{"label.txt"}
	first, err := call("create")
	if err != nil {
		t.Fatal(err)
	}
	again, err := call("retry")
	if err != nil || first != again {
		t.Fatalf("重复交接 %v", err)
	}
	chat.finish <- ""
	select {
	case work := <-ready:
		defer func() { work.finish <- "" }()
		req := work.request
		if work.id.TaskID != first || work.id.MemberID != owner.ID || req.CWD == root || !strings.Contains(req.Prompt, source.Content) || strings.Count(req.Prompt, in.Handoff) != 1 || !strings.Contains(req.Prompt, "label.txt") || !strings.Contains(req.Prompt, root) {
			t.Fatal("负责人没有收到独立工作树、原话与唯一的原目录文件交接")
		}
		if _, err := os.Stat(filepath.Join(req.CWD, "draft.txt")); !os.IsNotExist(err) {
			t.Fatal("工作树混入用户草稿")
		}
		if body, err := os.ReadFile(filepath.Join(root, "label.txt")); err != nil || string(body) != "after" {
			t.Fatal("原目录进展丢失")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("未收到交接任务")
	}
}
