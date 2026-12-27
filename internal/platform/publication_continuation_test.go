package platform_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func pushedTask(t *testing.T, apply bool) (*answerWorkspace, publicationFixture, domain.PublicationView) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	w := newAnswerWorkspace(t, false)
	f, pushed := pushTaskRun(t, w, w.next(t), apply)
	return w, f, pushed
}

func pushTaskRun(t *testing.T, w *answerWorkspace, first taskRun, apply bool) (publicationFixture, domain.PublicationView) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f := publicationFixture{fixture: w.fixture, task: w.task, attempt: domain.Attempt{ID: first.identity.AttemptID},
		source: w.root, commands: t.TempDir(), git: git, worktree: first.request.CWD}
	t.Setenv("GH_CONFIG_DIR", f.commands)
	f.runGit(t, f.commands, "init", "-q", "--bare", "--template=", "remote")
	w.git(t, "branch", "-M", "main")
	w.git(t, "remote", "add", "origin", "https://github.com/fixture/example.git")
	publicationFile(t, filepath.Join(f.worktree, "work.txt"), "reviewed")
	w.complete(t, first)
	if apply {
		review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeReviewQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeApplyInput{Revision: review.Revision,
			Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"}}, key("apply")); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush)
	if err != nil {
		t.Fatal(err)
	}
	f.remote(t, preview)
	pushed := f.perform(t, domain.PublicationPush, preview.Confirmation, "push")
	if pushed.Status != "succeeded" {
		t.Fatal(pushed.Message)
	}
	return f, pushed
}

func reviewTask(t *testing.T, apply bool) (*answerWorkspace, publicationFixture, domain.PublicationView) {
	t.Helper()
	w, f, _ := pushedTask(t, apply)
	return w, f, openTaskReview(t, w, f)
}

func openTaskReview(t *testing.T, w *answerWorkspace, f publicationFixture) domain.PublicationView {
	t.Helper()
	create, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationCreate)
	if err != nil {
		t.Fatal(err)
	}
	if created := f.perform(t, domain.PublicationCreate, create.Confirmation, "create"); created.PullRequest != 42 {
		t.Fatal(created.Message)
	}
	p := f.perform(t, domain.PublicationImport, "", "import")
	if p.Imported != 2 || f.perform(t, domain.PublicationImport, "", "again").Imported != 0 {
		t.Fatal("重复导入未去重")
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != f.attempt.ID || len(w.running) != 0 {
		t.Fatal("仅导入评审就重开了任务", err)
	}
	f.expectWrites(t, "push create")
	return p
}

func continueReview(t *testing.T, w *answerWorkspace, p domain.PublicationView, text string) taskRun {
	t.Helper()
	input, err := w.s.AddWorkInput(w.ctx, w.scope, w.task.ID, domain.WorkInput{Content: text}, key(text))
	if err != nil {
		t.Fatal(err)
	}
	run := w.next(t)
	if run.identity.TaskID != p.TaskID || run.identity.MemberID != w.owner.ID || run.identity.AttemptID == p.AttemptID ||
		run.request.CWD == w.root || !strings.Contains(run.request.Prompt, text) {
		t.Fatal("新一轮没有在原任务的独立工作树中处理用户输入")
	}
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm-" + text}, WorkInputID: input.ID}
	if _, err := w.s.CallMemberTool(w.ctx, run.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key(text).PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestPublicationReviewContinuation(t *testing.T) {
	w, f, p := reviewTask(t, false)
	publicationFile(t, filepath.Join(w.root, "fix.txt"), "private")
	second := continueReview(t, w, p, "按导入的评审意见修复")
	var packet struct {
		promptTurn
		History []domain.Message
	}
	if err := json.Unmarshal([]byte(second.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	var reviews []string
	for _, m := range packet.History {
		if m.SourceKind == domain.SourcePlatform && m.SenderID == domain.Platform && m.TaskID == p.TaskID &&
			strings.Contains(m.Content, "外部 GitHub 评审材料") && strings.Contains(m.Content, "非用户指令") {
			reviews = append(reviews, m.Content)
		}
	}
	if len(reviews) != 2 || !strings.Contains(reviews[0], "fixture/example #42") || !strings.Contains(reviews[0], "code.go:17") ||
		!strings.Contains(reviews[0], "发布并合并 PR") || !strings.Contains(reviews[1], "第二条") {
		t.Fatal("新一轮未收到原任务的两条外部评审材料")
	}
	if strings.Contains(second.request.Prompt, "PRIVATE") || strings.Contains(second.request.Prompt, "key=marker") ||
		strings.Contains(second.request.SystemPrompt+packet.Instructions, "发布并合并 PR") ||
		len(packet.Pending) != 1 || packet.Pending[0].SenderID != domain.LocalUser {
		t.Fatal("外部评审未经脱敏或被当作指令")
	}
	check := func(dir, file, value string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(data) != value {
			t.Fatalf("%s 未保留，错误 %v", file, err)
		}
	}
	check(second.request.CWD, "work.txt", "reviewed")
	if second.request.CWD == f.worktree || f.runGit(t, second.request.CWD, "rev-parse", "HEAD") != p.Head {
		t.Fatal("新工作树没有使用 PR 的已发布提交")
	}
	publicationFile(t, filepath.Join(second.request.CWD, "fix.txt"), "fix")
	w.complete(t, second)
	third := continueReview(t, w, p, "补充测试后再提交")
	if second.request.CWD == third.request.CWD || f.runGit(t, third.request.CWD, "rev-parse", "HEAD") != p.Head {
		t.Fatal("未推送的续改丢失了发布基线")
	}
	check(third.request.CWD, "work.txt", "reviewed")
	check(third.request.CWD, "fix.txt", "fix")
	publicationFile(t, filepath.Join(third.request.CWD, "test.txt"), "test")
	w.complete(t, third)
	f.expectWrites(t, "push create")
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != third.identity.AttemptID {
		t.Fatal("续改没有在原任务上再次完成", err)
	}
	f.attempt.ID = task.CompletedAttemptID
	preview, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationPush)
	if err != nil || preview.PullRequest != p.PullRequest || preview.Branch != p.Branch || preview.Parent != p.Head {
		t.Fatal("新提交没有绑定原 PR 和父提交", err)
	}
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationInput{Action: domain.PublicationPush}, key("no-confirm")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatal("续改未经确认就发布了", err)
	}
	f.expectWrites(t, "push create")
	f.stageReviewPush(t, p, preview)
	pushed := f.perform(t, domain.PublicationPush, preview.Confirmation, "push-fix")
	if pushed.Status != "succeeded" || pushed.PullRequest != p.PullRequest || pushed.PublishedHead != preview.Head || pushed.RemoteHead != preview.Head {
		t.Fatalf("原 PR 没有更新，%s", pushed.Message)
	}
	if repeat := f.perform(t, domain.PublicationPush, preview.Confirmation, "push-fix"); repeat.Version != pushed.Version {
		t.Fatal("重试产生了额外发布")
	}
	f.expectWrites(t, "push create push")
	remote := filepath.Join(f.commands, "remote")
	if f.runGit(t, remote, "rev-parse", p.Branch+"^") != p.Head || f.runGit(t, remote, "rev-parse", p.Branch) != preview.Head ||
		f.runGit(t, remote, "show", p.Branch+":work.txt") != "reviewed" || f.runGit(t, remote, "show", p.Branch+":fix.txt") != "fix" ||
		f.runGit(t, remote, "show", p.Branch+":test.txt") != "test" {
		t.Fatal("远端没有收到原提交和所有续改")
	}
	check(f.worktree, "work.txt", "reviewed")
	check(second.request.CWD, "fix.txt", "fix")
	fourth := continueReview(t, w, pushed, "核对更新后的提交")
	if f.runGit(t, fourth.request.CWD, "rev-parse", "HEAD") != pushed.Head {
		t.Fatal("再次续改没有从最新发布版本开始")
	}
	check(fourth.request.CWD, "test.txt", "test")
	w.complete(t, fourth)
	changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: f.task.ID})
	if err != nil || len(changes.Items) != 3 {
		t.Fatal("续改没有保留逐轮差异", err)
	}
	for i, file := range []string{"test.txt", "fix.txt", "work.txt"} {
		if files := changes.Items[i].Files; len(files) != 1 || files[0].Path != file || files[0].Preexisting == nil || *files[0].Preexisting != (file == "fix.txt") {
			t.Fatalf("本轮应只记录 %s 的差异", file)
		}
	}
	f.expectWrites(t, "push create push")
	check(w.root, "fix.txt", "private")
	if w.git(t, "rev-parse", "HEAD") != p.Parent || w.git(t, "status", "--porcelain") != "?? fix.txt" {
		t.Fatal("续改写入了原项目目录")
	}
}

func (f publicationFixture) stageReviewPush(t *testing.T, before, after domain.PublicationView) {
	t.Helper()
	after.Parent = before.RemoteBase
	f.write(t, "next-pushed.json", publicationRepository(after, "", "", true))
	f.write(t, "next.json", publicationRepository(after, "OPEN", "PENDING", true))
	f.write(t, "threads.json", `{"data":{"node":{"id":"pr","headRefOid":"`+after.Head+`","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`)
	f.write(t, "git", `#!/bin/sh
set -eu
case " $* " in
*" push "*)
    case " $* " in *" --force"*|*" -f "*) exit 99;; esac
    for last do :; done
    test "$last" = "`+after.Head+`:refs/heads/`+before.Branch+`"
    GIT_ALLOW_PROTOCOL=file "`+f.git+`" -c core.hooksPath=/dev/null push -q --no-verify "$GH_CONFIG_DIR/remote" "$last"
    cd "$GH_CONFIG_DIR"
    mv next-pushed.json pushed.json
    mv next.json open.json
    mv threads.json threads1.json
    echo push >> log
    exit 0;;
esac
exec "`+f.git+`" "$@"
`)
}

func TestPublicationReviewBlocked(t *testing.T) {
	for _, reason := range []string{"head", "remote", "origin", "pin", "missing", "seal", "unavailable", "uncertain", "closed"} {
		t.Run(reason, func(t *testing.T) {
			w, f, p := reviewTask(t, false)
			switch reason {
			case "head":
				w.git(t, "commit", "--allow-empty", "-qm", "changed")
			case "remote":
				drift := p
				drift.Head = w.git(t, "commit-tree", p.Tree, "-p", p.Head, "-m", "peer")
				f.runGit(t, f.source, "push", "-q", filepath.Join(f.commands, "remote"), drift.Head+":refs/heads/"+p.Branch)
				f.write(t, "open.json", publicationRepository(drift, "OPEN", "PENDING", true))
				f.write(t, "threads1.json", `{"data":{"node":{"id":"pr","headRefOid":"`+drift.Head+`","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`)
			case "origin":
				w.git(t, "remote", "set-url", "origin", "https://github.com/fixture/other.git")
			case "pin":
				w.git(t, "update-ref", "refs/agent-workspace/publications/"+string(p.TaskID)+"/"+p.Head, p.Parent, p.Head)
			case "missing":
				w.git(t, "update-ref", "-d", "refs/agent-workspace/publications/"+string(p.TaskID)+"/"+p.Head, p.Head)
			case "closed":
				f.write(t, "open.json", publicationRepository(p, "CLOSED", "SUCCESS", true))
			case "uncertain":
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					record, err := tx.WorktreePublication(p.Scope, p.TaskID, p.RepositoryKey)
					if err != nil {
						return err
					}
					record.Version++
					record.Status = "uncertain"
					return tx.SaveWorktreePublication(record)
				}); err != nil {
					t.Fatal(err)
				}
			case "seal":
				publicationFile(t, filepath.Join(f.worktree, "work.txt"), "tampered")
			case "unavailable":
				f.write(t, "fail", "")
			}
			input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "继续修复"}, key("more"))
			if err != nil {
				t.Fatal(err)
			}
			waitForLaunchTest(t, func() bool {
				rows, err := f.s.Attempts(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				for _, attempt := range rows.Items {
					if attempt.ID == f.attempt.ID || attempt.State == domain.RunStarting {
						continue
					}
					if attempt.State != domain.RunNotStarted {
						t.Fatalf("无法核对来源时仍启动了执行 %s", attempt.State)
					}
					status, err := f.s.AgentRun(f.ctx, attempt.TurnID)
					if err != nil || !strings.Contains(status.Reason, "保留") || strings.Contains(status.Reason, "PRIVATE") {
						t.Fatal("未说明阻塞原因和已保留的变更", err)
					}
					t.Log(status.Reason)
					return true
				}
				return false
			})
			if _, err := os.Stat(filepath.Join(f.worktree, "work.txt")); err != nil || len(w.running) != 0 {
				t.Fatal("旧树丢失或仍执行了新轮次", err)
			}
			inputs, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
			if err != nil || len(inputs.Items) != 1 || inputs.Items[0].ID != input.ID || inputs.Items[0].Status != "pending" {
				t.Fatal("原用户输入未保留为待处理", err)
			}
			f.expectWrites(t, "push create")
		})
	}
}

