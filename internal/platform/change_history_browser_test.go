package platform_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProjectAndTaskChangeHistory(t *testing.T) {
	repo := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		output, err := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
		return string(output)
	}
	git(repo, "init", "-q")
	git(repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "base")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo)
	other := f
	other.scope = f.fixtureChannel(t, "文档", "history channel")
	developer := f.member(t, "开发成员", domain.Permanent)
	documenter := other.member(t, "文档成员", domain.Permanent)
	first, _ := f.authorizeWrite(t, developer, repo)
	second, _ := other.authorizeWrite(t, documenter, repo)
	type edit struct {
		request  domain.RunRequest
		response chan string
	}
	worktree := make(chan edit)
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		text := "已收到"
		if strings.Contains(request.CWD, "/worktrees/") {
			response := make(chan string, 1)
			select {
			case worktree <- edit{request, response}:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
			select {
			case text = <-response:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, Text: text}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	changes := func(task domain.ID, before string, limit int) domain.Page[domain.RunChanges] {
		t.Helper()
		page, err := f.s.Changes(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID}, domain.ChangesQuery{
			PageQuery: domain.PageQuery{Before: before, Limit: limit}, TaskID: task,
		})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	var question domain.Decision
	expected := make(map[domain.ID]string)
	execute := func(filename, text string) {
		t.Helper()
		select {
		case edit := <-worktree:
			id, err := f.s.AuthenticateMember(f.ctx, edit.request.MCPToken)
			if err != nil {
				t.Fatal(err)
			}
			if id.TaskID == second.ID {
				filename, text = "guide.txt", "文档修改"
			}
			root := edit.request.CWD
			if filename == "second.txt" {
				if data, err := os.ReadFile(filepath.Join(root, "first.txt")); err != nil || string(data) != "第一轮修改\n" {
					t.Fatalf("答复后没有沿用第一份文件 %v", err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, filename), []byte(text+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			git(root, "add", filename)
			expected[id.AttemptID] = git(root, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD", "--", filename)
			if id.TaskID == first.ID && filename == "first.txt" {
				input := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "continue-history"}, TaskID: first.ID, Question: "需要继续修改第二份文件吗？"}
				result, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key("continue-history").PayloadSHA256, Input: input})
				if err != nil {
					t.Fatal(err)
				}
				question = result.(domain.Decision)
			}
			edit.response <- text
			waitFor(t, func() bool {
				rows := changes(id.TaskID, "", 1).Items
				return len(rows) == 1 && rows[0].AttemptID == id.AttemptID
			})
		case <-time.After(8 * time.Second):
			t.Fatal("工作树未启动")
		}
	}
	for range 2 {
		execute("first.txt", "第一轮修改")
	}
	if question.ID == "" {
		t.Fatal("缺少第一轮的续办问题")
	}
	if _, err := f.s.AnswerDecision(f.ctx, question.ID, domain.AnswerInput{Version: question.Version, Text: "继续处理第二份文件"}, key("next round")); err != nil {
		t.Fatal(err)
	}
	execute("second.txt", "第二轮修改")
	reopenFixture(t, &f)
	latest := changes("", "", 2)
	older := changes("", latest.NextCursor, 2)
	if len(latest.Items) != 2 || latest.NextCursor == "" || len(older.Items) != 1 || older.NextCursor != "" ||
		latest.Items[0].TaskID != first.ID || latest.Items[1].TaskID == older.Items[0].TaskID ||
		len(changes(first.ID, "", 10).Items) != 2 || len(changes(second.ID, "", 10).Items) != 1 {
		t.Fatal("重启后项目分页或任务范围错误")
	}
	finished, err := f.s.Task(f.ctx, f.scope, first.ID)
	if err != nil || finished.Status != domain.TaskCompleted || finished.CompletedAttemptID != latest.Items[0].AttemptID {
		t.Fatalf("重启后续办来源与任务完成凭据不符 %v", err)
	}
	for _, run := range append(latest.Items, older.Items...) {
		scope, channel, member, task := f.scope, "群", "开发成员", first
		if run.TaskID == second.ID {
			scope, channel, member, task = other.scope, "文档", "文档成员", second
		}
		if run.Scope != scope || run.ChannelName != channel || run.MemberName != member || run.TaskTitle != task.Title ||
			run.TriggerMessageID == "" || run.ReplyMessageID == "" || len(run.Files) != 1 {
			t.Fatalf("变更来源错误 %+v", run)
		}
		patch, err := f.s.ChangeFile(f.ctx, run.ProjectID, run.RunID, run.Files[0].Key)
		if err != nil || patch.Patch == "" || patch.Patch != expected[run.AttemptID] {
			t.Fatalf("历史差异与 Git 不符 %q %v", patch.Patch, err)
		}
		delete(expected, run.AttemptID)
	}
	outside, err := f.s.Changes(f.ctx, domain.Scope{ProjectID: "outside"}, domain.ChangesQuery{TaskID: first.ID})
	if err != nil || len(outside.Items) != 0 {
		t.Fatalf("跨项目查询泄漏记录 %v", err)
	}
	verifyChangesBrowser(t, f.s, "change-history")
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive first")); err != nil {
		t.Fatal(err)
	}
	if len(changes(first.ID, "", 10).Items) != 0 {
		t.Fatal("频道归档后仍可读取任务变更")
	}
}
