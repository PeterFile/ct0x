package platform_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorktreeCompletion(t *testing.T) {
	for _, scenario := range []string{"sealed", "pending", "answered", "revoked", "replaced", "cancelled", "owner_left",
		"rejected", "submitted", "new_attempt", "input", "dispatch", "revised", "tampered", "missing_receipt"} {
		t.Run(scenario, func(t *testing.T) {
			ask := scenario == "pending" || scenario == "answered"
			f := sealedWorktree(t, ask, scenario == "missing_receipt")
			task, attempt := f.task, f.attempt
			base := f.git("rev-parse", "HEAD")
			var err error
			api := libraryAPI(t, f.fixture)
			path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/attempts/" + string(attempt.ID)
			preview := func() domain.WorktreeReview {
				return libraryResponse[domain.WorktreeReview](t, libraryRequest(t, api, "GET", path+"/worktree", "", "", nil), http.StatusOK)
			}
			initial := preview()
			if initial.ApplyAllowed == (ask || scenario == "missing_receipt") || initial.Revision == "" || len(initial.Files) != 1 || initial.Files[0].Path != "note.txt" {
				t.Fatalf("unexpected review after restart %+v", initial)
			}
			switch scenario {
			case "answered":
				questions, readErr := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
				if readErr != nil || len(questions.Items) != 1 {
					t.Fatalf("待答问题 %v %v", questions.Items, readErr)
				}
				q := questions.Items[0]
				_, err = f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "不用调整"}, key("answer"))
			case "revoked":
				_, err = f.s.RevokeGrant(f.ctx, f.scope, f.grant.ID, key("revoke"))
			case "replaced":
				_, err = f.s.SaveGrant(f.ctx, f.scope, f.grant.ID, f.grant.GrantInput, key("replace"))
			case "cancelled":
				_, err = f.s.CancelTask(f.ctx, f.scope, task.ID, "停止修改", key("cancel"))
			case "owner_left":
				_, err = f.s.LeaveMember(f.ctx, f.scope, task.AssigneeMemberID, key("leave"))
			case "dispatch":
				_, err = f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{TaskID: task.ID, Content: "先保留标题"}, key("dispatch"))
			case "rejected", "submitted":
				sub, submitErr := f.s.Submit(f.ctx, f.scope, task.ID, domain.SubmissionInput{AttemptID: attempt.ID, Summary: "已处理文件"}, key("submit"))
				if submitErr != nil {
					t.Fatal(submitErr)
				}
				if scenario == "rejected" {
					_, err = f.s.Review(f.ctx, f.scope, task.ID, domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewRejected, Reason: "修改内容"}, key("reject"))
				}
			case "new_attempt":
				_, err = f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("new attempt"))
			case "input":
				_, err = f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: "保留原有标题"}, key("input"))
			case "revised":
				_, err = f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: "只改标题", Constraint: "只改标题"}, key("new constraints"))
			case "tampered":
				err = os.WriteFile(filepath.Join(attempt.Worktree.Path, "note.txt"), []byte("late"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			review := preview()
			apply := func() int {
				return libraryRequest(t, api, "POST", path+"/apply-worktree", "apply", "", domain.WorktreeApplyInput{Revision: initial.Revision}).Code
			}
			if scenario != "sealed" && scenario != "submitted" {
				status := apply()
				if review.ApplyAllowed || (status != http.StatusPreconditionFailed && status != http.StatusConflict) || f.git("rev-parse", "HEAD") != base {
					t.Fatalf("工作已变化却可合回 %+v HTTP %d", review, status)
				}
				if data, err := os.ReadFile(f.note); err != nil || string(data) != "old" {
					t.Fatalf("源文件被修改 %s %v", data, err)
				}
				return
			}
			if !review.ApplyAllowed || review.Revision != initial.Revision {
				t.Fatalf("终态差异不可合回 %+v", review)
			}
			if scenario == "sealed" {
				verifyWorktreeBrowser(t, f.s, "测试", "群", task.Title, review.Branch, "sealed")
			}
			if apply() != http.StatusOK || apply() != http.StatusOK || f.git("rev-list", "--count", "HEAD") != "2" {
				t.Fatal("手动合回应只创建一个提交")
			}
			if data, err := os.ReadFile(f.note); err != nil || string(data) != "new contents" {
				t.Fatalf("原文件内容不符 %q %v", data, err)
			}
			if scenario == "sealed" {
				current, err := f.s.Task(f.ctx, f.scope, task.ID)
				if err != nil || current.CurrentSubmissionID != "" || current.Status != domain.TaskOpen {
					t.Fatalf("合回不应改变任务状态 %+v %v", current, err)
				}
			}
		})
	}
}

type sealedWorktreeFixture struct {
	fixture
	task    domain.Task
	grant   domain.WorkspaceGrant
	attempt domain.Attempt
	note    string
	git     func(...string) string
}

func sealedWorktree(t *testing.T, ask, incomplete bool) sealedWorktreeFixture {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "--local", "user.name", "Test")
	git("config", "--local", "user.email", "test@example.invalid")
	note := filepath.Join(repo, "note.txt")
	if err := os.WriteFile(note, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "note.txt")
	git("-c", "commit.gpgsign=false", "commit", "-qm", "base")
	base := git("rev-parse", "HEAD")

	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo)
	task, grant := f.authorizeWrite(t, f.member(t, "成员", domain.Permanent), repo)
	attempt, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start"))
	if err != nil {
		t.Fatal(err)
	}
	attemptID := attempt.ID
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "worktree"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil || id.AttemptID != attemptID {
			return domain.ExecutionReceipt{State: domain.RunFailed}, err
		}
		if err := os.WriteFile(filepath.Join(req.CWD, "note.txt"), []byte("new contents"), 0600); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if ask {
			_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key("question").PayloadSHA256,
				Input: domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, TaskID: task.ID, Question: "是否需要调整标题？"}})
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if incomplete {
			receipt.FinishedAt = nil
		}
		return receipt, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		runs, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded {
			return false
		}
		attempt = runs.Items[0]
		return true
	})
	if attempt.Worktree == nil || git("rev-parse", "HEAD") != base {
		t.Fatal("执行结束时原仓库应保持不变")
	}
	reopenFixture(t, &f)
	return sealedWorktreeFixture{fixture: f, task: task, grant: grant, attempt: attempt, note: note, git: git}
}