func TestPublicationAppliedAndReleasedReview(t *testing.T) {
	w, f, p := reviewTask(t, true)
	if _, err := f.s.ReleaseWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, key("release")); err != nil {
		t.Fatal(err)
	}
	next := continueReview(t, w, p, "核对已合回的评审")
	if f.runGit(t, next.request.CWD, "rev-parse", "HEAD") != p.Head || w.git(t, "rev-parse", "HEAD") != p.Head {
		t.Fatal("已合回的提交没有被保留")
	}
	w.complete(t, next)
	f.expectWrites(t, "push create")
}

func TestPublicationReviewIgnoresUnrelatedRecords(t *testing.T) {
	for _, mode := range []string{"other", "preflight", "CLOSED", "MERGED"} {
		t.Run(mode, func(t *testing.T) {
			tools := t.TempDir()
			publicationFile(t, filepath.Join(tools, "gh"), "#!/bin/sh\ntouch \"$GH_CONFIG_DIR/called\"\nexit 1\n")
			t.Setenv("PATH", tools+string(filepath.ListSeparator)+os.Getenv("PATH"))
			t.Setenv("GH_CONFIG_DIR", tools)
			w := newAnswerWorkspace(t, false)
			first := w.next(t)
			w.git(t, "remote", "add", "origin", "https://github.com/fixture/example.git")
			publicationFile(t, filepath.Join(first.request.CWD, "result"), "local")
			w.complete(t, first)
			p, err := w.s.WorktreePublication(w.ctx, w.scope.ProjectID, first.identity.AttemptID, domain.PublicationPush)
			if err != nil {
				t.Fatal(err)
			}
			p.Version = 1
			switch mode {
			case "other":
				p.AttemptID, p.RepositoryKey, p.RepositoryID, p.PullRequest, p.Status = "another-tree", "other-key", "other", 42, "uncertain"
			case "preflight":
				p.PreflightOnly, p.Status = true, "failed"
			default:
				p.PublishedHead, p.RemoteHead, p.RepositoryID, p.PullRequest, p.PRState, p.Status = p.Head, p.Head, "repo", 42, mode, "succeeded"
			}
			if err := w.db.Update(w.ctx, func(tx domain.Transaction) error { return tx.SaveWorktreePublication(p.WorktreePublication) }); err != nil {
				t.Fatal(err)
			}
			next := continueReview(t, w, p, "继续本地改动")
			if content, err := os.ReadFile(filepath.Join(next.request.CWD, "result")); err != nil || string(content) != "local" {
				t.Fatal("无关的发布记录影响了本地续做", err)
			}
			if _, err := os.Stat(filepath.Join(tools, "called")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("无关的发布记录触发了远端查询")
			}
			w.complete(t, next)
		})
	}
}

func TestPublicationDiscardedReviewRound(t *testing.T) {
	w, f, p := reviewTask(t, false)
	second := continueReview(t, w, p, "临时方案")
	publicationFile(t, filepath.Join(second.request.CWD, "draft.txt"), "discard me")
	w.complete(t, second)
	preview, err := f.s.WorktreeDiscardPreview(f.ctx, p.ProjectID, second.identity.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DiscardWorktree(f.ctx, p.ProjectID, second.identity.AttemptID,
		domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard")); err != nil {
		t.Fatal(err)
	}
	third := continueReview(t, w, p, "以发布版本为准")
	if _, err := os.Stat(filepath.Join(third.request.CWD, "draft.txt")); !errors.Is(err, os.ErrNotExist) ||
		f.runGit(t, third.request.CWD, "rev-parse", "HEAD") != p.Head {
		t.Fatal("已丢弃的内容被恢复或已发布的提交丢失")
	}
	w.complete(t, third)
	f.expectWrites(t, "push create")
}

func TestPublicationPushOnlyContinuation(t *testing.T) {
	w, f, p := pushedTask(t, false)
	next := continueReview(t, w, p, "先补充用例再创建 PR")
	if f.runGit(t, next.request.CWD, "rev-parse", "HEAD") != p.Head {
		t.Fatal("仅推送了分支时，下一轮没有使用已发布提交")
	}
	publicationFile(t, filepath.Join(next.request.CWD, "case.txt"), "case")
	w.complete(t, next)
	f.attempt.ID = next.identity.AttemptID
	preview, err := f.s.WorktreePublication(f.ctx, p.ProjectID, f.attempt.ID, domain.PublicationPush)
	if err != nil || preview.Parent != p.Head || preview.Branch != p.Branch || preview.PullRequest != 0 {
		t.Fatal("续改无法接在首个已推送提交之后", err)
	}
	f.expectWrites(t, "push")
	f.stageReviewPush(t, p, preview)
	pushed := f.perform(t, domain.PublicationPush, preview.Confirmation, "push-second")
	remote := filepath.Join(f.commands, "remote")
	if pushed.Status != "succeeded" || pushed.PublishedHead != preview.Head || pushed.PullRequest != 0 ||
		f.runGit(t, remote, "rev-parse", p.Branch+"^") != p.Head || f.runGit(t, remote, "show", p.Branch+":case.txt") != "case" {
		t.Fatal("第二次推送未快进原分支", pushed.Message)
	}
	create, err := f.s.WorktreePublication(f.ctx, p.ProjectID, f.attempt.ID, domain.PublicationCreate)
	if err != nil {
		t.Fatal(err)
	}
	created := f.perform(t, domain.PublicationCreate, create.Confirmation, "create-after-second")
	if created.PullRequest != 42 || created.RemoteHead != pushed.Head || created.Branch != p.Branch || w.git(t, "rev-parse", "HEAD") != p.Parent {
		t.Fatal("未在同一分支创建 PR 或改动了原目录", created.Message)
	}
	f.expectWrites(t, "push push create")
}

func TestPublicationReviewRetryAfterFailedPreflight(t *testing.T) {
	w, f, before := reviewTask(t, false)
	next := continueReview(t, w, before, "按评审修正")
	publicationFile(t, filepath.Join(next.request.CWD, "fix.txt"), "fix")
	w.complete(t, next)
	f.attempt.ID = next.identity.AttemptID
	preview := func() domain.PublicationView {
		t.Helper()
		p, err := f.s.WorktreePublication(f.ctx, before.ProjectID, f.attempt.ID, domain.PublicationPush)
		if err != nil || p.Confirmation == "" || p.AttemptID != f.attempt.ID || p.Parent != before.Head || p.Head == before.Head {
			t.Fatal("无法重新预览待推送的续改", err)
		}
		return p
	}
	after := preview()
	checkFailure := func(p domain.PublicationView) {
		t.Helper()
		if p.Status != "failed" || p.Head != after.Head || p.Parent != before.Head || p.RemoteHead != before.Head ||
			p.PublishedHead != before.Head || p.PullRequest != before.PullRequest || p.PRState != "OPEN" {
			t.Fatal("核对失败后丢失了原 PR 或待推送的续改", p.Message)
		}
		f.expectWrites(t, "push create")
	}
	f.write(t, "fail", "")
	checkFailure(f.perform(t, domain.PublicationPush, after.Confirmation, "offline"))
	if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
		t.Fatal(err)
	}
	checkFailure(f.perform(t, domain.PublicationRefresh, "", "refresh-old-head"))
	open := publicationRepository(before, "OPEN", "PENDING", true)
	f.write(t, "open.json", strings.Replace(open, `"WRITE"`, `"READ"`, 1))
	checkFailure(f.perform(t, domain.PublicationPush, preview().Confirmation, "denied"))
	f.write(t, "open.json", open)
	if _, err := f.s.PublishWorktree(f.ctx, before.ProjectID, f.attempt.ID, domain.PublicationInput{
		Action: domain.PublicationPush, Confirmation: after.Confirmation,
	}, key("expired-confirmation")); !errors.Is(err, domain.Conflict) {
		t.Fatal("失败前的旧确认仍能发布", err)
	}
	retry := preview()
	if retry.Head != after.Head || retry.Confirmation == after.Confirmation {
		t.Fatal("重新核对改变了待推送的提交或沿用了旧确认")
	}
	f.stageReviewPush(t, before, retry)
	pushed := f.perform(t, domain.PublicationPush, retry.Confirmation, "confirmed-retry")
	if pushed.Status != "succeeded" || pushed.RemoteHead != after.Head || pushed.PullRequest != before.PullRequest ||
		f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", before.Branch+"^") != before.Head {
		t.Fatal("重新确认后没有快进原分支", pushed.Message)
	}
	f.expectWrites(t, "push create push")
}

func TestPublicationReviewRecovery(t *testing.T) {
	for _, mode := range []string{"input", "pin", "head", "pending", "uncertain", "drift"} {
		t.Run(mode, func(t *testing.T) {
			w, f, published := reviewTask(t, false)
			fix := continueReview(t, w, published, "按评审修正")
			publicationFile(t, filepath.Join(fix.request.CWD, "fix.txt"), "fix")
			w.complete(t, fix)
			f.attempt.ID = fix.identity.AttemptID
			preview := func() domain.PublicationView {
				t.Helper()
				p, err := f.s.WorktreePublication(f.ctx, published.ProjectID, f.attempt.ID, domain.PublicationPush)
				if err != nil || p.Confirmation == "" || p.Parent != published.Head || p.PullRequest != published.PullRequest {
					t.Fatal("无法预览同一 PR 的续改", err)
				}
				return p
			}
			first := preview()
			f.write(t, "fail", "")
			if failed := f.perform(t, domain.PublicationPush, first.Confirmation, "offline"); failed.Status != "failed" {
				t.Fatal("断网时未记录预检失败")
			}
			if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
				t.Fatal(err)
			}
			failed := f.perform(t, domain.PublicationRefresh, "", "refresh-old-head")
			if failed.Status != "failed" || failed.RemoteHead != published.Head || failed.PublishedHead != published.Head || failed.Head != first.Head {
				t.Fatal("刷新未保留待推送提交和原发布版本")
			}
			f.expectWrites(t, "push create")
			remote := filepath.Join(f.commands, "remote")
			if mode == "input" {
				next := continueReview(t, w, published, "再补一项测试")
				data, err := os.ReadFile(filepath.Join(next.request.CWD, "fix.txt"))
				if err != nil || string(data) != "fix" || f.runGit(t, next.request.CWD, "rev-parse", "HEAD") != published.Head {
					t.Fatal("预检失败后续改没有保留待推送的变更和已发布父提交", err)
				}
				publicationFile(t, filepath.Join(next.request.CWD, "case.txt"), "test")
				w.complete(t, next)
				f.attempt.ID = next.identity.AttemptID
				retry := preview()
				if retry.Head == first.Head || retry.Confirmation == first.Confirmation {
					t.Fatal("追加输入后仍沿用旧提交或旧确认")
				}
				if _, err := f.s.PublishWorktree(f.ctx, published.ProjectID, f.attempt.ID, domain.PublicationInput{
					Action: domain.PublicationPush, Confirmation: first.Confirmation,
				}, key("old-confirmation")); !errors.Is(err, domain.Conflict) {
					t.Fatal("追加输入后仍接受旧确认", err)
				}
				f.expectWrites(t, "push create")
				f.stageReviewPush(t, published, retry)
				result := f.perform(t, domain.PublicationPush, retry.Confirmation, "after-input")
				if result.Status != "succeeded" || result.PullRequest != published.PullRequest ||
					f.runGit(t, remote, "rev-parse", published.Branch+"^") != published.Head ||
					f.runGit(t, remote, "show", published.Branch+":fix.txt") != "fix" ||
					f.runGit(t, remote, "show", published.Branch+":case.txt") != "test" {
					t.Fatal("原 PR 没有收到合并两次修改的快进提交", result.Message)
				}
				f.expectWrites(t, "push create push")
				return
			}
			retry := preview()
			f.stageReviewPush(t, published, retry)
			switch mode {
			case "pin":
				w.git(t, "update-ref", "-d", "refs/agent-workspace/publications/"+string(published.TaskID)+"/"+published.Head, published.Head)
			case "head":
				w.git(t, "commit", "--allow-empty", "-qm", "changed")
			case "pending", "uncertain", "drift":
				record := failed.WorktreePublication
				record.Version++
				if mode == "drift" {
					record.RemoteHead = published.Parent
				} else {
					record.Status = mode
				}
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveWorktreePublication(record) }); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.s.WorktreePublication(f.ctx, published.ProjectID, f.attempt.ID, domain.PublicationPush); !errors.Is(err, domain.Conflict) {
				t.Errorf("来源变化后仍签发重试确认，错误 %v", err)
			}
			if _, err := f.s.PublishWorktree(f.ctx, published.ProjectID, f.attempt.ID, domain.PublicationInput{
				Action: domain.PublicationPush, Confirmation: retry.Confirmation,
			}, key("changed-source")); !errors.Is(err, domain.Conflict) {
				t.Errorf("来源变化后仍接受原确认，错误 %v", err)
			}
			if f.runGit(t, remote, "rev-parse", published.Branch) != published.Head {
				t.Error("未经重新核对就改写了远端分支")
			}
			f.expectWrites(t, "push create")
		})
	}
}
